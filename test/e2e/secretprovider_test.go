//go:build e2e

package e2e

import (
	"testing"
	"time"
)

// TestE2E_StatusDegradesWhenSecretProviderUnreachable exercises
// Milestone 5's acceptance criteria for /status: an unreachable secret
// provider degrades /status to 503 with secret_provider.reachable false,
// without crashing the agent, mirroring Milestone 4's equivalent test for
// state_store.
func TestE2E_StatusDegradesWhenSecretProviderUnreachable(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	healthPort := freePort(t)
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           remoteDir,
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		pollInterval:      "1s",
		healthPort:        healthPort,
		secretProviderURL: "http://127.0.0.1:1", // deliberately unreachable
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)
	cleanupDeployedStack(t, "myapp")

	agent.waitForLine(t, "manifest changed:", 10*time.Second)

	body := waitForStatusCondition(t, healthPort, 10*time.Second, func(s statusResponse) bool {
		return !s.SecretProvider.Reachable
	}, "secret_provider.reachable=false")

	if body.Status != "degraded" {
		t.Errorf("status = %q, want %q", body.Status, "degraded")
	}
	if !agent.isAlive(t) {
		t.Fatal("agent process died with an unreachable secret provider, want it to keep running")
	}
}
