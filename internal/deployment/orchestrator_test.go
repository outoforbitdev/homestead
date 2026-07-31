package deployment

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// fakeStateStore is an in-memory state.StateStore recording every call for
// assertions. Safe for concurrent use since DeployStack's retry loop and
// its own internals never call it concurrently for the same instance, but
// tests run sequentially anyway.
type fakeStateStore struct {
	mu                 sync.Mutex
	deployments        []state.Deployment
	deploymentUpdates  map[string]state.DeploymentStatus
	deploymentOutcomes map[string]*state.DeploymentOutcome
	events             []state.PipelineEvent
	serviceStates      []state.ServiceState
	nextID             int
}

func newFakeStateStore() *fakeStateStore {
	return &fakeStateStore{
		deploymentUpdates:  make(map[string]state.DeploymentStatus),
		deploymentOutcomes: make(map[string]*state.DeploymentOutcome),
	}
}

func (f *fakeStateStore) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "dep-" + string(rune('a'+f.nextID))
	f.deployments = append(f.deployments, d)
	return id, nil
}

func (f *fakeStateStore) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deploymentUpdates[id] = status
	f.deploymentOutcomes[id] = outcome
	return nil
}

func (f *fakeStateStore) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	return nil
}

func (f *fakeStateStore) RecordBackup(ctx context.Context, b state.BackupRecord) error { return nil }

func (f *fakeStateStore) UpdateServiceState(ctx context.Context, s state.ServiceState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serviceStates = append(f.serviceStates, s)
	return nil
}

// fakeSecretProvider returns a fixed set of secrets for any project/keys,
// or an error if configured to fail.
type fakeSecretProvider struct {
	secrets map[string]string
	err     error
}

func (f *fakeSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	result := make(map[string]string, len(keys))
	for _, k := range keys {
		result[k] = f.secrets[k]
	}
	return result, nil
}

func (f *fakeSecretProvider) SetSecret(ctx context.Context, projectRef, key, value string) error {
	return nil
}

func TestOrchestrator_DeployStack_SucceedsAndRecordsPerService(t *testing.T) {
	if err := skipUnlessSwarmActiveForOrchestratorTest(t); err != nil {
		return
	}

	dir := t.TempDir()
	composePath := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(composePath, []byte("services:\n  web:\n    image: nginx:latest\n    deploy:\n      replicas: 1\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	fakeStore := newFakeStateStore()
	o := &Orchestrator{
		StateStore:        fakeStore,
		SecretProvider:    &fakeSecretProvider{secrets: map[string]string{}},
		MaxRetries:        3,
		RetryBaseInterval: time.Second,
		HealthTimeout:     60 * time.Second,
	}

	services := map[string]manifest.Service{"web": {Secrets: []string{}}}
	// A short, fixed name rather than t.Name(): stack name becomes the
	// Swarm network name with a "_default" suffix, and Docker rejects
	// network names over 63 characters, which "homestead-orch-test-" +
	// this test's full function name would exceed.
	stackName := "homestead-orch-succeed-test"
	t.Cleanup(func() { removeTestStack(t, stackName) })

	err := o.DeployStack(context.Background(), "abc123", stackName, composePath, services, []string{"web"})
	if err != nil {
		t.Fatalf("DeployStack() returned unexpected error: %v", err)
	}

	fakeStore.mu.Lock()
	defer fakeStore.mu.Unlock()
	if len(fakeStore.deployments) != 1 {
		t.Fatalf("RecordDeployment called %d times, want 1 (one per changed service)", len(fakeStore.deployments))
	}
	if fakeStore.deployments[0].ServiceName != "web" || fakeStore.deployments[0].StackName != stackName {
		t.Errorf("recorded deployment = %+v, want StackName=%s ServiceName=web", fakeStore.deployments[0], stackName)
	}
	if len(fakeStore.serviceStates) != 1 || fakeStore.serviceStates[0].Status != state.ServiceStateStatusRunning {
		t.Errorf("serviceStates = %+v, want exactly one entry with Status=running", fakeStore.serviceStates)
	}
}

func TestOrchestrator_DeployStack_FailsAfterExhaustingRetries(t *testing.T) {
	if err := skipUnlessSwarmActiveForOrchestratorTest(t); err != nil {
		return
	}

	dir := t.TempDir()
	composePath := filepath.Join(dir, "compose.yml")
	// A nonexistent image tag guarantees the service never becomes
	// healthy, so every attempt fails and retries exhaust.
	if err := os.WriteFile(composePath, []byte("services:\n  web:\n    image: nginx:this-tag-does-not-exist-xyz123\n    deploy:\n      replicas: 1\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	fakeStore := newFakeStateStore()
	o := &Orchestrator{
		StateStore:        fakeStore,
		SecretProvider:    &fakeSecretProvider{secrets: map[string]string{}},
		MaxRetries:        1, // keep the test fast: 2 total attempts
		RetryBaseInterval: 500 * time.Millisecond,
		HealthTimeout:     3 * time.Second,
	}

	services := map[string]manifest.Service{"web": {}}
	// Short, fixed name for the same reason as the succeeding test above:
	// avoids exceeding Docker's 63-character network-name limit.
	stackName := "homestead-orch-fail-test"
	t.Cleanup(func() { removeTestStack(t, stackName) })

	err := o.DeployStack(context.Background(), "abc123", stackName, composePath, services, []string{"web"})
	if err == nil {
		t.Fatal("DeployStack() returned nil error for a stack that can never become healthy, want an error")
	}

	fakeStore.mu.Lock()
	defer fakeStore.mu.Unlock()
	if len(fakeStore.deployments) != 1 {
		t.Fatalf("RecordDeployment called %d times, want 1", len(fakeStore.deployments))
	}
	id := "dep-" + string(rune('a'+1))
	if fakeStore.deploymentUpdates[id] != state.DeploymentStatusFailed {
		t.Errorf("final deployment status = %q, want %q", fakeStore.deploymentUpdates[id], state.DeploymentStatusFailed)
	}
	outcome := fakeStore.deploymentOutcomes[id]
	if outcome == nil || outcome.RetryCount != 1 {
		t.Errorf("deployment outcome = %+v, want RetryCount=1 (MaxRetries exhausted)", outcome)
	}
}

func TestOrchestrator_DeployStack_SecretFetchFailureIsRetried(t *testing.T) {
	dir := t.TempDir()
	composePath := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(composePath, []byte("services:\n  web:\n    image: nginx:latest\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	fakeStore := newFakeStateStore()
	o := &Orchestrator{
		StateStore:        fakeStore,
		SecretProvider:    &fakeSecretProvider{err: errors.New("infisical: unreachable")},
		MaxRetries:        1,
		RetryBaseInterval: 10 * time.Millisecond,
		HealthTimeout:     time.Second,
	}

	services := map[string]manifest.Service{"web": {Secrets: []string{"API_KEY"}}}
	err := o.DeployStack(context.Background(), "abc123", "homestead-orch-secretfail-test", composePath, services, []string{"web"})
	if err == nil {
		t.Fatal("DeployStack() returned nil error when secret fetching fails on every attempt, want an error")
	}
	if len(fakeStore.events) == 0 {
		t.Error("no pipeline events recorded for a failed deployment, want at least one describing the failure")
	}
}

// skipUnlessSwarmActiveForOrchestratorTest returns a non-nil error (having
// already called t.Skip) if this environment can't run a real Docker
// Swarm deploy. Named distinctly from deploy_test.go's
// skipUnlessSwarmActive so both can coexist in the package without a
// naming collision, since Go test helpers in the same package share one
// namespace.
func skipUnlessSwarmActiveForOrchestratorTest(t *testing.T) error {
	t.Helper()
	skipUnlessSwarmActive(t)
	return nil
}

func removeTestStack(t *testing.T, name string) {
	t.Helper()
	exec.Command("docker", "stack", "rm", name).Run()
}
