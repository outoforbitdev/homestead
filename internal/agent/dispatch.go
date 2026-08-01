package agent

import (
	"context"
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/outoforbitdev/homestead/internal/deployment"
	"github.com/outoforbitdev/homestead/internal/manifest"
)

// deployFunc matches deployment.Orchestrator.DeployStack's signature,
// factored out so tests can substitute a fake without a real Docker
// Swarm daemon.
type deployFunc func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changed []string) error

// attemptRecord tracks the outcome of a stack's most recent deployment
// attempt, used to throttle retries of a persistently failing stack (see
// FailureCooldown).
type attemptRecord struct {
	at     time.Time
	failed bool
}

// Dispatcher tracks per-stack deployment locks (technical-design.md
// Section 11.5) and the last successfully deployed snapshot of each
// stack, across polls.
type Dispatcher struct {
	RepoRoot string

	// FailureCooldown is the minimum time that must pass after a failed
	// deployment attempt before that same stack is dispatched again.
	// Since DispatchChangedStacks/DispatchChangedStacksSync are now
	// called on every poll (not just when the manifest SHA changes), a
	// persistently broken stack would otherwise be redispatched every
	// single poll interval forever; this cooldown keeps it eventually
	// retried, just not on every poll. A stack that is currently
	// deploying (lock held) or has never failed is unaffected.
	FailureCooldown time.Duration

	deployFunc deployFunc
	locks      sync.Map // stack name -> *sync.Mutex

	mu          sync.Mutex
	snapshots   map[string]deployment.StackSnapshot
	lastAttempt map[string]attemptRecord
}

// NewDispatcher constructs a Dispatcher backed by a real Orchestrator.
func NewDispatcher(o *deployment.Orchestrator, repoRoot string) *Dispatcher {
	return &Dispatcher{
		RepoRoot:        repoRoot,
		FailureCooldown: 5 * time.Minute,
		deployFunc:      o.DeployStack,
		snapshots:       make(map[string]deployment.StackSnapshot),
		lastAttempt:     make(map[string]attemptRecord),
	}
}

// shouldSkipCooldown reports whether stackName failed recently enough
// that it should not be dispatched again yet.
func (d *Dispatcher) shouldSkipCooldown(stackName string) bool {
	d.mu.Lock()
	last, hadAttempt := d.lastAttempt[stackName]
	d.mu.Unlock()
	if hadAttempt && last.failed && time.Since(last.at) < d.FailureCooldown {
		log.Printf("homestead: stack %s still cooling down after a recent failed deployment attempt, retry possible after %s", stackName, last.at.Add(d.FailureCooldown).Format(time.RFC3339))
		return true
	}
	return false
}

// recordAttempt stores the outcome of a deployment attempt for stackName,
// and commits snapshot as the stack's new baseline if the attempt
// succeeded.
func (d *Dispatcher) recordAttempt(stackName string, snapshot deployment.StackSnapshot, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastAttempt[stackName] = attemptRecord{at: time.Now(), failed: err != nil}
	if err == nil {
		d.snapshots[stackName] = snapshot
	}
}

// resolveComposePath joins composePath onto repoRoot unless it is already
// absolute.
func resolveComposePath(repoRoot, composePath string) string {
	if filepath.IsAbs(composePath) {
		return composePath
	}
	return filepath.Join(repoRoot, composePath)
}

// DispatchChangedStacks diffs m against the dispatcher's current
// snapshots and, for each changed stack whose lock isn't already held and
// which isn't still cooling down after a recent failure, starts a
// deployment goroutine (fire-and-forget). If a stack's lock is already
// held, its change is silently skipped this poll, the next poll's own
// diff will notice the same stack is still behind and try again once the
// lock is free (technical-design.md Section 11.5).
func (d *Dispatcher) DispatchChangedStacks(ctx context.Context, m *manifest.Manifest, manifestHash string) {
	d.mu.Lock()
	changedServices, newSnapshots, err := deployment.DetectChanges(m, d.snapshots, d.RepoRoot)
	d.mu.Unlock()
	if err != nil {
		log.Printf("homestead: change detection failed: %v", err)
		return
	}

	stacksByName := make(map[string]manifest.Stack, len(m.Stacks))
	for _, s := range m.Stacks {
		stacksByName[s.Name] = s
	}

	for stackName, changed := range changedServices {
		if d.shouldSkipCooldown(stackName) {
			continue
		}

		lockValue, _ := d.locks.LoadOrStore(stackName, &sync.Mutex{})
		lock := lockValue.(*sync.Mutex)
		if !lock.TryLock() {
			log.Printf("homestead: stack %s is already deploying, skipping this poll", stackName)
			continue
		}

		stack := stacksByName[stackName]
		snapshot := newSnapshots[stackName]
		go func(stackName string, stack manifest.Stack, changed []string, snapshot deployment.StackSnapshot) {
			defer lock.Unlock()
			composePath := resolveComposePath(d.RepoRoot, stack.Compose)
			err := d.deployFunc(ctx, manifestHash, stackName, composePath, stack.Services, changed)
			d.recordAttempt(stackName, snapshot, err)
			if err != nil {
				log.Printf("homestead: deployment failed for stack %s: %v", stackName, err)
				return
			}
			log.Printf("homestead: deployment succeeded for stack %s", stackName)
		}(stackName, stack, changed, snapshot)
	}
}

// DispatchChangedStacksSync is DispatchChangedStacks but runs each
// deployment inline rather than in a goroutine, for deterministic tests.
func (d *Dispatcher) DispatchChangedStacksSync(ctx context.Context, m *manifest.Manifest, manifestHash string) {
	d.mu.Lock()
	changedServices, newSnapshots, err := deployment.DetectChanges(m, d.snapshots, d.RepoRoot)
	d.mu.Unlock()
	if err != nil {
		log.Printf("homestead: change detection failed: %v", err)
		return
	}

	stacksByName := make(map[string]manifest.Stack, len(m.Stacks))
	for _, s := range m.Stacks {
		stacksByName[s.Name] = s
	}

	for stackName, changed := range changedServices {
		if d.shouldSkipCooldown(stackName) {
			continue
		}

		lockValue, _ := d.locks.LoadOrStore(stackName, &sync.Mutex{})
		lock := lockValue.(*sync.Mutex)
		if !lock.TryLock() {
			log.Printf("homestead: stack %s is already deploying, skipping this poll", stackName)
			continue
		}
		stack := stacksByName[stackName]
		snapshot := newSnapshots[stackName]
		composePath := resolveComposePath(d.RepoRoot, stack.Compose)
		err := d.deployFunc(ctx, manifestHash, stackName, composePath, stack.Services, changed)
		d.recordAttempt(stackName, snapshot, err)
		lock.Unlock()
	}
}
