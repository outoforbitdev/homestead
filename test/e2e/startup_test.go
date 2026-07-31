//go:build e2e

package e2e

import (
	"testing"
	"time"
)

// TestE2E_MissingRequiredConfigFieldFailsWithDescriptiveError exercises
// Milestone 1's acceptance criteria: a deliberately broken agent.yml (a
// missing required field) fails to start with a specific, actionable
// error naming the missing field, not a stack trace.
func TestE2E_MissingRequiredConfigFieldFailsWithDescriptiveError(t *testing.T) {
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:    "", // deliberately empty: repo_url is required
		localPath:  t.TempDir(),
		sshKeyPath: newSSHKey(t),
		healthPort: freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	exitCode := agent.waitForExit(t, 10*time.Second)

	if exitCode == 0 {
		t.Fatal("agent exited 0 with an invalid config, want a non-zero exit")
	}
	agent.waitForLine(t, "config_provider.git.repo_url is required", time.Second)
}

// TestE2E_MissingBootstrapEnvVarFailsWithDescriptiveError exercises
// Milestone 1's acceptance criteria for a missing bootstrap credential.
func TestE2E_MissingBootstrapEnvVarFailsWithDescriptiveError(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{"manifest.yml": validManifestYAML("myapp")})
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:    remoteDir,
		localPath:  t.TempDir(),
		sshKeyPath: newSSHKey(t),
		healthPort: freePort(t),
	})

	overrides := bootstrapEnv(sharedPostgresDSN)
	delete(overrides, "POSTGRES_DSN")
	env := removeEnvKey(buildEnv(overrides), "POSTGRES_DSN")

	agent := startAgent(t, configPath, env)
	exitCode := agent.waitForExit(t, 10*time.Second)

	if exitCode == 0 {
		t.Fatal("agent exited 0 with POSTGRES_DSN missing, want a non-zero exit")
	}
	agent.waitForLine(t, "missing required bootstrap environment variable(s): POSTGRES_DSN", time.Second)
}

// TestE2E_MissingRequiredToolFailsWithDescriptiveError exercises Milestone
// 1's acceptance criteria for a missing required external tool (git,
// docker), simulated by pointing PATH at an empty directory.
func TestE2E_MissingRequiredToolFailsWithDescriptiveError(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{"manifest.yml": validManifestYAML("myapp")})
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:    remoteDir,
		localPath:  t.TempDir(),
		sshKeyPath: newSSHKey(t),
		healthPort: freePort(t),
	})

	overrides := bootstrapEnv(sharedPostgresDSN)
	overrides["PATH"] = t.TempDir()

	agent := startAgent(t, configPath, buildEnv(overrides))
	exitCode := agent.waitForExit(t, 10*time.Second)

	if exitCode == 0 {
		t.Fatal("agent exited 0 with git/docker missing from PATH, want a non-zero exit")
	}
	agent.waitForLine(t, "required tool(s) not found on PATH", time.Second)
}
