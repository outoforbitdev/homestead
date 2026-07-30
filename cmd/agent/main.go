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

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/providers"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/config/git"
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

	registry := providers.NewRegistry()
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

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lastHash := pollManifest(ctx, configProvider, "")

	log.Println("homestead: agent running")

	ticker := time.NewTicker(time.Duration(cfg.ConfigProvider.Git.PollInterval))
	defer ticker.Stop()

pollLoop:
	for {
		select {
		case <-ctx.Done():
			break pollLoop
		case <-ticker.C:
			lastHash = pollManifest(ctx, configProvider, lastHash)
		}
	}

	log.Println("homestead: shutdown signal received, exiting")
}

// pollManifest calls Fetch once, logs the outcome, and returns the hash to
// use as lastHash on the next call. A *git.DependencyError is fatal
// (technical-design.md Section 6.3). A *git.GitOperationError is a
// transient git failure (network blip, deleted branch) and is logged as
// such, distinct from a manifest parse or validation failure, which is a
// content problem. Either non-fatal error leaves lastHash unchanged so the
// agent keeps operating on the last valid manifest (Milestone 2 acceptance
// criteria).
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, lastHash string) string {
	m, hash, err := configProvider.Fetch(ctx, lastHash)
	if err != nil {
		var depErr *git.DependencyError
		if errors.As(err, &depErr) {
			log.Fatalf("homestead: %v", err)
		}
		var gitOpErr *git.GitOperationError
		if errors.As(err, &gitOpErr) {
			log.Printf("homestead: config_fetch_failed: %v", err)
			return lastHash
		}
		log.Printf("homestead: manifest_validation_failed: %v", err)
		return lastHash
	}
	if m == nil {
		log.Println("homestead: manifest unchanged")
		return lastHash
	}
	log.Printf("homestead: manifest changed: %s, %d stacks, %d clusters", hash, len(m.Stacks), len(m.DatabaseClusters))
	return hash
}
