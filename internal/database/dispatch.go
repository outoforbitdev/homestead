package database

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// provisionFunc matches ClusterOrchestrator.ProvisionCluster's signature,
// factored out so tests can substitute a fake without a real Docker
// Swarm daemon.
type provisionFunc func(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error

// clusterAttemptRecord tracks the outcome of a cluster's most recent
// provisioning attempt, used to throttle retries of a persistently
// failing cluster (see ClusterDispatcher.FailureCooldown).
type clusterAttemptRecord struct {
	at     time.Time
	failed bool
}

// ClusterDispatcher tracks per-cluster provisioning locks and the last
// successfully provisioned snapshot of each cluster, across polls.
// Mirrors internal/agent.Dispatcher's design (technical-design.md
// Section 11.5), including dispatching on every poll (not just when the
// manifest hash changes) with a per-cluster failure cooldown, the exact
// lesson Milestone 7's final review surfaced: a dispatcher that only
// runs on a hash change silently stops retrying a lock-contended or
// permanently-failing entity once the hash stops moving.
type ClusterDispatcher struct {
	// FailureCooldown is the minimum time that must pass after a failed
	// provisioning attempt before that same cluster is dispatched again.
	// Since DispatchChangedClusters/DispatchChangedClustersSync are
	// called on every poll (not just when the manifest hash changes), a
	// persistently broken cluster would otherwise be redispatched every
	// single poll interval forever; this cooldown keeps it eventually
	// retried, just not on every poll. A cluster that is currently
	// provisioning (lock held) or has never failed is unaffected.
	FailureCooldown time.Duration

	provisionFunc provisionFunc
	locks         sync.Map // cluster name -> *sync.Mutex

	mu          sync.Mutex
	snapshots   map[string]ClusterSnapshot
	lastAttempt map[string]clusterAttemptRecord
}

// NewClusterDispatcher constructs a ClusterDispatcher backed by a real
// ClusterOrchestrator.
func NewClusterDispatcher(o *ClusterOrchestrator) *ClusterDispatcher {
	return &ClusterDispatcher{
		FailureCooldown: 5 * time.Minute,
		provisionFunc:   o.ProvisionCluster,
		snapshots:       make(map[string]ClusterSnapshot),
		lastAttempt:     make(map[string]clusterAttemptRecord),
	}
}

// shouldSkipCooldown reports whether clusterName failed recently enough
// that it should not be dispatched again yet.
func (d *ClusterDispatcher) shouldSkipCooldown(clusterName string) bool {
	d.mu.Lock()
	last, hadAttempt := d.lastAttempt[clusterName]
	d.mu.Unlock()
	if hadAttempt && last.failed && time.Since(last.at) < d.FailureCooldown {
		log.Printf("homestead: cluster %s still cooling down after a recent failed provisioning attempt, retry possible after %s", clusterName, last.at.Add(d.FailureCooldown).Format(time.RFC3339))
		return true
	}
	return false
}

// recordAttempt stores the outcome of a provisioning attempt for
// clusterName, and commits snapshot as the cluster's new baseline if the
// attempt succeeded.
func (d *ClusterDispatcher) recordAttempt(clusterName string, snapshot ClusterSnapshot, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastAttempt[clusterName] = clusterAttemptRecord{at: time.Now(), failed: err != nil}
	if err == nil {
		d.snapshots[clusterName] = snapshot
	}
}

// DispatchChangedClusters diffs m against the dispatcher's current
// snapshots and, for each changed cluster whose lock isn't already held
// and isn't within its failure cooldown, starts a provisioning goroutine
// (fire-and-forget). If a cluster's lock is already held, its change is
// silently skipped this poll; the next poll's own diff will notice the
// same cluster is still behind and try again once the lock is free
// (technical-design.md Section 11.5).
func (d *ClusterDispatcher) DispatchChangedClusters(ctx context.Context, m *manifest.Manifest, manifestHash string) {
	d.mu.Lock()
	changed, newSnapshots := DetectClusterChanges(m, d.snapshots)
	d.mu.Unlock()

	clustersByName := make(map[string]manifest.DatabaseCluster, len(m.DatabaseClusters))
	for _, c := range m.DatabaseClusters {
		clustersByName[c.Name] = c
	}

	for _, name := range changed {
		if d.shouldSkipCooldown(name) {
			continue
		}
		lockValue, _ := d.locks.LoadOrStore(name, &sync.Mutex{})
		lock := lockValue.(*sync.Mutex)
		if !lock.TryLock() {
			log.Printf("homestead: cluster %s is already provisioning, skipping this poll", name)
			continue
		}

		cluster := clustersByName[name]
		snapshot := newSnapshots[name]
		go func(name string, cluster manifest.DatabaseCluster, snapshot ClusterSnapshot) {
			defer lock.Unlock()
			err := d.provisionFunc(ctx, manifestHash, cluster)
			d.recordAttempt(name, snapshot, err)
			if err != nil {
				log.Printf("homestead: cluster provisioning failed for %s: %v", name, err)
				return
			}
			log.Printf("homestead: cluster provisioning succeeded for %s", name)
		}(name, cluster, snapshot)
	}
}

// DispatchChangedClustersSync is DispatchChangedClusters but runs each
// provisioning attempt inline rather than in a goroutine, for
// deterministic tests.
func (d *ClusterDispatcher) DispatchChangedClustersSync(ctx context.Context, m *manifest.Manifest, manifestHash string) {
	d.mu.Lock()
	changed, newSnapshots := DetectClusterChanges(m, d.snapshots)
	d.mu.Unlock()

	clustersByName := make(map[string]manifest.DatabaseCluster, len(m.DatabaseClusters))
	for _, c := range m.DatabaseClusters {
		clustersByName[c.Name] = c
	}

	for _, name := range changed {
		if d.shouldSkipCooldown(name) {
			continue
		}
		lockValue, _ := d.locks.LoadOrStore(name, &sync.Mutex{})
		lock := lockValue.(*sync.Mutex)
		if !lock.TryLock() {
			log.Printf("homestead: cluster %s is already provisioning, skipping this poll", name)
			continue
		}
		cluster := clustersByName[name]
		snapshot := newSnapshots[name]
		err := d.provisionFunc(ctx, manifestHash, cluster)
		d.recordAttempt(name, snapshot, err)
		lock.Unlock()
	}
}
