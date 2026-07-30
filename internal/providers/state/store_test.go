package state

import (
	"context"
	"fmt"
	"testing"
)

// fakeStateStore exists only to confirm StateStore's method set is
// satisfiable as declared; it also doubles as a usable in-memory test double
// for later milestones.
type fakeStateStore struct {
	deployments   map[string]Deployment
	events        map[string][]PipelineEvent
	backups       []BackupRecord
	serviceStates map[string]ServiceState
	nextID        int
}

func newFakeStateStore() *fakeStateStore {
	return &fakeStateStore{
		deployments:   make(map[string]Deployment),
		events:        make(map[string][]PipelineEvent),
		serviceStates: make(map[string]ServiceState),
	}
}

func (f *fakeStateStore) RecordDeployment(ctx context.Context, d Deployment) (string, error) {
	f.nextID++
	id := fmt.Sprintf("deployment-%d", f.nextID)
	f.deployments[id] = d
	return id, nil
}

func (f *fakeStateStore) UpdateDeployment(ctx context.Context, id string, status DeploymentStatus, outcome *DeploymentOutcome) error {
	d, ok := f.deployments[id]
	if !ok {
		return fmt.Errorf("no deployment with id %q", id)
	}
	d.Status = status
	if outcome != nil {
		d.RetryCount = outcome.RetryCount
		d.CompletedAt = &outcome.CompletedAt
	}
	f.deployments[id] = d
	return nil
}

func (f *fakeStateStore) RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error {
	f.events[deploymentID] = append(f.events[deploymentID], event)
	return nil
}

func (f *fakeStateStore) RecordBackup(ctx context.Context, b BackupRecord) error {
	f.backups = append(f.backups, b)
	return nil
}

func (f *fakeStateStore) UpdateServiceState(ctx context.Context, s ServiceState) error {
	f.serviceStates[s.StackName+"/"+s.ServiceName] = s
	return nil
}

var _ StateStore = (*fakeStateStore)(nil)

func TestFakeStateStore_RecordAndUpdateDeployment(t *testing.T) {
	store := newFakeStateStore()
	ctx := context.Background()

	id, err := store.RecordDeployment(ctx, Deployment{
		StackName:   "api",
		ServiceName: "web",
		Status:      DeploymentStatusPending,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}

	if err := store.UpdateDeployment(ctx, id, DeploymentStatusSucceeded, &DeploymentOutcome{RetryCount: 1}); err != nil {
		t.Fatalf("UpdateDeployment() returned unexpected error: %v", err)
	}

	if got := store.deployments[id].Status; got != DeploymentStatusSucceeded {
		t.Errorf("deployment status = %q, want %q", got, DeploymentStatusSucceeded)
	}

	if err := store.UpdateDeployment(ctx, "does-not-exist", DeploymentStatusFailed, nil); err == nil {
		t.Error("UpdateDeployment() with unknown id returned nil error, want an error")
	}
}

func TestFakeStateStore_RecordEventAndBackup(t *testing.T) {
	store := newFakeStateStore()
	ctx := context.Background()

	if err := store.RecordEvent(ctx, "deployment-1", PipelineEvent{EventType: "fetching_secrets", Message: "fetching secrets"}); err != nil {
		t.Fatalf("RecordEvent() returned unexpected error: %v", err)
	}
	if len(store.events["deployment-1"]) != 1 {
		t.Errorf("events[deployment-1] has %d entries, want 1", len(store.events["deployment-1"]))
	}

	if err := store.RecordBackup(ctx, BackupRecord{ClusterName: "myapp", BackupType: BackupTypeScheduled, Status: BackupStatusSucceeded}); err != nil {
		t.Fatalf("RecordBackup() returned unexpected error: %v", err)
	}
	if len(store.backups) != 1 {
		t.Errorf("backups has %d entries, want 1", len(store.backups))
	}
}

func TestFakeStateStore_UpdateServiceState(t *testing.T) {
	store := newFakeStateStore()
	ctx := context.Background()

	if err := store.UpdateServiceState(ctx, ServiceState{
		StackName:    "api",
		ServiceName:  "web",
		CurrentImage: "api:v2",
		Status:       ServiceStateStatusRunning,
	}); err != nil {
		t.Fatalf("UpdateServiceState() returned unexpected error: %v", err)
	}

	key := "api/web"
	got, ok := store.serviceStates[key]
	if !ok {
		t.Fatalf("serviceStates[%q] not found after UpdateServiceState()", key)
	}

	if got.StackName != "api" {
		t.Errorf("StackName = %q, want %q", got.StackName, "api")
	}
	if got.ServiceName != "web" {
		t.Errorf("ServiceName = %q, want %q", got.ServiceName, "web")
	}
	if got.CurrentImage != "api:v2" {
		t.Errorf("CurrentImage = %q, want %q", got.CurrentImage, "api:v2")
	}
	if got.Status != ServiceStateStatusRunning {
		t.Errorf("Status = %q, want %q", got.Status, ServiceStateStatusRunning)
	}
}
