package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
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

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Println("homestead: agent running")
	<-ctx.Done()
	log.Println("homestead: shutdown signal received, exiting")
}
