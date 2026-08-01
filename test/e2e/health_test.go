//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestE2E_HealthEndpointAlwaysReturns200 exercises Milestone 3's
// acceptance criteria for GET /health: a plain 200 while the agent runs.
func TestE2E_HealthEndpointAlwaysReturns200(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	healthPort := freePort(t)
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   healthPort,
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)
	cleanupDeployedStack(t, "myapp")

	agent.waitForLine(t, "agent running", 10*time.Second)

	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", healthPort))
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /health status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

// TestE2E_StatusReportsHealthyWhenAllDependenciesReachable exercises
// Milestone 3/4's acceptance criteria for GET /status in the healthy
// case: 200, status "ok", both config_provider and state_store reachable.
func TestE2E_StatusReportsHealthyWhenAllDependenciesReachable(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	healthPort := freePort(t)
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   healthPort,
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)
	cleanupDeployedStack(t, "myapp")

	agent.waitForLine(t, "manifest changed:", 10*time.Second)

	body := waitForStatusCondition(t, healthPort, 5*time.Second, func(s statusResponse) bool {
		return s.Status == "ok" && s.ConfigProvider.Reachable && s.StateStore.Reachable && s.SecretProvider.Reachable
	}, `status "ok" with all three dependencies reachable`)

	if body.ConfigProvider.LastManifestHash == "" {
		t.Error("config_provider.last_manifest_hash is empty, want the current manifest SHA")
	}
}

// TestE2E_BindAddressValidationRejectsNonLoopback exercises Milestone 3's
// final-review fix: a non-loopback health.bind_address is rejected at
// startup with a descriptive error, not a silently-started server
// listening on all interfaces.
func TestE2E_BindAddressValidationRejectsNonLoopback(t *testing.T) {
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           "/tmp/unused-placeholder-repo",
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		healthPort:        freePort(t),
		healthBindAddress: "0.0.0.0",
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	exitCode := agent.waitForExit(t, 10*time.Second)

	if exitCode == 0 {
		t.Fatal("agent exited 0 with a non-loopback health.bind_address, want a non-zero exit")
	}
	agent.waitForLine(t, "health.bind_address", time.Second)
}
