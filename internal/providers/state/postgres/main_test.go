package postgres

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testPostgresDSN is the DSN for the ephemeral postgres:16 container
// started by TestMain, shared by every test in this package.
var testPostgresDSN string

// TestMain starts a real postgres:16 container for the duration of this
// package's tests and tears it down afterward. Tests exercise real SQL
// against a real database rather than mocking pgx, consistent with this
// project's established testing conventions.
func TestMain(m *testing.M) {
	os.Exit(runTestMain(m))
}

// runTestMain does the actual work. Its cleanup steps run via defer before
// it returns an exit code to TestMain, since TestMain's own os.Exit call
// would otherwise skip any defers registered directly in TestMain.
func runTestMain(m *testing.M) int {
	containerName := fmt.Sprintf("homestead-test-postgres-%d", time.Now().UnixNano())

	runArgs := []string{
		"run", "-d", "--rm",
		"--name", containerName,
		"-e", "POSTGRES_PASSWORD=postgres",
		"-e", "POSTGRES_USER=postgres",
		"-e", "POSTGRES_DB=homestead_test",
		"-p", "127.0.0.1::5432",
		"postgres:16",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "starting postgres test container: %v: %s\n", err, out)
		return 1
	}
	defer func() {
		exec.Command("docker", "rm", "-f", containerName).Run()
	}()

	portOut, err := exec.Command("docker", "port", containerName, "5432/tcp").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "getting postgres test container port: %v: %s\n", err, portOut)
		return 1
	}
	portLine := strings.TrimSpace(string(portOut))
	idx := strings.LastIndex(portLine, ":")
	if idx < 0 {
		fmt.Fprintf(os.Stderr, "unexpected docker port output: %q\n", portLine)
		return 1
	}
	hostPort := portLine[idx+1:]

	testPostgresDSN = fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%s/homestead_test?sslmode=disable", hostPort)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := waitForPostgres(ctx, testPostgresDSN); err != nil {
		fmt.Fprintf(os.Stderr, "waiting for postgres test container: %v\n", err)
		return 1
	}

	return m.Run()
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
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// mustConnect returns a connection pool to dsn, failing the test
// immediately if it cannot connect.
func mustConnect(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connecting to %s: %v", dsn, err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Fatalf("pinging %s: %v", dsn, err)
	}
	return pool
}
