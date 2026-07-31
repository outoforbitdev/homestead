package deployment

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestWaitForHealthy_ReturnsNilOnceServiceReachesDesiredReplicas(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-health-test-%d", time.Now().UnixNano())
	composePath := writeDeployTestCompose(t, "services:\n  web:\n    image: nginx:latest\n    deploy:\n      replicas: 1\n")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	if err := StackDeploy(context.Background(), stackName, composePath, os.Environ()); err != nil {
		t.Fatalf("StackDeploy() returned unexpected error: %v", err)
	}

	if err := WaitForHealthy(context.Background(), stackName, []string{"web"}, 60*time.Second); err != nil {
		t.Errorf("WaitForHealthy() returned unexpected error: %v", err)
	}
}

func TestWaitForHealthy_TimesOutForAServiceThatNeverStarts(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-health-test-%d", time.Now().UnixNano())
	// A nonexistent image tag: the task will never reach Running, so
	// replicas never reach the desired count.
	composePath := writeDeployTestCompose(t, "services:\n  web:\n    image: nginx:this-tag-does-not-exist-xyz123\n    deploy:\n      replicas: 1\n")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	if err := StackDeploy(context.Background(), stackName, composePath, os.Environ()); err != nil {
		t.Fatalf("StackDeploy() returned unexpected error: %v", err)
	}

	err := WaitForHealthy(context.Background(), stackName, []string{"web"}, 5*time.Second)
	if err == nil {
		t.Fatal("WaitForHealthy() returned nil error for a service that can never become healthy, want a timeout error")
	}
}
