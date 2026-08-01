package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/deployment"
	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// noopStateStore satisfies state.StateStore, recording nothing, for tests
// that only care about dispatch/lock behavior, not state store content.
var _ state.StateStore = noopStateStore{}

type noopStateStore struct{}

func (noopStateStore) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	return "dep-1", nil
}
func (noopStateStore) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error {
	return nil
}
func (noopStateStore) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error {
	return nil
}
func (noopStateStore) RecordBackup(ctx context.Context, b state.BackupRecord) error { return nil }
func (noopStateStore) UpdateServiceState(ctx context.Context, s state.ServiceState) error {
	return nil
}

var _ secret.SecretProvider = noopSecretProvider{}

type noopSecretProvider struct{}

func (noopSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	return map[string]string{}, nil
}
func (noopSecretProvider) SetSecret(ctx context.Context, projectRef, key, value string) error {
	return nil
}

var errAlwaysFail = errors.New("always fails")

// NewDispatcherForTest builds a Dispatcher with a fake deployFunc,
// bypassing NewDispatcher's real Orchestrator wiring.
func NewDispatcherForTest(repoRoot string, fn deployFunc) *Dispatcher {
	return &Dispatcher{
		RepoRoot:    repoRoot,
		deployFunc:  fn,
		snapshots:   make(map[string]deployment.StackSnapshot),
		lastAttempt: make(map[string]attemptRecord),
	}
}

func writeDispatchTestCompose(t *testing.T, repoRoot, relPath, content string) {
	t.Helper()
	full := filepath.Join(repoRoot, relPath)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("creating compose dir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
}

func TestDispatcher_SkipsStackAlreadyDeploying(t *testing.T) {
	repoRoot := t.TempDir()
	writeDispatchTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  web:\n    image: nginx:latest\n")

	var deployCalls int32
	blockCh := make(chan struct{})
	deployFn := func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changed []string) error {
		atomic.AddInt32(&deployCalls, 1)
		<-blockCh
		return nil
	}

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"web": {}}},
		},
	}

	d := NewDispatcherForTest(repoRoot, deployFn)
	d.DispatchChangedStacks(context.Background(), m, "hash1")
	// Give the first goroutine time to acquire the lock and block.
	time.Sleep(100 * time.Millisecond)
	d.DispatchChangedStacks(context.Background(), m, "hash1") // same manifest; still "changed" since nothing has committed a snapshot yet

	time.Sleep(100 * time.Millisecond)
	if got := atomic.LoadInt32(&deployCalls); got != 1 {
		t.Errorf("deployFunc called %d times while the stack's lock was held, want exactly 1 (the second dispatch must be skipped)", got)
	}
	close(blockCh)
}

func TestDispatcher_DeploysDifferentStacksConcurrently(t *testing.T) {
	repoRoot := t.TempDir()
	writeDispatchTestCompose(t, repoRoot, "stacks/a.yml", "services:\n  web:\n    image: nginx:latest\n")
	writeDispatchTestCompose(t, repoRoot, "stacks/b.yml", "services:\n  web:\n    image: nginx:latest\n")

	// startWg acts as a rendezvous barrier: each deployFunc call signals it
	// has started, then blocks until BOTH have started. This is stronger
	// than just recording "was called at some point" (e.g. a
	// wg.Done()-and-return implementation would also pass under an
	// accidentally-serial dispatcher, since the 5s timeout is generous
	// enough to hide sequential calls). If dispatch were serial, the first
	// deployFunc call would block forever on startWg.Wait() waiting for a
	// second call that never starts until the first returns, so the test
	// would time out and fail.
	var startWg sync.WaitGroup
	startWg.Add(2)
	var doneWg sync.WaitGroup
	doneWg.Add(2)
	deployFunc := func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changed []string) error {
		startWg.Done()
		startWg.Wait() // blocks until both stacks' deployFunc are in flight simultaneously
		doneWg.Done()
		return nil
	}

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "a", Compose: "stacks/a.yml", Services: map[string]manifest.Service{"web": {}}},
			{Name: "b", Compose: "stacks/b.yml", Services: map[string]manifest.Service{"web": {}}},
		},
	}

	d := NewDispatcherForTest(repoRoot, deployFunc)
	d.DispatchChangedStacks(context.Background(), m, "hash1")

	done := make(chan struct{})
	go func() { doneWg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("both stacks' deployFunc were not running concurrently within 5s (each blocks on a shared start barrier until both are in flight)")
	}
}

func TestDispatcher_CommitsSnapshotOnlyAfterSuccess(t *testing.T) {
	repoRoot := t.TempDir()
	writeDispatchTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  web:\n    image: nginx:latest\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"web": {}}},
		},
	}

	var calls int32
	failThenSucceed := func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changed []string) error {
		if atomic.AddInt32(&calls, 1) == 1 {
			return errAlwaysFail
		}
		return nil
	}

	d := NewDispatcherForTest(repoRoot, failThenSucceed)
	d.DispatchChangedStacksSync(context.Background(), m, "hash1") // first attempt fails
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("deployFunc called %d times after first dispatch, want 1", calls)
	}

	d.DispatchChangedStacksSync(context.Background(), m, "hash1") // still unchanged on disk, still not committed: must retry
	if atomic.LoadInt32(&calls) != 2 {
		t.Errorf("deployFunc called %d times after second dispatch, want 2 (a failed attempt must not commit the snapshot, so the stack keeps being flagged as changed)", calls)
	}

	d.DispatchChangedStacksSync(context.Background(), m, "hash1") // second attempt succeeded and must have committed the snapshot: no further call
	if atomic.LoadInt32(&calls) != 2 {
		t.Errorf("deployFunc called %d times after third dispatch, want 2 (a successful attempt must commit the snapshot, so the stack is no longer flagged as changed)", calls)
	}
}

func TestDispatcher_RetriesFailedStackAfterCooldownButNotBeforeIt(t *testing.T) {
	repoRoot := t.TempDir()
	writeDispatchTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  web:\n    image: nginx:latest\n")

	var calls int32
	deployFn := func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changed []string) error {
		atomic.AddInt32(&calls, 1)
		return errAlwaysFail
	}

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"web": {}}},
		},
	}

	d := NewDispatcherForTest(repoRoot, deployFn)
	d.FailureCooldown = 200 * time.Millisecond

	d.DispatchChangedStacksSync(context.Background(), m, "hash1")
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls = %d after first attempt, want 1", got)
	}

	d.DispatchChangedStacksSync(context.Background(), m, "hash1") // immediately again: still cooling down
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("calls = %d immediately after a failed attempt, want 1 (still cooling down, must not retry yet)", got)
	}

	time.Sleep(250 * time.Millisecond)
	d.DispatchChangedStacksSync(context.Background(), m, "hash1") // cooldown elapsed: must retry
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("calls = %d after cooldown elapsed, want 2 (a persistently failing stack must keep being retried, just not on every single poll)", got)
	}
}
