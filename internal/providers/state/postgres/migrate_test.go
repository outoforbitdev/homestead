package postgres

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// replaceDSNDatabase returns a copy of dsn (a postgres:// URL) pointing at
// dbName instead of its original database, keeping the same host, port,
// and credentials.
func replaceDSNDatabase(dsn, dbName string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parsing DSN: %w", err)
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

func TestRunMigrations_CreatesExpectedTables(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}

	pool := mustConnect(t, testPostgresDSN)
	defer pool.Close()

	for _, table := range []string{"deployments", "pipeline_events", "service_state", "backup_records"} {
		var exists bool
		err := pool.QueryRow(context.Background(),
			`SELECT EXISTS (SELECT FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)`,
			table,
		).Scan(&exists)
		if err != nil {
			t.Fatalf("checking table %s exists: %v", table, err)
		}
		if !exists {
			t.Errorf("table %q does not exist after RunMigrations()", table)
		}
	}
}

func TestRunMigrations_Idempotent(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("first RunMigrations() returned unexpected error: %v", err)
	}
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("second RunMigrations() returned unexpected error: %v", err)
	}
}

func TestRunMigrations_PipelineEventsDeploymentIDIsNullable(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}

	pool := mustConnect(t, testPostgresDSN)
	defer pool.Close()

	_, err := pool.Exec(context.Background(),
		`INSERT INTO pipeline_events (deployment_id, event_type, message) VALUES (NULL, 'test_event', 'test')`,
	)
	if err != nil {
		t.Fatalf("inserting pipeline_event with NULL deployment_id: %v", err)
	}
}

// TestRunMigrations_SecondDatabaseInSameClusterSucceeds confirms that
// running migrations against a second database in the same PostgreSQL
// cluster succeeds even though homestead_portal already exists from the
// first database's migration run, since roles are cluster-global rather
// than database-scoped (Finding 1 of the Milestone 4 final review).
func TestRunMigrations_SecondDatabaseInSameClusterSucceeds(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("first RunMigrations() against the primary test database returned unexpected error: %v", err)
	}

	adminPool := mustConnect(t, testPostgresDSN)
	defer adminPool.Close()

	secondDBName := fmt.Sprintf("homestead_test_second_%d", time.Now().UnixNano())
	if _, err := adminPool.Exec(context.Background(), fmt.Sprintf("CREATE DATABASE %s", secondDBName)); err != nil {
		t.Fatalf("creating second test database: %v", err)
	}

	secondDSN, err := replaceDSNDatabase(testPostgresDSN, secondDBName)
	if err != nil {
		t.Fatalf("building second DSN: %v", err)
	}

	if err := RunMigrations(secondDSN); err != nil {
		t.Fatalf("RunMigrations() against a second database in the same cluster returned unexpected error: %v, want success even though homestead_portal already exists", err)
	}
}

// TestToPgx5URL_NonPostgresSchemeIsRejectedWithoutLeakingPassword confirms
// that a non-postgres:// DSN, such as a libpq keyword/value DSN which
// url.Parse does not itself reject, is rejected with a generic error that
// does not contain the fake password embedded in the input (Finding 4 of
// the Milestone 4 final review).
func TestToPgx5URL_NonPostgresSchemeIsRejectedWithoutLeakingPassword(t *testing.T) {
	const fakePassword = "supersecret-test-password-12345"
	dsn := "host=localhost port=5432 user=homestead password=" + fakePassword + " dbname=homestead"

	_, err := toPgx5URL(dsn)
	if err == nil {
		t.Fatal("toPgx5URL() returned nil error for a non-postgres:// DSN, want an error")
	}
	if strings.Contains(err.Error(), fakePassword) {
		t.Errorf("toPgx5URL() error %q contains the fake password, want it scrubbed", err.Error())
	}
}

// TestToPgx5URL_ValidPostgresDSNIsRewritten confirms a valid postgres://
// DSN is still correctly rewritten to a pgx5:// URL.
func TestToPgx5URL_ValidPostgresDSNIsRewritten(t *testing.T) {
	got, err := toPgx5URL("postgres://user:pass@localhost:5432/dbname?sslmode=disable")
	if err != nil {
		t.Fatalf("toPgx5URL() returned unexpected error: %v", err)
	}
	want := "pgx5://user:pass@localhost:5432/dbname?sslmode=disable"
	if got != want {
		t.Errorf("toPgx5URL() = %q, want %q", got, want)
	}
}

func TestRunMigrations_HomesteadPortalRoleCanSelect(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}

	pool := mustConnect(t, testPostgresDSN)
	defer pool.Close()

	var hasSelect bool
	err := pool.QueryRow(context.Background(),
		`SELECT has_table_privilege('homestead_portal', 'public.deployments', 'SELECT')`,
	).Scan(&hasSelect)
	if err != nil {
		t.Fatalf("checking homestead_portal privileges: %v", err)
	}
	if !hasSelect {
		t.Error("homestead_portal does not have SELECT on public.deployments")
	}
}
