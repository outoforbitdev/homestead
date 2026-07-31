package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/docker"
	"github.com/outoforbitdev/homestead/internal/health"
	"github.com/outoforbitdev/homestead/internal/network"
	"github.com/outoforbitdev/homestead/internal/providers"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/config/git"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/secret/infisical"
	"github.com/outoforbitdev/homestead/internal/providers/state"
	"github.com/outoforbitdev/homestead/internal/providers/state/postgres"
)

// homesteadBackupNetwork is the fixed name of the network the agent
// ensures exists on every startup (technical-design.md Section 13.3). It
// is not configurable via agent.yml.
const homesteadBackupNetwork = "homestead_backup"

func main() {
	configPath := flag.String("config", "/etc/homestead/agent.yml", "path to the agent configuration file")
	flag.Parse()

	cfg, err := agentconfig.Load(*configPath)
	if err != nil {
		log.Fatalf("homestead: configuration error: %v", err)
	}

	if err := agentconfig.ValidateBootstrapEnv(os.Getenv); err != nil {
		log.Fatalf("homestead: %v", err)
	}

	if err := agent.CheckToolsPresent(exec.LookPath); err != nil {
		log.Fatalf("homestead: %v", err)
	}

	swarmCtx, swarmCancel := context.WithTimeout(context.Background(), 5*time.Second)
	swarmErr := docker.VerifySwarmActive(swarmCtx)
	swarmCancel()
	if swarmErr != nil {
		log.Fatalf("homestead: %v", swarmErr)
	}

	dsn := os.Getenv("POSTGRES_DSN")
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		log.Fatalf("homestead: state store: %v", err)
	}
	defer pool.Close()

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	pingErr := pool.Ping(pingCtx)
	pingCancel()
	if pingErr != nil {
		log.Fatalf("homestead: state store unreachable: %v", pingErr)
	}

	if err := postgres.RunMigrations(dsn); err != nil {
		log.Fatalf("homestead: state store: %v", err)
	}

	registry := providers.NewRegistry()
	registry.RegisterStateStore("postgres", func(rawConfig interface{}) (state.StateStore, error) {
		return postgres.NewStore(pool), nil
	})
	stateStore, err := registry.NewStateStore(cfg.StateStore.Type, cfg.StateStore.Postgres)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}

	registry.RegisterConfigProvider("git", func(rawConfig interface{}) (configprovider.ConfigProvider, error) {
		gitCfg, ok := rawConfig.(agentconfig.GitConfig)
		if !ok {
			return nil, fmt.Errorf("git config provider: unexpected config type %T", rawConfig)
		}
		return git.NewProvider(gitCfg), nil
	})
	configProvider, err := registry.NewConfigProvider(cfg.ConfigProvider.Type, cfg.ConfigProvider.Git)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}

	registry.RegisterSecretProvider("infisical", func(rawConfig interface{}) (secret.SecretProvider, error) {
		infisicalCfg, ok := rawConfig.(agentconfig.InfisicalConfig)
		if !ok {
			return nil, fmt.Errorf("infisical secret provider: unexpected config type %T", rawConfig)
		}
		return infisical.NewProvider(infisical.Config{
			URL:          infisicalCfg.URL,
			Environment:  infisicalCfg.Environment,
			ClientID:     os.Getenv("INFISICAL_CLIENT_ID"),
			ClientSecret: os.Getenv("INFISICAL_CLIENT_SECRET"),
		}), nil
	})
	secretProvider, err := registry.NewSecretProvider(cfg.SecretProvider.Type, cfg.SecretProvider.Infisical)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}

	secretProviderChecker, ok := secretProvider.(health.SecretProviderChecker)
	if !ok {
		log.Fatalf("homestead: secret provider %T does not support health checks (missing Ping method)", secretProvider)
	}

	networkCtx, networkCancel := context.WithTimeout(context.Background(), 5*time.Second)
	networkErr := network.EnsureNetwork(networkCtx, homesteadBackupNetwork)
	networkCancel()
	if networkErr != nil {
		log.Fatalf("homestead: %v", networkErr)
	}

	status := health.NewStatus()
	healthServer, err := health.NewServer(cfg.Health.BindAddress, cfg.Health.Port, status, pool, secretProviderChecker)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}
	healthErrCh := make(chan error, 1)
	healthServer.Start(healthErrCh)

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lastHash, lastValidationFailure := pollManifest(ctx, configProvider, stateStore, status, "", "")
	debugFetchSecretsIfConfigured(ctx, secretProvider)

	log.Println("homestead: agent running")

	ticker := time.NewTicker(time.Duration(cfg.ConfigProvider.Git.PollInterval))
	defer ticker.Stop()

pollLoop:
	for {
		select {
		case <-ctx.Done():
			break pollLoop
		case err := <-healthErrCh:
			log.Fatalf("homestead: health server error: %v", err)
		case <-ticker.C:
			lastHash, lastValidationFailure = pollManifest(ctx, configProvider, stateStore, status, lastHash, lastValidationFailure)
			debugFetchSecretsIfConfigured(ctx, secretProvider)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := healthServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("homestead: health server shutdown error: %v", err)
	}

	log.Println("homestead: shutdown signal received, exiting")
}

// pollManifest calls Fetch once, records the outcome in status, logs the
// outcome, and returns the hash to use as lastHash and the validation
// failure signature to use as lastValidationFailure on the next call. A
// *git.DependencyError is fatal (technical-design.md Section 6.3). A
// *git.GitOperationError marks the config provider unreachable in status
// but is otherwise recoverable. Any other error is a manifest parse or
// validation failure: the config provider is marked reachable (the remote
// itself was fine), the failure is logged every time it occurs, but it is
// only recorded via stateStore.RecordEvent when its message differs from
// lastValidationFailure, so a manifest that stays broken across many poll
// intervals produces one pipeline_events row instead of one per poll. On
// either success path (manifest unchanged or changed-and-valid), the
// returned validation-failure signature is reset to "" so that if the same
// failure message recurs later (e.g. a bad revert reintroducing a
// previously-fixed problem), it is treated as a new, distinct incident and
// recorded again rather than being silently deduplicated against the old
// occurrence. lastHash is left unchanged on any error so the agent keeps
// operating on the last valid manifest.
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, stateStore state.StateStore, status *health.Status, lastHash, lastValidationFailure string) (string, string) {
	m, hash, err := configProvider.Fetch(ctx, lastHash)
	if err != nil {
		var depErr *git.DependencyError
		if errors.As(err, &depErr) {
			log.Fatalf("homestead: %v", err)
		}
		var gitOpErr *git.GitOperationError
		if errors.As(err, &gitOpErr) {
			status.RecordConfigProviderPoll(false, lastHash)
			log.Printf("homestead: config_fetch_failed: %v", err)
			return lastHash, lastValidationFailure
		}
		status.RecordConfigProviderPoll(true, lastHash)
		newValidationFailure := recordManifestValidationFailure(ctx, stateStore, err, lastValidationFailure)
		return lastHash, newValidationFailure
	}
	if m == nil {
		status.RecordConfigProviderPoll(true, lastHash)
		log.Println("homestead: manifest unchanged")
		return lastHash, ""
	}
	status.RecordConfigProviderPoll(true, hash)
	log.Printf("homestead: manifest changed: %s, %d stacks, %d clusters", hash, len(m.Stacks), len(m.DatabaseClusters))
	return hash, ""
}

// recordManifestValidationFailure logs a manifest parse or validation
// failure on every occurrence, but only records it as a pipeline_event
// with no associated deployment (technical-design.md Section 9.4) when
// fetchErr's message differs from lastValidationFailure, since the
// failure occurs at the config-fetch level, before any deployment
// sequence begins. It returns the failure signature to use as
// lastValidationFailure on the next call: fetchErr's message if this
// occurrence was newly recorded, otherwise the unchanged
// lastValidationFailure.
func recordManifestValidationFailure(ctx context.Context, stateStore state.StateStore, fetchErr error, lastValidationFailure string) string {
	log.Printf("homestead: manifest_validation_failed: %v", fetchErr)

	message := fetchErr.Error()
	if message == lastValidationFailure {
		return lastValidationFailure
	}

	event := state.PipelineEvent{
		EventType:  "manifest_validation_failed",
		Message:    message,
		OccurredAt: time.Now().UTC(),
	}
	if recErr := stateStore.RecordEvent(ctx, "", event); recErr != nil {
		log.Printf("homestead: failed to record manifest_validation_failed event: %v", recErr)
		return lastValidationFailure
	}
	return message
}

// debugFetchSecretsIfConfigured is a TEMPORARY debug hook satisfying
// Milestone 5's acceptance criteria (a real fetch against a real Infisical
// project, and proof that token refresh works past expiry) without adding
// a permanent field to agent.yml's schema. Delete this function and its
// call sites once Milestone 7's deployment pipeline calls GetSecrets for
// real. Gated behind two ad hoc environment variables:
// HOMESTEAD_DEBUG_SECRET_PROJECT (the project ref to fetch from) and
// HOMESTEAD_DEBUG_SECRET_KEYS (a comma-separated list of keys to request).
// Logs only counts and key names, never secret values.
func debugFetchSecretsIfConfigured(ctx context.Context, secretProvider secret.SecretProvider) {
	project := os.Getenv("HOMESTEAD_DEBUG_SECRET_PROJECT")
	keysRaw := os.Getenv("HOMESTEAD_DEBUG_SECRET_KEYS")
	if project == "" || keysRaw == "" {
		return
	}
	keys := strings.Split(keysRaw, ",")
	for i := range keys {
		keys[i] = strings.TrimSpace(keys[i])
	}

	secrets, err := secretProvider.GetSecrets(ctx, project, keys)
	if err != nil {
		log.Printf("homestead: debug_secret_fetch_failed: project=%s: %v", project, err)
		return
	}
	log.Printf("homestead: debug_secret_fetch: retrieved %d/%d secret(s) for project %s", len(secrets), len(keys), project)
}
