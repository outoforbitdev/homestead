//go:build e2e

package e2e

import (
	"net/http"
	"os"
	"testing"
	"time"
)

// TestE2E_DetectsManifestChangeAndPolls exercises Milestone 2's acceptance
// criteria: the agent detects the initial commit, then a subsequent
// manifest change, within one poll interval each, and logs "manifest
// unchanged" in between.
func TestE2E_DetectsManifestChangeAndPolls(t *testing.T) {
	remoteDir, headSHA := newGitFixture(t, map[string]string{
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

	agent.waitForLine(t, "manifest changed: "+headSHA, 10*time.Second)
	agent.waitForLine(t, "manifest unchanged", 10*time.Second)

	secondSHA := pushGitUpdate(t, remoteDir, map[string]string{
		"manifest.yml": validManifestYAML("myapp") + "\n# bump\n",
	}, "bump manifest")

	agent.waitForLine(t, "manifest changed: "+secondSHA, 10*time.Second)
}

// TestE2E_StatusDegradesWhenGitRemoteUnreachable exercises Milestone 2/3's
// acceptance criteria: once the git remote becomes unreachable mid-run,
// the agent logs a recoverable config_fetch_failed error, /status reports
// config_provider unreachable with a 503, and the agent process itself
// stays alive.
func TestE2E_StatusDegradesWhenGitRemoteUnreachable(t *testing.T) {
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
	waitForStatusCondition(t, healthPort, 5*time.Second, func(s statusResponse) bool {
		return s.ConfigProvider.Reachable
	}, "config_provider.reachable=true")

	if err := os.RemoveAll(remoteDir); err != nil {
		t.Fatalf("removing git remote to simulate unreachability: %v", err)
	}

	agent.waitForLine(t, "config_fetch_failed", 10*time.Second)

	code, body := getStatus(t, healthPort)
	if code != http.StatusServiceUnavailable {
		t.Errorf("GET /status code = %d, want %d", code, http.StatusServiceUnavailable)
	}
	if body.ConfigProvider.Reachable {
		t.Error("config_provider.reachable = true, want false")
	}
	if !agent.isAlive(t) {
		t.Fatal("agent process died after the git remote became unreachable, want it to keep running")
	}
}
