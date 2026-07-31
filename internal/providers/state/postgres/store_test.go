package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// newTestStore runs migrations against the shared test container and
// returns a Store plus the underlying pool (the caller must Close it).
func newTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}
	pool := mustConnect(t, testPostgresDSN)
	return NewStore(pool), pool
}

// uniqueName returns a value unique to this test run, so tests can insert
// rows without colliding with rows left by other tests sharing the same
// container.
func uniqueName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
}

func TestStore_RecordAndUpdateDeployment(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	id, err := store.RecordDeployment(ctx, state.Deployment{
		StackName:    stack,
		ServiceName:  "api",
		ManifestHash: "abc123",
		Image:        "nginx:latest",
		Status:       state.DeploymentStatusPending,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}
	if id == "" {
		t.Fatal("RecordDeployment() returned an empty id")
	}

	completedAt := time.Now().UTC()
	if err := store.UpdateDeployment(ctx, id, state.DeploymentStatusSucceeded, &state.DeploymentOutcome{RetryCount: 2, CompletedAt: completedAt}); err != nil {
		t.Fatalf("UpdateDeployment() returned unexpected error: %v", err)
	}

	var status string
	var retryCount int
	err = pool.QueryRow(ctx, `SELECT status, retry_count FROM deployments WHERE id = $1`, id).Scan(&status, &retryCount)
	if err != nil {
		t.Fatalf("querying updated deployment: %v", err)
	}
	if status != string(state.DeploymentStatusSucceeded) {
		t.Errorf("status = %q, want %q", status, state.DeploymentStatusSucceeded)
	}
	if retryCount != 2 {
		t.Errorf("retry_count = %d, want 2", retryCount)
	}
}

func TestStore_UpdateDeployment_UnknownIDReturnsError(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()

	err := store.UpdateDeployment(context.Background(), "00000000-0000-0000-0000-000000000000", state.DeploymentStatusFailed, nil)
	if err == nil {
		t.Fatal("UpdateDeployment() with an unknown id returned nil error, want an error")
	}
}

func TestStore_UpdateDeployment_NilOutcomeLeavesRetryCountAndCompletedAtUnchanged(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	id, err := store.RecordDeployment(ctx, state.Deployment{
		StackName:    stack,
		ServiceName:  "api",
		ManifestHash: "abc123",
		Image:        "nginx:latest",
		Status:       state.DeploymentStatusPending,
		RetryCount:   1,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}

	if err := store.UpdateDeployment(ctx, id, state.DeploymentStatusRunning, nil); err != nil {
		t.Fatalf("UpdateDeployment() returned unexpected error: %v", err)
	}

	var status string
	var retryCount int
	var completedAt *time.Time
	err = pool.QueryRow(ctx, `SELECT status, retry_count, completed_at FROM deployments WHERE id = $1`, id).Scan(&status, &retryCount, &completedAt)
	if err != nil {
		t.Fatalf("querying updated deployment: %v", err)
	}
	if status != string(state.DeploymentStatusRunning) {
		t.Errorf("status = %q, want %q", status, state.DeploymentStatusRunning)
	}
	if retryCount != 1 {
		t.Errorf("retry_count = %d, want unchanged 1, got %d", retryCount, retryCount)
	}
	if completedAt != nil {
		t.Errorf("completed_at = %v, want nil (unchanged)", completedAt)
	}
}
