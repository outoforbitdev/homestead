package network

import (
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// skipUnlessSwarmActive skips t with a clear message if this environment's
// Docker daemon isn't an active Swarm manager: creating an overlay network
// requires it, and per this project's Milestone 6 plan, automated tests
// must never mutate the host's real Swarm state (no docker swarm init/leave
// here) to make it active themselves.
func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping overlay network test: %v", err)
	}
}

func TestEnsureNetwork_CreatesWhenAbsent(t *testing.T) {
	skipUnlessSwarmActive(t)

	name := fmt.Sprintf("homestead-network-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })

	if err := EnsureNetwork(context.Background(), name); err != nil {
		t.Fatalf("EnsureNetwork() returned unexpected error: %v", err)
	}

	if err := exec.Command("docker", "network", "inspect", name).Run(); err != nil {
		t.Errorf("docker network inspect %s failed after EnsureNetwork(), want the network to exist: %v", name, err)
	}
}

func TestEnsureNetwork_IdempotentWhenAlreadyExists(t *testing.T) {
	skipUnlessSwarmActive(t)

	name := fmt.Sprintf("homestead-network-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })

	if err := EnsureNetwork(context.Background(), name); err != nil {
		t.Fatalf("first EnsureNetwork() call returned unexpected error: %v", err)
	}
	if err := EnsureNetwork(context.Background(), name); err != nil {
		t.Fatalf("second EnsureNetwork() call (network already exists) returned unexpected error: %v", err)
	}
}
