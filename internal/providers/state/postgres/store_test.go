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

func TestStore_RecordEvent_WithDeployment(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	deploymentID, err := store.RecordDeployment(ctx, state.Deployment{
		StackName:    stack,
		ServiceName:  "api",
		ManifestHash: "abc123",
		Image:        "nginx:latest",
		Status:       state.DeploymentStatusPending,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}

	event := state.PipelineEvent{
		EventType:  "fetching_secrets",
		Message:    "fetching secrets",
		Metadata:   map[string]interface{}{"count": float64(3)},
		OccurredAt: time.Now().UTC(),
	}
	if err := store.RecordEvent(ctx, deploymentID, event); err != nil {
		t.Fatalf("RecordEvent() returned unexpected error: %v", err)
	}

	var eventType, message string
	var storedDeploymentID *string
	err = pool.QueryRow(ctx, `SELECT event_type, message, deployment_id::text FROM pipeline_events WHERE deployment_id = $1`, deploymentID).
		Scan(&eventType, &message, &storedDeploymentID)
	if err != nil {
		t.Fatalf("querying recorded event: %v", err)
	}
	if eventType != "fetching_secrets" {
		t.Errorf("event_type = %q, want %q", eventType, "fetching_secrets")
	}
	if storedDeploymentID == nil || *storedDeploymentID != deploymentID {
		t.Errorf("deployment_id = %v, want %q", storedDeploymentID, deploymentID)
	}
}

func TestStore_RecordEvent_WithoutDeployment(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()

	message := fmt.Sprintf("stacks[myapp]: compose file not found (%s)", uniqueName(t))
	event := state.PipelineEvent{
		EventType:  "manifest_validation_failed",
		Message:    message,
		OccurredAt: time.Now().UTC(),
	}
	if err := store.RecordEvent(ctx, "", event); err != nil {
		t.Fatalf("RecordEvent() with no deployment returned unexpected error: %v", err)
	}

	var count int
	err := pool.QueryRow(ctx,
		`SELECT count(*) FROM pipeline_events WHERE event_type = 'manifest_validation_failed' AND deployment_id IS NULL AND message = $1`,
		event.Message,
	).Scan(&count)
	if err != nil {
		t.Fatalf("querying recorded event: %v", err)
	}
	if count != 1 {
		t.Errorf("found %d matching rows, want 1", count)
	}
}

func TestStore_RecordBackup(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	cluster := uniqueName(t)

	sizeBytes := int64(1024)
	err := store.RecordBackup(ctx, state.BackupRecord{
		ClusterName: cluster,
		BackupType:  state.BackupTypeScheduled,
		Status:      state.BackupStatusSucceeded,
		Destination: "/mnt/backup/" + cluster,
		SizeBytes:   &sizeBytes,
	})
	if err != nil {
		t.Fatalf("RecordBackup() returned unexpected error: %v", err)
	}

	var status string
	var storedSize *int64
	err = pool.QueryRow(ctx, `SELECT status, size_bytes FROM backup_records WHERE cluster_name = $1`, cluster).Scan(&status, &storedSize)
	if err != nil {
		t.Fatalf("querying recorded backup: %v", err)
	}
	if status != string(state.BackupStatusSucceeded) {
		t.Errorf("status = %q, want %q", status, state.BackupStatusSucceeded)
	}
	if storedSize == nil || *storedSize != 1024 {
		t.Errorf("size_bytes = %v, want 1024", storedSize)
	}
}

func TestStore_UpdateServiceState_InsertsThenUpserts(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	if err := store.UpdateServiceState(ctx, state.ServiceState{
		StackName:    stack,
		ServiceName:  "api",
		CurrentImage: "nginx:1.0",
		Status:       state.ServiceStateStatusRunning,
	}); err != nil {
		t.Fatalf("first UpdateServiceState() returned unexpected error: %v", err)
	}

	if err := store.UpdateServiceState(ctx, state.ServiceState{
		StackName:    stack,
		ServiceName:  "api",
		CurrentImage: "nginx:2.0",
		Status:       state.ServiceStateStatusRunning,
	}); err != nil {
		t.Fatalf("second UpdateServiceState() returned unexpected error: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM service_state WHERE stack_name = $1 AND service_name = 'api'`, stack).Scan(&count); err != nil {
		t.Fatalf("counting service_state rows: %v", err)
	}
	if count != 1 {
		t.Errorf("found %d rows for %s/api, want 1 (upsert, not duplicate insert)", count, stack)
	}

	var currentImage string
	if err := pool.QueryRow(ctx, `SELECT current_image FROM service_state WHERE stack_name = $1 AND service_name = 'api'`, stack).Scan(&currentImage); err != nil {
		t.Fatalf("querying service_state: %v", err)
	}
	if currentImage != "nginx:2.0" {
		t.Errorf("current_image = %q, want %q (the second update)", currentImage, "nginx:2.0")
	}
}

var _ state.StateStore = (*Store)(nil)
