//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestE2E_PostgresUnreachableAtStartupIsFatal exercises Milestone 4's
// acceptance criteria for the startup connectivity check
// (technical-design.md Section 4.4 step 5): the agent fails to start with
// a descriptive error if Postgres is unreachable, not a stack trace or a
// silent hang.
func TestE2E_PostgresUnreachableAtStartupIsFatal(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{"manifest.yml": validManifestYAML("myapp")})
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:    remoteDir,
		localPath:  t.TempDir(),
		sshKeyPath: newSSHKey(t),
		healthPort: freePort(t),
	})

	// Port 1 is a privileged, essentially never-listening port: connection
	// attempts fail fast (refused) rather than hanging, keeping this test
	// quick without needing a real unreachable host.
	unreachableDSN := "postgres://postgres:postgres@127.0.0.1:1/homestead_e2e?sslmode=disable"
	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(unreachableDSN)))
	exitCode := agent.waitForExit(t, 15*time.Second)

	if exitCode == 0 {
		t.Fatal("agent exited 0 with an unreachable Postgres at startup, want a non-zero exit")
	}
	agent.waitForLine(t, "state store unreachable", time.Second)
}

// TestE2E_StatusDegradesWhenPostgresBecomesUnreachable exercises
// Milestone 4's acceptance criteria: killing Postgres after the agent is
// already running degrades /status to 503 with state_store.reachable
// false, without crashing the agent.
func TestE2E_StatusDegradesWhenPostgresBecomesUnreachable(t *testing.T) {
	pg := startPostgresContainer(t)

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

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(pg.dsn)))
	defer agent.stop(t, 5*time.Second)
	cleanupDeployedStack(t, "myapp")

	agent.waitForLine(t, "manifest changed:", 10*time.Second)
	waitForStatusCondition(t, healthPort, 5*time.Second, func(s statusResponse) bool {
		return s.StateStore.Reachable
	}, "state_store.reachable=true")

	pg.stop(t)

	body := waitForStatusCondition(t, healthPort, 10*time.Second, func(s statusResponse) bool {
		return !s.StateStore.Reachable
	}, "state_store.reachable=false")

	if body.Status != "degraded" {
		t.Errorf("status = %q, want %q", body.Status, "degraded")
	}
	if !agent.isAlive(t) {
		t.Fatal("agent process died after Postgres became unreachable, want it to keep running")
	}

	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/status", healthPort))
	if err != nil {
		t.Fatalf("GET /status: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("GET /status code = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}
}

// TestE2E_ManifestValidationFailureIsRecordedAndDeduplicated exercises
// Milestone 4's acceptance criteria (pipeline_events gains a row for a
// manifest validation failure, with a NULL deployment_id) and the final
// review's dedup fix: the same ongoing failure is recorded once, not once
// per poll, while a distinct recurrence after a fix is recorded again.
func TestE2E_ManifestValidationFailureIsRecordedAndDeduplicated(t *testing.T) {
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

	agent.waitForLine(t, "manifest changed:", 10*time.Second)

	missingFile := fmt.Sprintf("stacks/does-not-exist-%d.yml", time.Now().UnixNano())
	brokenManifest := fmt.Sprintf(`version: "1"
stacks:
  - name: myapp
    compose: %s
    services:
      api:
        type: application
        secret_project: e2e
        secrets: []
`, missingFile)

	pushGitUpdate(t, remoteDir, map[string]string{"manifest.yml": brokenManifest}, "break manifest")
	agent.waitForLine(t, "manifest_validation_failed", 10*time.Second)

	// Let it poll (and re-hit the same failure) several more times before
	// checking the row count, proving the dedup fix rather than getting
	// lucky with only one poll having happened.
	time.Sleep(3 * time.Second)

	if !agent.isAlive(t) {
		t.Fatal("agent process died after an invalid manifest push, want it to keep running")
	}

	count := queryPipelineEventCount(t, sharedPostgresDSN, "manifest_validation_failed", missingFile)
	if count != 1 {
		t.Errorf("pipeline_events has %d rows for this ongoing failure after multiple polls, want exactly 1 (deduplication)", count)
	}

	// Fix it, confirm recovery, then reintroduce the exact same failure
	// message. Before Milestone 4's final-review fix, this second,
	// genuinely distinct incident would have been silently dropped because
	// the dedup signature was never reset on the successful poll in
	// between.
	pushGitUpdate(t, remoteDir, map[string]string{
		"manifest.yml": validManifestYAML("myapp"),
	}, "fix manifest")
	agent.waitForNewLine(t, "manifest changed:", 10*time.Second)

	pushGitUpdate(t, remoteDir, map[string]string{"manifest.yml": brokenManifest}, "reintroduce the same break")
	agent.waitForNewLine(t, "manifest_validation_failed", 10*time.Second)
	time.Sleep(2 * time.Second)

	recurrenceCount := queryPipelineEventCount(t, sharedPostgresDSN, "manifest_validation_failed", missingFile)
	if recurrenceCount != 2 {
		t.Errorf("pipeline_events has %d rows for this failure after it recurred following a fix, want exactly 2 (one per distinct incident)", recurrenceCount)
	}
}
