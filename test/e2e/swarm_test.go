//go:build e2e

package e2e

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// TestE2E_AgentCreatesHomesteadBackupNetworkOnStartup exercises Milestone
// 6's acceptance criteria for the success path: with Docker Swarm already
// active, the agent starts successfully and "docker network ls" shows
// homestead_backup present afterward. The complementary failure path (a
// host WITHOUT Swarm active fails to start with a message pointing at
// "docker swarm init") is deliberately not automated here: it would
// require this test to run "docker swarm leave"/"docker swarm init"
// against the real host's Docker daemon, mutating global state that could
// affect anything else on that host relying on Swarm mode. That path has
// a documented manual test procedure instead (see the installation guide).
func TestE2E_AgentCreatesHomesteadBackupNetworkOnStartup(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}

	networkName := "homestead_backup"
	// Clean up any network a previous run in this environment left behind
	// (the agent itself never deletes it, per technical-design.md Section
	// 13.4, so a prior run's leftover would otherwise make this test pass
	// even if EnsureNetwork were broken).
	exec.Command("docker", "network", "rm", networkName).Run()
	t.Cleanup(func() { exec.Command("docker", "network", "rm", networkName).Run() })

	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)
	cleanupDeployedStack(t, "myapp")

	agent.waitForLine(t, "agent running", 10*time.Second)

	if err := exec.Command("docker", "network", "inspect", networkName).Run(); err != nil {
		t.Errorf("docker network inspect %s failed after agent startup, want the network to exist: %v", networkName, err)
	}
}
