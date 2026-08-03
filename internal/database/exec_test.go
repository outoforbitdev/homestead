package database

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

func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

// deployTestCluster deploys a real postgres:16 stack named clusterName
// (single service, same name as the stack, matching this package's
// single-service-stack convention) directly via docker CLI calls (not
// through this package's own ComposeYAML/orchestrator, to keep this
// test focused on exec.go alone), waits for it to become healthy, and
// registers cleanup.
func deployTestCluster(t *testing.T, clusterName, password string) {
	t.Helper()
	dir := t.TempDir()
	composePath := dir + "/compose.yml"
	content := fmt.Sprintf("services:\n  %s:\n    image: postgres:16\n    environment:\n      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}\n    healthcheck:\n      test: [\"CMD-SHELL\", \"pg_isready -U postgres\"]\n      interval: 5s\n      timeout: 5s\n      retries: 5\n    deploy:\n      replicas: 1\n", clusterName)
	if err := os.WriteFile(composePath, []byte(content), 0o644); err != nil {
		t.Fatalf("writing test compose file: %v", err)
	}
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", clusterName).Run() })

	cmd := exec.Command("docker", "stack", "deploy", "--compose-file", composePath, clusterName)
	cmd.Env = append(os.Environ(), "POSTGRES_PASSWORD="+password)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("deploying test cluster: %v: %s", err, out)
	}

	deadline := time.Now().Add(60 * time.Second)
	for {
		out, _ := exec.Command("docker", "stack", "services", clusterName, "--format", "{{.Replicas}}").Output()
		if strings.TrimSpace(string(out)) == "1/1" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("test cluster %s did not become healthy within 60s", clusterName)
		}
		time.Sleep(2 * time.Second)
	}
}

func TestFindClusterContainerID_ReturnsRunningContainer(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("hs-db-test-%d", time.Now().UnixNano())
	deployTestCluster(t, clusterName, "testpassword123")

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}
	if id == "" {
		t.Fatal("FindClusterContainerID() returned an empty container ID")
	}

	if err := exec.Command("docker", "inspect", id).Run(); err != nil {
		t.Errorf("docker inspect %s failed, want a valid container ID: %v", id, err)
	}
}

func TestRunAdminSQL_ExecutesQueryAndReturnsOutput(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("hs-db-test-%d", time.Now().UnixNano())
	password := "testpassword456"
	deployTestCluster(t, clusterName, password)

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}

	output, err := RunAdminSQL(context.Background(), id, password, "postgres", "SELECT 1;")
	if err != nil {
		t.Fatalf("RunAdminSQL() returned unexpected error: %v", err)
	}
	if !strings.Contains(output, "1") {
		t.Errorf("RunAdminSQL(\"SELECT 1;\") output = %q, want it to contain \"1\"", output)
	}
}

func TestRunAdminSQL_InvalidSQLReturnsError(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("hs-db-test-%d", time.Now().UnixNano())
	password := "testpassword789"
	deployTestCluster(t, clusterName, password)

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}

	_, err = RunAdminSQL(context.Background(), id, password, "postgres", "THIS IS NOT VALID SQL;")
	if err == nil {
		t.Fatal("RunAdminSQL() returned nil error for invalid SQL, want an error (ON_ERROR_STOP=1 should make psql fail loudly)")
	}
}

func TestRunAdminSQL_WrongPasswordFailsAuthentication(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("hs-db-test-%d", time.Now().UnixNano())
	correctPassword := "correctpassword123"
	deployTestCluster(t, clusterName, correctPassword)

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}

	_, err = RunAdminSQL(context.Background(), id, "definitelywrongpassword", "postgres", "SELECT 1;")
	if err == nil {
		t.Fatal("RunAdminSQL() with a wrong admin password returned nil error, want an authentication error (PGPASSWORD must actually reach the container's psql process)")
	}
}
