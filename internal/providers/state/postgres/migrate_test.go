package postgres

import (
	"context"
	"testing"
)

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
