// Package deployment implements the application stack deployment pipeline
// (technical-design.md Section 11): change detection, the docker stack
// deploy subprocess wrapper, Swarm health polling, and the retry-capable
// orchestrator that ties them together. Database cluster provisioning
// (Section 12) is out of scope until Milestone 8/9.
package deployment

import (
	"fmt"
	"path/filepath"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// ServiceSnapshot captures everything change detection needs to compare a
// single service between polls.
type ServiceSnapshot struct {
	Image   string
	Secrets []string
}

// StackSnapshot captures everything change detection needs to compare a
// whole stack between polls: each service's snapshot, plus the compose
// file's own content hash. The hash is tracked separately from each
// service's Image, since a compose-only edit (a new port mapping, a new
// volume, a new healthcheck) can change the file's content without
// changing any service's image tag or the manifest's secret list.
type StackSnapshot struct {
	ComposeHash string
	Services    map[string]ServiceSnapshot
}

// DetectChanges compares m's stacks against prevSnapshots (the last
// successfully deployed state; an absent entry means "never deployed"),
// returning, per stack, the names of services that changed
// (technical-design.md Section 11.2: image tag, secret key list, or the
// compose file's own content hash), and the freshly computed snapshot for
// every stack in m regardless of whether anything changed. repoRoot is the
// local git clone's root directory that each stack's Compose path is
// relative to.
func DetectChanges(m *manifest.Manifest, prevSnapshots map[string]StackSnapshot, repoRoot string) (map[string][]string, map[string]StackSnapshot, error) {
	changedServices := make(map[string][]string)
	newSnapshots := make(map[string]StackSnapshot, len(m.Stacks))

	for _, stack := range m.Stacks {
		composePath := filepath.Join(repoRoot, stack.Compose)
		hash, err := composeFileHash(composePath)
		if err != nil {
			return nil, nil, fmt.Errorf("stacks[%s]: %w", stack.Name, err)
		}

		prevStack, hadPrevStack := prevSnapshots[stack.Name]

		services := make(map[string]ServiceSnapshot, len(stack.Services))
		var changed []string
		for name, svc := range stack.Services {
			image, err := serviceImage(composePath, name)
			if err != nil {
				return nil, nil, fmt.Errorf("stacks[%s]: %w", stack.Name, err)
			}
			snap := ServiceSnapshot{Image: image, Secrets: append([]string(nil), svc.Secrets...)}
			services[name] = snap

			prevSvc, hadPrevSvc := ServiceSnapshot{}, false
			if hadPrevStack {
				prevSvc, hadPrevSvc = prevStack.Services[name]
			}
			composeChanged := !hadPrevStack || prevStack.ComposeHash != hash
			if !hadPrevSvc || composeChanged || !snapshotsEqual(prevSvc, snap) {
				changed = append(changed, name)
			}
		}

		if len(changed) > 0 {
			changedServices[stack.Name] = changed
		}
		newSnapshots[stack.Name] = StackSnapshot{ComposeHash: hash, Services: services}
	}

	return changedServices, newSnapshots, nil
}

// snapshotsEqual reports whether two ServiceSnapshots represent the same
// deployed state (same image, same secret list in the same order, a
// reordering with no other change is treated as a change, which is
// harmless: it just causes one extra, no-op-safe redeploy).
func snapshotsEqual(a, b ServiceSnapshot) bool {
	if a.Image != b.Image {
		return false
	}
	if len(a.Secrets) != len(b.Secrets) {
		return false
	}
	for i := range a.Secrets {
		if a.Secrets[i] != b.Secrets[i] {
			return false
		}
	}
	return true
}
