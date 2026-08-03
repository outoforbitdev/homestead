//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// agentBinary is the path to the real homestead-agent binary, built once
// by TestMain and reused by every test in this package. Every test in this
// package runs this actual binary as a subprocess against local fixtures
// (a local bare git repository, a real Postgres instance), never a mock.
var agentBinary string

// sharedPostgresDSN points at a long-lived postgres:16 container started
// once by TestMain, for tests that need a working state store but don't
// need to control its lifecycle. Tests that do need to take Postgres down
// mid-test start their own dedicated container instead (see
// startPostgresContainer in fixtures_test.go), so they never disrupt other
// tests sharing this one.
var sharedPostgresDSN string

// sharedInfisicalURL points at a fake Infisical server (an in-process
// httptest.Server, not real Infisical) started once by TestMain, giving
// every test a working default secret provider without needing real
// Infisical credentials or network access. Tests that need specific
// seeded secrets or independent control start their own via
// newFakeInfisicalServer instead.
var sharedInfisicalURL string

// TestMain builds the real agent binary and starts a shared postgres:16
// container once for the whole package's test suite, tearing both down
// afterward.
func TestMain(m *testing.M) {
	os.Exit(runTestMain(m))
}

// runTestMain does the actual work. Its cleanup steps run via defer before
// it returns an exit code to TestMain, since TestMain's own os.Exit call
// would otherwise skip any defers registered directly in TestMain.
func runTestMain(m *testing.M) int {
	binDir, err := os.MkdirTemp("", "homestead-e2e-bin")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating temp bin dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(binDir)

	agentBinary = filepath.Join(binDir, "homestead-agent")
	buildCmd := exec.Command("go", "build", "-o", agentBinary, "github.com/outoforbitdev/homestead/cmd/agent")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building agent binary: %v: %s\n", err, out)
		return 1
	}

	containerName := fmt.Sprintf("homestead-e2e-shared-postgres-%d", time.Now().UnixNano())
	runArgs := []string{
		"run", "-d", "--rm",
		"--name", containerName,
		"-e", "POSTGRES_PASSWORD=postgres",
		"-e", "POSTGRES_USER=postgres",
		"-e", "POSTGRES_DB=homestead_e2e",
		"-p", "127.0.0.1::5432",
		"postgres:16",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "starting shared postgres container: %v: %s\n", err, out)
		return 1
	}
	defer func() {
		exec.Command("docker", "rm", "-f", containerName).Run()
	}()

	hostPort, err := containerHostPort(containerName, "5432/tcp")
	if err != nil {
		fmt.Fprintf(os.Stderr, "getting shared postgres container port: %v\n", err)
		return 1
	}
	sharedPostgresDSN = fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%s/homestead_e2e?sslmode=disable", hostPort)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := waitForPostgres(ctx, sharedPostgresDSN); err != nil {
		fmt.Fprintf(os.Stderr, "waiting for shared postgres container: %v\n", err)
		return 1
	}

	sharedInfisicalServer := httptest.NewServer(fakeInfisicalHandler(newFakeSecretStore(map[string]string{})))
	defer sharedInfisicalServer.Close()
	sharedInfisicalURL = sharedInfisicalServer.URL

	return m.Run()
}

// containerHostPort returns the host-side address docker mapped
// containerPort to on the named container, e.g. "54321" for "5432/tcp".
func containerHostPort(containerName, containerPort string) (string, error) {
	out, err := exec.Command("docker", "port", containerName, containerPort).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker port: %w: %s", err, out)
	}
	line := strings.TrimSpace(string(out))
	idx := strings.LastIndex(line, ":")
	if idx < 0 {
		return "", fmt.Errorf("unexpected docker port output: %q", line)
	}
	return line[idx+1:], nil
}

// waitForPostgres polls until a connection to dsn succeeds or ctx expires.
func waitForPostgres(ctx context.Context, dsn string) error {
	for {
		pool, err := pgxpool.New(ctx, dsn)
		if err == nil {
			pingErr := pool.Ping(ctx)
			pool.Close()
			if pingErr == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}
