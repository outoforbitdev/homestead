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
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/health"
	"github.com/outoforbitdev/homestead/internal/providers"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/config/git"
	"github.com/outoforbitdev/homestead/internal/providers/state"
	"github.com/outoforbitdev/homestead/internal/providers/state/postgres"
)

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

	status := health.NewStatus()
	healthServer, err := health.NewServer(cfg.Health.BindAddress, cfg.Health.Port, status, pool)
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
