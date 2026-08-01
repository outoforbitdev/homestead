//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// skipUnlessSwarmActive skips t if this environment can't run a real
// Docker Swarm stack deploy, mirroring the same-named helper already used
// by internal/network and internal/deployment's own tests.
func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

// deploymentManifestYAML returns a manifest.yml declaring one application
// stack with a single service, no database dependency, matching
// technical-design.md Section 9.3's example shape.
func deploymentManifestYAML(stackName string) string {
	return fmt.Sprintf(`version: "1"
stacks:
  - name: %s
    compose: stacks/%s.yml
    services:
      web:
        type: application
        secret_project: e2e
        secrets: []
`, stackName, stackName)
}

func nginxComposeYAML(tag string) string {
	return fmt.Sprintf(`services:
  web:
    image: nginx:%s
    deploy:
      replicas: 1
      update_config:
        order: start-first
        failure_action: rollback
`, tag)
}

func TestE2E_DeploysARealStackAndItBecomesHealthy(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-e2e-deploy-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":                 deploymentManifestYAML(stackName),
		"stacks/" + stackName + ".yml": nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)

	if err := exec.Command("docker", "service", "ls", "--filter", "name="+stackName+"_web").Run(); err != nil {
		t.Errorf("docker service ls failed for %s_web, want the service to exist: %v", stackName, err)
	}
}

func TestE2E_ImageTagChangeTriggersRollingUpdate(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-e2e-rolling-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":                 deploymentManifestYAML(stackName),
		"stacks/" + stackName + ".yml": nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)

	pushGitUpdate(t, remoteDir, map[string]string{
		"stacks/" + stackName + ".yml": nginxComposeYAML("1.27"),
	}, "bump nginx image tag")

	agent.waitForNewLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)

	out, err := exec.Command("docker", "service", "inspect", stackName+"_web", "--format", "{{.Spec.TaskTemplate.ContainerSpec.Image}}").Output()
	if err != nil {
		t.Fatalf("docker service inspect %s_web: %v", stackName, err)
	}
	if !strings.Contains(string(out), "1.27") {
		t.Errorf("service image = %q, want it to reference the updated tag 1.27", out)
	}
}

func TestE2E_BadImageTagRetriesThenMarksFailedWithoutBlockingOtherStacks(t *testing.T) {
	skipUnlessSwarmActive(t)

	badStack := fmt.Sprintf("homestead-e2e-badtag-%d", time.Now().UnixNano())
	goodStack := fmt.Sprintf("homestead-e2e-goodtag-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":                 deploymentManifestYAML(badStack) + stacksYAMLSuffix(goodStack),
		"stacks/" + badStack + ".yml":  nginxComposeYAML("this-tag-does-not-exist-xyz123"),
		"stacks/" + goodStack + ".yml": nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", badStack).Run()
		exec.Command("docker", "stack", "rm", goodStack).Run()
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	// Short retry settings so the failing stack's 4-attempt backoff
	// (base, 2x, 4x wait) completes in seconds rather than minutes.
	overrides := bootstrapEnv(sharedPostgresDSN)
	agent := startAgent(t, writeAgentConfigWithRetrySettings(t, configPath), buildEnv(overrides))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", goodStack), 30*time.Second)
	agent.waitForLine(t, fmt.Sprintf("deployment failed for stack %s", badStack), 30*time.Second)

	if !agent.isAlive(t) {
		t.Fatal("agent process died after a stack's deployment exhausted retries, want it to keep running")
	}
	if err := exec.Command("docker", "service", "ls", "--filter", "name="+goodStack+"_web").Run(); err != nil {
		t.Errorf("docker service ls failed for %s_web, want the unrelated stack's service to exist despite the other stack's failure: %v", goodStack, err)
	}
}

// stacksYAMLSuffix appends a second stack entry to a manifest.yml already
// produced by deploymentManifestYAML, since that helper only emits one
// stacks: entry and manifest.yml only allows one top-level stacks: list.
func stacksYAMLSuffix(stackName string) string {
	return fmt.Sprintf(`  - name: %s
    compose: stacks/%s.yml
    services:
      web:
        type: application
        secret_project: e2e
        secrets: []
`, stackName, stackName)
}

// TestE2E_SecretValuesNeverAppearInAgentLogOutput guards the real
// deployment path (the first path that flows real secrets end to end)
// against a secret value ever appearing in the agent's log output. The
// Milestone 5 debug hook's equivalent assertion was removed in Task 6/7
// along with the hook itself, and nothing replaced it for this path.
func TestE2E_SecretValuesNeverAppearInAgentLogOutput(t *testing.T) {
	skipUnlessSwarmActive(t)

	secretsServer := newFakeInfisicalServer(t, map[string]string{
		"API_KEY": "super-secret-deploy-value",
	})

	stackName := fmt.Sprintf("homestead-e2e-secretcheck-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml": fmt.Sprintf(`version: "1"
stacks:
  - name: %s
    compose: stacks/%s.yml
    services:
      web:
        type: application
        secret_project: e2e
        secrets:
          - API_KEY
`, stackName, stackName),
		"stacks/" + stackName + ".yml": nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           remoteDir,
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		pollInterval:      "1s",
		healthPort:        freePort(t),
		secretProviderURL: secretsServer.URL,
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	line := agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)
	if strings.Contains(line, "super-secret-deploy-value") {
		t.Fatal("agent log output contains the actual secret value, want metadata only")
	}

	// Confirm the secret value never appeared anywhere in the captured
	// log history up to this point, not just in the one matched line.
	agent.mu.Lock()
	fullLog := strings.Join(agent.lines, "\n")
	agent.mu.Unlock()
	if strings.Contains(fullLog, "super-secret-deploy-value") {
		t.Fatal("agent's captured log output contains the actual secret value somewhere, want it to never appear")
	}
}

// writeAgentConfigWithRetrySettings rewrites configPath's file, appending
// a deployment: block with a short retry_base_interval and health_timeout
// so this test's failing-stack retry sequence (2 total attempts, since
// max_retries: 1) finishes in seconds rather than minutes. Without an
// explicit health_timeout, WaitForHealthy defaults to a 2-minute deadline
// per attempt (cmd/agent/main.go), which would make a bad-image-tag
// deployment's retry sequence take at least 4 minutes to exhaust: WaitFor
// Healthy only detects success via reaching the desired replica count
// (internal/deployment/health.go), so a permanently-unpullable image is
// indistinguishable from "still starting" until its timeout elapses.
// agent.yml's Duration fields parse via time.ParseDuration-style strings
// (internal/config.Duration), so "1s" is valid.
func writeAgentConfigWithRetrySettings(t *testing.T, configPath string) string {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("reading agent config: %v", err)
	}
	data = append(data, []byte("\ndeployment:\n  max_retries: 1\n  retry_base_interval: 1s\n  health_timeout: 5s\n")...)
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
		t.Fatalf("rewriting agent config: %v", err)
	}
	return configPath
}
