package deployment

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

func writeDeployTestCompose(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
	return path
}

func TestStackDeploy_DeploysARealStack(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-deploy-test-%d", time.Now().UnixNano())
	composePath := writeDeployTestCompose(t, "services:\n  web:\n    image: nginx:latest\n")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	if err := StackDeploy(context.Background(), stackName, composePath, os.Environ()); err != nil {
		t.Fatalf("StackDeploy() returned unexpected error: %v", err)
	}

	if err := exec.Command("docker", "stack", "services", stackName).Run(); err != nil {
		t.Errorf("docker stack services %s failed after StackDeploy(), want the stack to exist: %v", stackName, err)
	}
}

func TestStackDeploy_InvalidComposeReturnsDescriptiveError(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-deploy-test-%d", time.Now().UnixNano())
	composePath := writeDeployTestCompose(t, "this is not: [valid, compose")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	err := StackDeploy(context.Background(), stackName, composePath, os.Environ())
	if err == nil {
		t.Fatal("StackDeploy() returned nil error for an invalid compose file, want an error")
	}
}
