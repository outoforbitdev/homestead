package agent

import (
	"context"
	"log"
	"sync"

	"github.com/outoforbitdev/homestead/internal/deployment"
	"github.com/outoforbitdev/homestead/internal/manifest"
)

// deployFunc matches deployment.Orchestrator.DeployStack's signature,
// factored out so tests can substitute a fake without a real Docker
// Swarm daemon.
type deployFunc func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changedServices []string) error

// Dispatcher tracks per-stack deployment locks (technical-design.md
// Section 11.5) and the last successfully deployed snapshot of each
// stack, across polls.
type Dispatcher struct {
	RepoRoot string

	deployFunc deployFunc
	locks      sync.Map // stack name -> *sync.Mutex

	mu        sync.Mutex
	snapshots map[string]deployment.StackSnapshot
}

// NewDispatcher constructs a Dispatcher backed by a real Orchestrator.
func NewDispatcher(o *deployment.Orchestrator, repoRoot string) *Dispatcher {
	return &Dispatcher{
		RepoRoot:   repoRoot,
		deployFunc: o.DeployStack,
		snapshots:  make(map[string]deployment.StackSnapshot),
	}
}

// DispatchChangedStacks diffs m against the dispatcher's current
// snapshots and, for each changed stack whose lock isn't already held,
// starts a deployment goroutine (fire-and-forget). If a stack's lock is
// already held, its change is silently skipped this poll, the next
// poll's own diff will notice the same stack is still behind and try
// again once the lock is free (technical-design.md Section 11.5).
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
		lockValue, _ := d.locks.LoadOrStore(stackName, &sync.Mutex{})
		lock := lockValue.(*sync.Mutex)
		if !lock.TryLock() {
			continue // already deploying; next poll's diff will retry
		}

		stack := stacksByName[stackName]
		snapshot := newSnapshots[stackName]
		go func(stackName string, stack manifest.Stack, changed []string, snapshot deployment.StackSnapshot) {
			defer lock.Unlock()
			composePath := stack.Compose
			if !isAbs(composePath) {
				composePath = d.RepoRoot + "/" + composePath
			}
			err := d.deployFunc(ctx, manifestHash, stackName, composePath, stack.Services, changed)
			if err != nil {
				log.Printf("homestead: deployment failed for stack %s: %v", stackName, err)
				return
			}
			d.mu.Lock()
			d.snapshots[stackName] = snapshot
			d.mu.Unlock()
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
		lockValue, _ := d.locks.LoadOrStore(stackName, &sync.Mutex{})
		lock := lockValue.(*sync.Mutex)
		if !lock.TryLock() {
			continue
		}
		stack := stacksByName[stackName]
		snapshot := newSnapshots[stackName]
		composePath := stack.Compose
		if !isAbs(composePath) {
			composePath = d.RepoRoot + "/" + composePath
		}
		err := d.deployFunc(ctx, manifestHash, stackName, composePath, stack.Services, changed)
		if err == nil {
			d.mu.Lock()
			d.snapshots[stackName] = snapshot
			d.mu.Unlock()
		}
		lock.Unlock()
	}
}

func isAbs(path string) bool {
	return len(path) > 0 && path[0] == '/'
}
