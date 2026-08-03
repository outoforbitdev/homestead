package database

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

var errClusterAlwaysFail = errors.New("always fails")

// NewClusterDispatcherForTest builds a ClusterDispatcher with a fake
// provisionFunc, bypassing NewClusterDispatcher's real orchestrator
// wiring, for deterministic tests that don't need real Docker Swarm.
func NewClusterDispatcherForTest(fn provisionFunc) *ClusterDispatcher {
	d := &ClusterDispatcher{}
	d.provisionFunc = fn
	d.snapshots = make(map[string]ClusterSnapshot)
	d.lastAttempt = make(map[string]clusterAttemptRecord)
	return d
}

func sampleClusterManifest(name string) *manifest.Manifest {
	return &manifest.Manifest{
		DatabaseClusters: []manifest.DatabaseCluster{
			{
				Name: name,
				Databases: []manifest.Database{
					{Name: "myapp", Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}}},
				},
			},
		},
	}
}

func TestClusterDispatcher_SkipsClusterAlreadyProvisioning(t *testing.T) {
	var calls int32
	blockCh := make(chan struct{})
	provisionFn := func(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error {
		atomic.AddInt32(&calls, 1)
		<-blockCh
		return nil
	}

	m := sampleClusterManifest("myapp-postgres")
	d := NewClusterDispatcherForTest(provisionFn)
	d.DispatchChangedClusters(context.Background(), m, "hash1")
	time.Sleep(100 * time.Millisecond)
	d.DispatchChangedClusters(context.Background(), m, "hash1")
	time.Sleep(100 * time.Millisecond)

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("provisionFunc called %d times while the cluster's lock was held, want exactly 1", got)
	}
	close(blockCh)
}

func TestClusterDispatcher_ProvisionsDifferentClustersConcurrently(t *testing.T) {
	var startWg, doneWg sync.WaitGroup
	startWg.Add(2)
	doneWg.Add(2)
	provisionFn := func(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error {
		startWg.Done()
		startWg.Wait()
		doneWg.Done()
		return nil
	}

	m := &manifest.Manifest{
		DatabaseClusters: []manifest.DatabaseCluster{
			{Name: "cluster-a", Databases: []manifest.Database{{Name: "a", Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}}}}},
			{Name: "cluster-b", Databases: []manifest.Database{{Name: "b", Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}}}}},
		},
	}

	d := NewClusterDispatcherForTest(provisionFn)
	d.DispatchChangedClusters(context.Background(), m, "hash1")

	done := make(chan struct{})
	go func() { doneWg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("both clusters' provisionFunc were not called within 5s, want both to run concurrently (a serialized dispatcher would deadlock on the shared startWg barrier)")
	}
}

func TestClusterDispatcher_CommitsSnapshotOnlyAfterSuccess(t *testing.T) {
	m := sampleClusterManifest("myapp-postgres")

	var calls int32
	failThenSucceed := func(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error {
		if atomic.AddInt32(&calls, 1) == 1 {
			return errClusterAlwaysFail
		}
		return nil
	}

	d := NewClusterDispatcherForTest(failThenSucceed)
	d.DispatchChangedClustersSync(context.Background(), m, "hash1")
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("provisionFunc called %d times after first dispatch, want 1", calls)
	}

	d.DispatchChangedClustersSync(context.Background(), m, "hash1")
	if atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("provisionFunc called %d times after second dispatch, want 2 (failed attempt must not commit the snapshot)", calls)
	}

	d.DispatchChangedClustersSync(context.Background(), m, "hash1")
	if atomic.LoadInt32(&calls) != 2 {
		t.Errorf("provisionFunc called %d times after a third dispatch following success, want 2 (success must commit the snapshot, so an unchanged cluster is not re-provisioned)", calls)
	}
}

func TestClusterDispatcher_RetriesFailedClusterAfterCooldownButNotBeforeIt(t *testing.T) {
	m := sampleClusterManifest("myapp-postgres")

	var calls int32
	provisionFn := func(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error {
		atomic.AddInt32(&calls, 1)
		return errClusterAlwaysFail
	}

	d := NewClusterDispatcherForTest(provisionFn)
	d.FailureCooldown = 200 * time.Millisecond

	d.DispatchChangedClustersSync(context.Background(), m, "hash1")
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("calls = %d after first attempt, want 1", got)
	}

	d.DispatchChangedClustersSync(context.Background(), m, "hash1")
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("calls = %d immediately after a failed attempt, want 1 (still cooling down, must not retry yet)", got)
	}

	time.Sleep(250 * time.Millisecond)
	d.DispatchChangedClustersSync(context.Background(), m, "hash1")
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("calls = %d after cooldown elapsed, want 2 (a persistently failing cluster must keep being retried)", got)
	}
}
