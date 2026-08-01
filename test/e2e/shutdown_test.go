//go:build e2e

package e2e

import (
	"testing"
	"time"
)

// TestE2E_GracefulShutdownOnSIGTERM exercises every milestone's shutdown
// expectation: SIGTERM stops the health server and the poll loop cleanly,
// logs a final message, and exits 0, rather than requiring a SIGKILL.
func TestE2E_GracefulShutdownOnSIGTERM(t *testing.T) {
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
	cleanupDeployedStack(t, "myapp")
	agent.waitForLine(t, "agent running", 10*time.Second)

	exitCode := agent.stop(t, 5*time.Second)
	if exitCode != 0 {
		t.Errorf("exit code after SIGTERM = %d, want 0 (clean shutdown)", exitCode)
	}
	agent.waitForLine(t, "shutdown signal received, exiting", time.Second)
}
