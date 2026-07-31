package network

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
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

func TestEnsureNetwork_ExistingWrongKindReturnsDescriptiveError(t *testing.T) {
	skipUnlessSwarmActive(t)

	name := fmt.Sprintf("homestead-network-test-%d", time.Now().UnixNano())
	if out, err := exec.Command("docker", "network", "create", "--driver", "bridge", name).CombinedOutput(); err != nil {
		t.Fatalf("creating bridge network for test setup: %v: %s", err, out)
	}
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })

	err := EnsureNetwork(context.Background(), name)
	if err == nil {
		t.Fatal("EnsureNetwork() returned nil error for a pre-existing bridge network, want a descriptive mismatch error")
	}
	if !strings.Contains(err.Error(), "not an attachable overlay network") {
		t.Errorf("EnsureNetwork() error = %q, want it to mention the network is not an attachable overlay network", err.Error())
	}
}

// TestEnsureNetwork_NameThatLooksLikeAFlagIsTreatedLiterally guards against
// the flag-injection bug this fix addresses: without a "--" terminator
// before the positional name argument, Docker's own CLI flag parser
// consumes a leading-dash name as a flag value rather than treating it as
// the network name, failing with a CLI-level "invalid argument ... flag"
// error before ever reaching the daemon (verified manually: "docker
// network create --driver overlay --attachable \"--attachable=false\""
// fails with exit 125 and the message "invalid argument \"false\" for
// \"--attachable\" flag", never asking the daemon to create anything).
//
// Docker's own network-naming rule (names must be valid DNS name
// components, so must start with an alphanumeric character) means a
// leading-dash name can never actually be *created* — that holds
// regardless of this fix. So this test cannot assert success for such a
// name; instead it asserts that the failure comes from the daemon
// evaluating the literal string as a candidate name (a "DNS name
// component" error), which only happens once the string has survived
// past the CLI's flag parser as a positional argument. That is precisely
// what the "--" terminator guarantees, and precisely what the old code
// (no terminator) could not: the old code fails earlier, with a
// CLI flag-parsing error, and never reaches this daemon-side check at all.
func TestEnsureNetwork_NameThatLooksLikeAFlagIsTreatedLiterally(t *testing.T) {
	skipUnlessSwarmActive(t)

	name := fmt.Sprintf("--attachable=false-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { exec.Command("docker", "network", "rm", "--", name).Run() })

	err := EnsureNetwork(context.Background(), name)
	if err == nil {
		t.Fatalf("EnsureNetwork() returned nil error for name %q, want an error since Docker rejects names not starting with an alphanumeric character", name)
	}
	if !strings.Contains(err.Error(), "DNS name component") {
		t.Errorf("EnsureNetwork() error = %q, want a daemon-side \"DNS name component\" error (proving the literal string reached the daemon as the positional name argument, rather than being consumed by the CLI's flag parser)", err.Error())
	}
	if strings.Contains(err.Error(), "invalid argument") && strings.Contains(err.Error(), "flag") {
		t.Errorf("EnsureNetwork() error = %q, looks like a CLI flag-parsing error (the name was swallowed as a flag value) rather than a daemon-side naming error", err.Error())
	}
}
