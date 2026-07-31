# Milestone 7: Application Stack Deployment Pipeline Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The agent deploys a real, no-database application stack end to end: detects a manifest/compose change, fetches secrets, runs `docker stack deploy`, waits for health, records the outcome, and retries with exponential backoff on failure, without blocking other stacks.

**Architecture:** A new `internal/deployment` package holds four independent, individually testable pieces: change detection (pure, compares the manifest + compose files on disk against the last successfully deployed snapshot), a `docker stack deploy` subprocess wrapper, a Swarm health-poller, and an `Orchestrator` that ties them together with the state store and secret provider into the full retry-capable deployment sequence. `internal/agent` gains the dispatch logic that turns "a stack changed" into "a deployment goroutine is running for it," including the per-stack lock. `cmd/agent/main.go`'s poll loop calls into this instead of just logging "manifest changed."

**Tech Stack:** Go stdlib only (`os/exec`, `crypto/sha256`, `sync`, `time`) plus this project's existing `gopkg.in/yaml.v3` for compose parsing. No new third-party dependencies.

## Global Constraints

- Deployment sequence follows technical-design.md Section 11.3, database steps (2a-2c) omitted, those are added in Milestone 9. Only steps 1, 3, 4, 5, 6 apply this milestone.
- `RecordDeployment`/`UpdateDeployment`/`UpdateServiceState` are scoped one row per (stack, service), user-confirmed decision. A single `docker stack deploy` call still covers the whole stack (Swarm has no per-service deploy primitive), and retry/backoff plus the per-stack lock operate at stack granularity, but only the services Section 11.2 change detection actually flagged get new deployment/service_state rows.
- Retry schedule (Section 11.4): attempt 1 immediate, then wait `RetryBaseInterval`, `2×RetryBaseInterval`, `4×RetryBaseInterval` before attempts 2, 3, 4, using the existing `cfg.Deployment.RetryBaseInterval` (default 30s) and `cfg.Deployment.MaxRetries` (default 3, meaning 4 total attempts) config fields already defined in `internal/config` since Milestone 1. No new config fields.
- Per-stack deployment lock via a `sync.Map` keyed by stack name (Section 11.5), two deployments for the same stack never run concurrently; different stacks always deploy concurrently; a failing stack never blocks another stack.
- Secrets are injected via the deploy subprocess's environment only, never written to disk, never shell-interpolated (Section 10.2, Section 15.4).
- No new third-party dependencies. Go module floor stays at `1.24.0`.
- Shell out to the real `docker` CLI via `os/exec` (matching the established project pattern from `internal/docker`/`internal/network`/the git provider), not the Docker Engine SDK.
- The Milestone 5 temporary debug secret-fetch hook (`debugFetchSecretsIfConfigured` in `cmd/agent/main.go`) is deleted in this milestone, since real `GetSecrets` usage in the deployment sequence now supersedes it (this was explicitly flagged as its deletion trigger in Milestone 5's own code comment).

---

## File Structure

- `internal/deployment/snapshot.go`, create: `ServiceSnapshot`, `StackSnapshot`, `DetectChanges` (change detection, Section 11.2).
- `internal/deployment/snapshot_test.go`, create.
- `internal/deployment/compose.go`, create: `serviceImage` (reads a service's `image:` from a compose file), `composeFileHash`.
- `internal/deployment/compose_test.go`, create.
- `internal/deployment/deploy.go`, create: `StackDeploy` (the `docker stack deploy` subprocess wrapper).
- `internal/deployment/deploy_test.go`, create.
- `internal/deployment/health.go`, create: `WaitForHealthy` (Swarm health polling).
- `internal/deployment/health_test.go`, create.
- `internal/deployment/orchestrator.go`, create: `Orchestrator`, `DeployStack` (the full retry-capable sequence).
- `internal/deployment/orchestrator_test.go`, create.
- `internal/agent/dispatch.go`, create: `Dispatcher`, `DispatchChangedStacks` (per-stack lock + goroutine dispatch).
- `internal/agent/dispatch_test.go`, create.
- `cmd/agent/main.go`, modify: wire the `Dispatcher` into the poll loop, delete the Milestone 5 debug hook.
- `test/e2e/deployment_test.go`, create: real stack deploy, rolling update, and retry/failure e2e tests.

---

### Task 1: Change Detection

**Files:**
- Create: `internal/deployment/snapshot.go`
- Test: `internal/deployment/snapshot_test.go`

**Interfaces:**
- Consumes: `github.com/outoforbitdev/homestead/internal/manifest.Manifest`, `.Stack`, `.Service` (existing types, read `internal/manifest/manifest.go` directly to confirm field names: `Stack{Name, Compose string, Services map[string]Service}`, `Service{Type, SecretProject string, Secrets []string}`).
- Produces (used by Task 6's dispatcher and Task 4's orchestrator):
  ```go
  package deployment

  type ServiceSnapshot struct {
      Image   string
      Secrets []string
  }

  type StackSnapshot struct {
      ComposeHash string
      Services    map[string]ServiceSnapshot
  }

  // DetectChanges returns, for each stack in m, the names of services that
  // changed since prevSnapshots, and the freshly computed snapshot for
  // every stack in m (whether or not anything changed). The caller decides
  // when to adopt newSnapshots[stackName] as the new baseline for future
  // comparisons, only once that stack's deployment actually succeeds, so
  // a failed deploy keeps being flagged as changed on every subsequent
  // poll until it's fixed.
  func DetectChanges(m *manifest.Manifest, prevSnapshots map[string]StackSnapshot, repoRoot string) (changedServices map[string][]string, newSnapshots map[string]StackSnapshot, err error)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/deployment/snapshot_test.go`:

```go
package deployment

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

func writeTestCompose(t *testing.T, repoRoot, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(repoRoot, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("creating compose dir: %v", err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
}

func TestDetectChanges_NewStackIsFullyChanged(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{
				Name:    "myapp",
				Compose: "stacks/myapp.yml",
				Services: map[string]manifest.Service{
					"api": {Secrets: []string{"API_KEY"}},
				},
			},
		},
	}

	changed, newSnapshots, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"]", changed["myapp"])
	}
	snap, ok := newSnapshots["myapp"]
	if !ok {
		t.Fatal("newSnapshots has no entry for \"myapp\"")
	}
	if snap.Services["api"].Image != "nginx:1.25" {
		t.Errorf("newSnapshots[\"myapp\"].Services[\"api\"].Image = %q, want %q", snap.Services["api"].Image, "nginx:1.25")
	}
}

func TestDetectChanges_UnchangedStackReportsNoChanges(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{
				Name:    "myapp",
				Compose: "stacks/myapp.yml",
				Services: map[string]manifest.Service{
					"api": {Secrets: []string{"API_KEY"}},
				},
			},
		},
	}

	_, firstSnapshots, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("first DetectChanges() returned unexpected error: %v", err)
	}

	changed, _, err := DetectChanges(m, firstSnapshots, repoRoot)
	if err != nil {
		t.Fatalf("second DetectChanges() returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 0 {
		t.Errorf("changed[\"myapp\"] = %v, want empty (nothing changed since the snapshot was taken)", changed["myapp"])
	}
}

func TestDetectChanges_ImageTagChangeIsDetected(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"api": {}}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.27\n")
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() after image change returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"] after an image tag change", changed["myapp"])
	}
}

func TestDetectChanges_SecretListChangeIsDetected(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{
				"api": {Secrets: []string{"API_KEY"}},
			}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	m.Stacks[0].Services["api"] = manifest.Service{Secrets: []string{"API_KEY", "DB_PASSWORD"}}
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() after secret list change returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"] after a secret list change", changed["myapp"])
	}
}

func TestDetectChanges_ComposeFileContentChangeIsDetected(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n    ports:\n      - \"8080:8080\"\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"api": {}}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	// Same image, same secrets, but the compose file's own content changed
	// (a new port mapping), this must still count as a change (Section
	// 11.2's compose file content hash), even though neither Image nor
	// Secrets differ.
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n    ports:\n      - \"9090:8080\"\n")
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() after compose content change returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"] after a compose-file-only content change", changed["myapp"])
	}
}

func TestDetectChanges_OnlyChangedServiceIsReportedInMultiServiceStack(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n  worker:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{
				"api":    {},
				"worker": {},
			}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	m.Stacks[0].Services["api"] = manifest.Service{Secrets: []string{"NEW_SECRET"}}
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want exactly [\"api\"] (worker's manifest entry and compose content are both unchanged, even though the compose file's overall content hash changed due to api's own definition, worker's own image/secrets snapshot did not change)", changed["myapp"])
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/deployment/... -v`
Expected: build FAILs (package/types don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/deployment/snapshot.go`:

```go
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
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/deployment/... -v`
Expected: build still FAILs at this point, because `serviceImage` and `composeFileHash` (used above) are defined in Task 2, not yet written. This is expected, proceed directly to Task 2 before running tests; Task 2's Step 4 is where this task's tests are confirmed passing (both tasks' tests live in the same package and must compile together).

- [ ] **Step 5: Commit** (deferred to the end of Task 2, since Task 1 doesn't compile standalone, see Task 2's Step 5)

---

### Task 2: Compose File Parsing (Image Extraction + Content Hash)

**Files:**
- Create: `internal/deployment/compose.go`
- Test: `internal/deployment/compose_test.go`

**Interfaces:**
- Consumes: nothing from other tasks.
- Produces (used by Task 1's `DetectChanges`, and Task 4's orchestrator):
  ```go
  package deployment

  // serviceImage reads composePath and returns the named service's image
  // reference.
  func serviceImage(composePath, serviceName string) (string, error)

  // composeFileHash returns a hex-encoded SHA-256 hash of composePath's
  // raw file content.
  func composeFileHash(composePath string) (string, error)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/deployment/compose_test.go`:

```go
package deployment

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServiceImage_ReturnsImageForNamedService(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.25\n  worker:\n    image: myrepo/worker:2.0\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	got, err := serviceImage(path, "worker")
	if err != nil {
		t.Fatalf("serviceImage() returned unexpected error: %v", err)
	}
	if got != "myrepo/worker:2.0" {
		t.Errorf("serviceImage() = %q, want %q", got, "myrepo/worker:2.0")
	}
}

func TestServiceImage_MissingServiceReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	_, err := serviceImage(path, "does-not-exist")
	if err == nil {
		t.Fatal("serviceImage() returned nil error for a service not in the compose file, want an error")
	}
}

func TestComposeFileHash_SameContentSameHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	content := "services:\n  api:\n    image: nginx:1.25\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	h1, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() returned unexpected error: %v", err)
	}
	h2, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() (second call) returned unexpected error: %v", err)
	}
	if h1 != h2 {
		t.Errorf("composeFileHash() returned different hashes for unchanged content: %q vs %q", h1, h2)
	}
}

func TestComposeFileHash_DifferentContentDifferentHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")

	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
	h1, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() returned unexpected error: %v", err)
	}

	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.27\n"), 0o644); err != nil {
		t.Fatalf("rewriting compose file: %v", err)
	}
	h2, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() (second call) returned unexpected error: %v", err)
	}
	if h1 == h2 {
		t.Error("composeFileHash() returned the same hash for different content")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/deployment/... -v`
Expected: build FAILs (`serviceImage`, `composeFileHash` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/deployment/compose.go`:

```go
package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// composeFile is the minimal shape needed to read a service's image
// reference out of a Docker Compose file.
type composeFile struct {
	Services map[string]struct {
		Image string `yaml:"image"`
	} `yaml:"services"`
}

// serviceImage reads composePath and returns serviceName's image
// reference, or an error if the file can't be read/parsed or the service
// isn't present.
func serviceImage(composePath, serviceName string) (string, error) {
	data, err := os.ReadFile(composePath)
	if err != nil {
		return "", fmt.Errorf("reading compose file %s: %w", composePath, err)
	}
	var cf composeFile
	if err := yaml.Unmarshal(data, &cf); err != nil {
		return "", fmt.Errorf("parsing compose file %s: %w", composePath, err)
	}
	svc, ok := cf.Services[serviceName]
	if !ok {
		return "", fmt.Errorf("compose file %s has no service %q", composePath, serviceName)
	}
	return svc.Image, nil
}

// composeFileHash returns a hex-encoded SHA-256 hash of composePath's raw
// file content, used by change detection to notice compose-only edits
// that don't change any service's image or the manifest's secret list
// (technical-design.md Section 11.2).
func composeFileHash(composePath string) (string, error) {
	data, err := os.ReadFile(composePath)
	if err != nil {
		return "", fmt.Errorf("reading compose file %s: %w", composePath, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/deployment/... -v`
Expected: PASS for every test in the package so far (both Task 1's and Task 2's), since `internal/deployment` now compiles as a whole.

- [ ] **Step 5: Commit**

```bash
git add internal/deployment/snapshot.go internal/deployment/snapshot_test.go internal/deployment/compose.go internal/deployment/compose_test.go
git commit -m "feat(deployment): add stack change detection and compose file parsing"
```

---

### Task 3: Docker Stack Deploy + Health Polling

**Files:**
- Create: `internal/deployment/deploy.go`
- Test: `internal/deployment/deploy_test.go`
- Create: `internal/deployment/health.go`
- Test: `internal/deployment/health_test.go`

**Interfaces:**
- Consumes: nothing from other tasks (this task's tests need Docker Swarm active, matching the `skipUnlessSwarmActive` pattern already established in `internal/network/network_test.go`, import `github.com/outoforbitdev/homestead/internal/docker` for `docker.VerifySwarmActive`).
- Produces (used by Task 4's orchestrator):
  ```go
  package deployment

  // StackDeploy runs "docker stack deploy" for stackName using the
  // compose file at composePath, with env as the subprocess environment
  // (secrets are injected this way, never via shell interpolation).
  func StackDeploy(ctx context.Context, stackName, composePath string, env []string) error

  // WaitForHealthy polls "docker stack services" until every service
  // named in serviceNames (bare service names, not the
  // "<stack>_<service>" Swarm-qualified form) has reached its desired
  // replica count, or returns a timeout error after timeout elapses.
  func WaitForHealthy(ctx context.Context, stackName string, serviceNames []string, timeout time.Duration) error
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/deployment/deploy_test.go`:

```go
package deployment

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

func writeDeployTestCompose(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
	return path
}

func TestStackDeploy_DeploysARealStack(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-deploy-test-%d", time.Now().UnixNano())
	composePath := writeDeployTestCompose(t, "services:\n  web:\n    image: nginx:latest\n")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	if err := StackDeploy(context.Background(), stackName, composePath, os.Environ()); err != nil {
		t.Fatalf("StackDeploy() returned unexpected error: %v", err)
	}

	if err := exec.Command("docker", "stack", "services", stackName).Run(); err != nil {
		t.Errorf("docker stack services %s failed after StackDeploy(), want the stack to exist: %v", stackName, err)
	}
}

func TestStackDeploy_InvalidComposeReturnsDescriptiveError(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-deploy-test-%d", time.Now().UnixNano())
	composePath := writeDeployTestCompose(t, "this is not: [valid, compose")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	err := StackDeploy(context.Background(), stackName, composePath, os.Environ())
	if err == nil {
		t.Fatal("StackDeploy() returned nil error for an invalid compose file, want an error")
	}
}
```

Create `internal/deployment/health_test.go`:

```go
package deployment

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestWaitForHealthy_ReturnsNilOnceServiceReachesDesiredReplicas(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-health-test-%d", time.Now().UnixNano())
	composePath := writeDeployTestCompose(t, "services:\n  web:\n    image: nginx:latest\n    deploy:\n      replicas: 1\n")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	if err := StackDeploy(context.Background(), stackName, composePath, os.Environ()); err != nil {
		t.Fatalf("StackDeploy() returned unexpected error: %v", err)
	}

	if err := WaitForHealthy(context.Background(), stackName, []string{"web"}, 60*time.Second); err != nil {
		t.Errorf("WaitForHealthy() returned unexpected error: %v", err)
	}
}

func TestWaitForHealthy_TimesOutForAServiceThatNeverStarts(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-health-test-%d", time.Now().UnixNano())
	// A nonexistent image tag: the task will never reach Running, so
	// replicas never reach the desired count.
	composePath := writeDeployTestCompose(t, "services:\n  web:\n    image: nginx:this-tag-does-not-exist-xyz123\n    deploy:\n      replicas: 1\n")
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	if err := StackDeploy(context.Background(), stackName, composePath, os.Environ()); err != nil {
		t.Fatalf("StackDeploy() returned unexpected error: %v", err)
	}

	err := WaitForHealthy(context.Background(), stackName, []string{"web"}, 5*time.Second)
	if err == nil {
		t.Fatal("WaitForHealthy() returned nil error for a service that can never become healthy, want a timeout error")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/deployment/... -v`
Expected: build FAILs (`StackDeploy`, `WaitForHealthy` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/deployment/deploy.go`:

```go
package deployment

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// StackDeploy runs "docker stack deploy" for stackName using the compose
// file at composePath (technical-design.md Section 10.2). env becomes the
// subprocess's entire environment, this is how secrets are injected
// (Compose interpolates ${VAR} references from the subprocess environment
// it inherits), never via shell interpolation, and never written to disk.
func StackDeploy(ctx context.Context, stackName, composePath string, env []string) error {
	cmd := exec.CommandContext(ctx, "docker", "stack", "deploy",
		"--compose-file", composePath,
		"--with-registry-auth",
		stackName,
	)
	cmd.Env = env

	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("docker stack deploy %s: %w: %s", stackName, err, exitErr.Stderr)
		}
		return fmt.Errorf("docker stack deploy %s: %w", stackName, err)
	}
	_ = output
	return nil
}
```

Create `internal/deployment/health.go`:

```go
package deployment

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// WaitForHealthy polls "docker stack services" until every service named
// in serviceNames (bare names, not Swarm's "<stack>_<service>" qualified
// form) has reached its desired replica count, or returns a timeout error.
// Reaching desired replica count is the correct signal to poll for rather
// than implementing an independent health check layer: Swarm's own
// rolling-update gate (deploy.update_config.order: start-first) already
// keeps the old task running until the new one's Docker healthcheck
// passes, so a stable replica count implies the healthcheck gate was
// satisfied (technical-design.md Section 10.4).
func WaitForHealthy(ctx context.Context, stackName string, serviceNames []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		healthy, err := allServicesHealthy(ctx, stackName, serviceNames)
		if err != nil {
			return err
		}
		if healthy {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("stack %s: service(s) %v did not reach desired replica count within %s", stackName, serviceNames, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func allServicesHealthy(ctx context.Context, stackName string, serviceNames []string) (bool, error) {
	cmd := exec.CommandContext(ctx, "docker", "stack", "services", stackName, "--format", "{{.Name}}\t{{.Replicas}}")
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return false, fmt.Errorf("docker stack services %s: %w: %s", stackName, err, exitErr.Stderr)
		}
		return false, fmt.Errorf("docker stack services %s: %w", stackName, err)
	}

	replicas := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.SplitN(line, "\t", 2)
		if len(fields) != 2 {
			continue
		}
		replicas[fields[0]] = fields[1]
	}

	for _, service := range serviceNames {
		qualified := stackName + "_" + service
		ratio, ok := replicas[qualified]
		if !ok {
			return false, nil
		}
		parts := strings.SplitN(ratio, "/", 2)
		if len(parts) != 2 || parts[0] != parts[1] || parts[0] == "0" {
			return false, nil
		}
	}
	return true, nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/deployment/... -v -timeout 3m`
Expected: PASS for every test in the package (this involves real Docker Swarm stack deploys, so budget a few minutes; each test cleans up its own stack via `t.Cleanup`).

- [ ] **Step 5: Commit**

```bash
git add internal/deployment/deploy.go internal/deployment/deploy_test.go internal/deployment/health.go internal/deployment/health_test.go
git commit -m "feat(deployment): add docker stack deploy wrapper and Swarm health polling"
```

---

### Task 4: Deployment Orchestrator (Retry-Capable Sequence)

**Files:**
- Create: `internal/deployment/orchestrator.go`
- Test: `internal/deployment/orchestrator_test.go`

**Interfaces:**
- Consumes: Task 1's `serviceImage` (internal to the package, called directly); Task 3's `StackDeploy`, `WaitForHealthy`; `github.com/outoforbitdev/homestead/internal/providers/state.StateStore` (existing interface: `RecordDeployment(ctx, Deployment) (string, error)`, `UpdateDeployment(ctx, id string, status DeploymentStatus, outcome *DeploymentOutcome) error`, `RecordEvent(ctx, deploymentID string, event PipelineEvent) error`, `UpdateServiceState(ctx, ServiceState) error`); `github.com/outoforbitdev/homestead/internal/providers/state.Deployment{StackName, ServiceName, ManifestHash, Image string, Status DeploymentStatus, RetryCount int, StartedAt time.Time, CompletedAt *time.Time}`, `.DeploymentOutcome{RetryCount int, CompletedAt time.Time, Error string}`, `.PipelineEvent{EventType, Message string, Metadata map[string]interface{}, OccurredAt time.Time}`, `.ServiceState{StackName, ServiceName, CurrentImage string, Status ServiceStateStatus, LastDeployedAt *time.Time}`, `.DeploymentStatusPending/Running/Succeeded/Failed`, `.ServiceStateStatusRunning/Degraded/Stopped` (all already defined in `internal/providers/state/types.go`, read that file directly if you want to confirm exact field names); `github.com/outoforbitdev/homestead/internal/providers/secret.SecretProvider` (existing interface: `GetSecrets(ctx, projectRef string, keys []string) (map[string]string, error)`); `github.com/outoforbitdev/homestead/internal/manifest.Service{Type, SecretProject string, Secrets []string}`.
- Produces (used by Task 5's dispatcher):
  ```go
  package deployment

  // Orchestrator runs the retry-capable deployment sequence
  // (technical-design.md Section 11.3, database steps omitted) for a
  // single changed stack.
  type Orchestrator struct {
      StateStore        state.StateStore
      SecretProvider    secret.SecretProvider
      MaxRetries        int
      RetryBaseInterval time.Duration
      HealthTimeout     time.Duration
  }

  // DeployStack runs the sequence for stackName: RecordDeployment (one row
  // per name in changedServices), GetSecrets, StackDeploy (once, covering
  // every service in the compose file, not just changedServices, Swarm
  // has no per-service deploy primitive), WaitForHealthy (only for
  // changedServices), then UpdateDeployment+UpdateServiceState (one row
  // per name in changedServices). Retries the whole sequence up to
  // MaxRetries additional times with exponential backoff
  // (RetryBaseInterval, 2x, 4x) on failure. Returns nil if every changed
  // service became healthy; otherwise the final attempt's error, after
  // marking every changed service's deployment row "failed".
  func (o *Orchestrator) DeployStack(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changedServices []string) error
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/deployment/orchestrator_test.go`. This uses a hand-rolled fake `state.StateStore` and `secret.SecretProvider` (matching this project's convention of `httptest.Server`/fake-in-package testing rather than a mocking library) so the retry/recording logic can be tested without real Docker:

```go
package deployment

import (
	"context"
	"errors"
	"os"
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
	stackName := "homestead-orch-test-" + t.Name()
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
	stackName := "homestead-orch-fail-test-" + t.Name()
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
```

Add `"os/exec"` to `orchestrator_test.go`'s import block (needed by `removeTestStack` above).

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/deployment/... -v -timeout 3m`
Expected: build FAILs (`Orchestrator`, `DeployStack` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/deployment/orchestrator.go`:

```go
package deployment

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// Orchestrator runs the retry-capable deployment sequence
// (technical-design.md Section 11.3, database steps 2a-2c omitted per
// this milestone's scope) for a single changed stack.
type Orchestrator struct {
	StateStore        state.StateStore
	SecretProvider    secret.SecretProvider
	MaxRetries        int
	RetryBaseInterval time.Duration
	HealthTimeout     time.Duration
}

// DeployStack runs the sequence for stackName. RecordDeployment is called
// once per name in changedServices (one row per service, technical-design
// Section 8.2's schema), before the first attempt. docker stack deploy is
// invoked once per attempt, covering every service in the compose file
// (Swarm has no per-service deploy primitive), but only changedServices
// are health-checked and get a final UpdateDeployment/UpdateServiceState.
// On failure, retries up to MaxRetries additional times with exponential
// backoff (RetryBaseInterval, 2x, 4x, ... before attempts 2, 3, 4, ...).
func (o *Orchestrator) DeployStack(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changedServices []string) error {
	deploymentIDs := make(map[string]string, len(changedServices))
	images := make(map[string]string, len(changedServices))
	for _, name := range changedServices {
		image, err := serviceImage(composePath, name)
		if err != nil {
			return fmt.Errorf("stack %s: %w", stackName, err)
		}
		images[name] = image

		id, err := o.StateStore.RecordDeployment(ctx, state.Deployment{
			StackName:    stackName,
			ServiceName:  name,
			ManifestHash: manifestHash,
			Image:        image,
			Status:       state.DeploymentStatusPending,
			StartedAt:    time.Now().UTC(),
		})
		if err != nil {
			return fmt.Errorf("stack %s: recording deployment for service %s: %w", stackName, name, err)
		}
		deploymentIDs[name] = id
	}

	var lastErr error
	attempt := 0
	for ; attempt <= o.MaxRetries; attempt++ {
		if attempt > 0 {
			wait := o.RetryBaseInterval * time.Duration(uint(1)<<(uint(attempt)-1))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		lastErr = o.attemptDeploy(ctx, stackName, composePath, services, changedServices, deploymentIDs)
		if lastErr == nil {
			completedAt := time.Now().UTC()
			for _, name := range changedServices {
				id := deploymentIDs[name]
				if err := o.StateStore.UpdateDeployment(ctx, id, state.DeploymentStatusSucceeded, &state.DeploymentOutcome{
					RetryCount:  attempt,
					CompletedAt: completedAt,
				}); err != nil {
					o.recordEvent(ctx, id, "update_deployment_failed", err.Error())
				}
				if err := o.StateStore.UpdateServiceState(ctx, state.ServiceState{
					StackName:      stackName,
					ServiceName:    name,
					CurrentImage:   images[name],
					Status:         state.ServiceStateStatusRunning,
					LastDeployedAt: &completedAt,
				}); err != nil {
					o.recordEvent(ctx, id, "update_service_state_failed", err.Error())
				}
				o.recordEvent(ctx, id, "deployment_succeeded", fmt.Sprintf("service %s deployed successfully after %d retr(y/ies)", name, attempt))
			}
			return nil
		}

		for _, name := range changedServices {
			o.recordEvent(ctx, deploymentIDs[name], "deployment_attempt_failed", fmt.Sprintf("attempt %d: %v", attempt+1, lastErr))
		}
	}

	completedAt := time.Now().UTC()
	for _, name := range changedServices {
		id := deploymentIDs[name]
		if err := o.StateStore.UpdateDeployment(ctx, id, state.DeploymentStatusFailed, &state.DeploymentOutcome{
			RetryCount:  o.MaxRetries,
			CompletedAt: completedAt,
			Error:       lastErr.Error(),
		}); err != nil {
			o.recordEvent(ctx, id, "update_deployment_failed", err.Error())
		}
	}
	return lastErr
}

// attemptDeploy runs one attempt of steps 3-5 of the deployment sequence:
// GetSecrets, StackDeploy, WaitForHealthy (limited to changedServices).
func (o *Orchestrator) attemptDeploy(ctx context.Context, stackName, composePath string, services map[string]manifest.Service, changedServices []string, deploymentIDs map[string]string) error {
	env := os.Environ()
	for name, svc := range services {
		if len(svc.Secrets) == 0 {
			continue
		}
		secrets, err := o.SecretProvider.GetSecrets(ctx, svc.SecretProject, svc.Secrets)
		if err != nil {
			return fmt.Errorf("service %s: fetching secrets: %w", name, err)
		}
		for k, v := range secrets {
			env = append(env, k+"="+v)
		}
	}

	for _, name := range changedServices {
		o.recordEvent(ctx, deploymentIDs[name], "secrets_fetched", "secrets resolved for deployment")
	}

	if err := StackDeploy(ctx, stackName, composePath, env); err != nil {
		return err
	}
	for _, name := range changedServices {
		o.recordEvent(ctx, deploymentIDs[name], "stack_deploy_invoked", "docker stack deploy invoked")
	}

	if err := WaitForHealthy(ctx, stackName, changedServices, o.HealthTimeout); err != nil {
		return err
	}
	return nil
}

// recordEvent records a pipeline event, logging (not failing the
// deployment) if the state store write itself fails, a missed
// pipeline_events row is not worth aborting an otherwise-successful
// deployment over.
func (o *Orchestrator) recordEvent(ctx context.Context, deploymentID, eventType, message string) {
	_ = o.StateStore.RecordEvent(ctx, deploymentID, state.PipelineEvent{
		EventType:  eventType,
		Message:    message,
		OccurredAt: time.Now().UTC(),
	})
}
```

Fix the test file's `removeTestStack` helper per the note in Step 1: replace the `execCommand` reference with `exec.Command`, and add `"os/exec"` to `orchestrator_test.go`'s imports.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/deployment/... -v -timeout 3m`
Expected: PASS for every test in the package.

- [ ] **Step 5: Commit**

```bash
git add internal/deployment/orchestrator.go internal/deployment/orchestrator_test.go
git commit -m "feat(deployment): add retry-capable deployment orchestrator"
```

---

### Task 5: Per-Stack Dispatch and Locking

**Files:**
- Create: `internal/agent/dispatch.go`
- Test: `internal/agent/dispatch_test.go`

**Interfaces:**
- Consumes: Task 4's `deployment.Orchestrator`, `.DeployStack`; Task 1's `deployment.StackSnapshot`, `deployment.DetectChanges`; `github.com/outoforbitdev/homestead/internal/manifest.Manifest`, `.Stack`.
- Produces (used by Task 6's `main.go` wiring):
  ```go
  package agent

  // Dispatcher tracks per-stack deployment locks and the last successfully
  // deployed snapshot of each stack, across polls.
  type Dispatcher struct {
      Orchestrator *deployment.Orchestrator
      RepoRoot     string

      locks     sync.Map // stack name -> *sync.Mutex
      snapshots map[string]deployment.StackSnapshot
      mu        sync.Mutex // guards snapshots
  }

  func NewDispatcher(o *deployment.Orchestrator, repoRoot string) *Dispatcher

  // DispatchChangedStacks diffs m against the dispatcher's current
  // snapshots and, for each changed stack not currently deploying, starts
  // a deployment goroutine (fire-and-forget, technical-design.md Section
  // 11.5's polling-loop concurrency model). If a stack's lock is already
  // held, its change is silently skipped this poll; the next poll's own
  // DetectChanges call will notice the same stack is still not at the
  // latest snapshot and try again once the lock is free.
  func (d *Dispatcher) DispatchChangedStacks(ctx context.Context, m *manifest.Manifest, manifestHash string)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/agent/dispatch_test.go`:

```go
package agent

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// noopStateStore satisfies state.StateStore, recording nothing, for tests
// that only care about dispatch/lock behavior, not state store content.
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

type noopSecretProvider struct{}

func (noopSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	return map[string]string{}, nil
}
func (noopSecretProvider) SetSecret(ctx context.Context, projectRef, key, value string) error {
	return nil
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

	var wg sync.WaitGroup
	wg.Add(2)
	deployFunc := func(ctx context.Context, manifestHash, stackName, composePath string, services map[string]manifest.Service, changed []string) error {
		wg.Done()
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
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("both stacks' deployFunc were not called within 5s, want both to run concurrently")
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
}
```

This brief's tests reference two small test-only additions you need to make alongside the production code: a `deployFunc` field on `Dispatcher` (the production `DispatchChangedStacks` calls `d.deployFunc` internally instead of calling `d.Orchestrator.DeployStack` directly, and `NewDispatcher` sets `deployFunc` to `o.DeployStack`, so tests can substitute a fake), a `NewDispatcherForTest(repoRoot string, deployFunc ...) *Dispatcher` test constructor in a `dispatch_test.go`-local helper (not exported, same package, so just a plain unexported function used only by tests, since Go test files in the same package can define helpers directly, this does not need to live in the production file), a synchronous `DispatchChangedStacksSync` variant for the snapshot-commit test (identical to `DispatchChangedStacks` but calls `deployFunc` inline rather than in a goroutine, so the test doesn't need to sleep/poll to observe the result), and a package-level `errAlwaysFail = errors.New("always fails")` in the test file.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/agent/... -v`
Expected: build FAILs (`Dispatcher`, `NewDispatcher`, `DispatchChangedStacks` etc. don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/agent/dispatch.go`:

```go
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
```

Add these test-only helpers directly to `internal/agent/dispatch_test.go` (same package, so no export needed):

```go
var errAlwaysFail = errors.New("always fails")

// NewDispatcherForTest builds a Dispatcher with a fake deployFunc,
// bypassing NewDispatcher's real Orchestrator wiring.
func NewDispatcherForTest(repoRoot string, fn deployFunc) *Dispatcher {
	return &Dispatcher{
		RepoRoot:   repoRoot,
		deployFunc: fn,
		snapshots:  make(map[string]deployment.StackSnapshot),
	}
}
```

Add `"errors"` to `dispatch_test.go`'s imports.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/agent/... -v -race`
Expected: PASS for every test in the package.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/dispatch.go internal/agent/dispatch_test.go
git commit -m "feat(agent): add per-stack deployment dispatch and locking"
```

---

### Task 6: Wire `cmd/agent/main.go`

**Files:**
- Modify: `cmd/agent/main.go` (currently 274 lines)

**Interfaces:**
- Consumes: Task 4's `deployment.Orchestrator`; Task 5's `agent.NewDispatcher`, `.DispatchChangedStacks`.
- Produces: no new exported interface, this task wires existing pieces together and deletes the Milestone 5 debug hook.

- [ ] **Step 1: No new automated test for this task**

Matches every prior milestone's `main.go` pattern in this project, wiring is exercised end-to-end by the e2e suite (Task 7).

- [ ] **Step 2: Add the import and construct the Orchestrator + Dispatcher**

In `cmd/agent/main.go`, add to the import block:

```go
	"github.com/outoforbitdev/homestead/internal/deployment"
```

After the existing `secretProviderChecker, ok := secretProvider.(health.SecretProviderChecker)` block and its error check, and before the existing `networkCtx, networkCancel := ...` block, add:

```go
	orchestrator := &deployment.Orchestrator{
		StateStore:        stateStore,
		SecretProvider:    secretProvider,
		MaxRetries:        cfg.Deployment.MaxRetries,
		RetryBaseInterval: time.Duration(cfg.Deployment.RetryBaseInterval),
		HealthTimeout:     2 * time.Minute,
	}
	dispatcher := agent.NewDispatcher(orchestrator, cfg.ConfigProvider.Git.LocalPath)
```

- [ ] **Step 3: Delete the Milestone 5 debug hook**

Remove the entire `debugFetchSecretsIfConfigured` function (its doc comment and body) from `cmd/agent/main.go`, it's superseded by real `GetSecrets` usage in `deployment.Orchestrator.attemptDeploy` (Task 4), exactly matching its own doc comment's stated deletion trigger: "Delete this function and its call sites once Milestone 7's deployment pipeline calls GetSecrets for real."

Remove its two call sites:
```go
	debugFetchSecretsIfConfigured(ctx, secretProvider)
```
(one appears right after the initial `pollManifest` call, one inside the `case <-ticker.C:` branch).

If `"strings"` becomes unused in `main.go` after this deletion (it was only used by `debugFetchSecretsIfConfigured`'s `strings.Split`/`strings.TrimSpace` calls, check the rest of the file for any other use before removing the import), remove it from the import block too.

- [ ] **Step 4: Call the dispatcher from `pollManifest`'s success path**

Change `pollManifest`'s signature and the two success-path branches to accept and use the dispatcher. Current:

```go
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, stateStore state.StateStore, status *health.Status, lastHash, lastValidationFailure string) (string, string) {
	m, hash, err := configProvider.Fetch(ctx, lastHash)
	if err != nil {
		...
	}
	if m == nil {
		status.RecordConfigProviderPoll(true, lastHash)
		log.Println("homestead: manifest unchanged")
		return lastHash, ""
	}
	status.RecordConfigProviderPoll(true, hash)
	log.Printf("homestead: manifest changed: %s, %d stacks, %d clusters", hash, len(m.Stacks), len(m.DatabaseClusters))
	return hash, ""
}
```

Change to:

```go
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, stateStore state.StateStore, status *health.Status, dispatcher *agent.Dispatcher, lastHash, lastValidationFailure string) (string, string) {
	m, hash, err := configProvider.Fetch(ctx, lastHash)
	if err != nil {
		...
	}
	if m == nil {
		status.RecordConfigProviderPoll(true, lastHash)
		log.Println("homestead: manifest unchanged")
		return lastHash, ""
	}
	status.RecordConfigProviderPoll(true, hash)
	log.Printf("homestead: manifest changed: %s, %d stacks, %d clusters", hash, len(m.Stacks), len(m.DatabaseClusters))
	dispatcher.DispatchChangedStacks(ctx, m, hash)
	return hash, ""
}
```

(the `...` above marks the existing error-handling branches, unchanged, only the signature and the `m != nil` success path change.)

Update both call sites in `main()`:

```go
	lastHash, lastValidationFailure := pollManifest(ctx, configProvider, stateStore, status, "", "")
```
becomes:
```go
	lastHash, lastValidationFailure := pollManifest(ctx, configProvider, stateStore, status, dispatcher, "", "")
```

and:
```go
			lastHash, lastValidationFailure = pollManifest(ctx, configProvider, stateStore, status, lastHash, lastValidationFailure)
```
becomes:
```go
			lastHash, lastValidationFailure = pollManifest(ctx, configProvider, stateStore, status, dispatcher, lastHash, lastValidationFailure)
```

- [ ] **Step 5: Build and run the full non-e2e suite**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./... -race`
Expected: builds cleanly, `gofmt -l .` prints nothing, all tests PASS.

- [ ] **Step 6: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat(agent): wire deployment dispatch into the poll loop, remove Milestone 5 debug hook"
```

---

### Task 7: E2E Coverage

**Files:**
- Create: `test/e2e/deployment_test.go`

**Interfaces:**
- Consumes: nothing from other Go packages, drives the real built `homestead-agent` binary as a subprocess against a real Docker Swarm daemon, using the existing `startAgent`, `writeAgentConfig`, `agentConfigOptions`, `bootstrapEnv`, `buildEnv`, `freePort`, `newSSHKey`, `newGitFixture`, `pushGitUpdate`, `sharedPostgresDSN` helpers already defined in `test/e2e/fixtures_test.go`/`test/e2e/main_test.go`.

- [ ] **Step 1: Write the tests**

Create `test/e2e/deployment_test.go`:

```go
//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// skipUnlessSwarmActive skips t if this environment can't run a real
// Docker Swarm stack deploy, mirroring the same-named helper already used
// by internal/network and internal/deployment's own tests.
func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

// deploymentManifestYAML returns a manifest.yml declaring one application
// stack with a single service, no database dependency, matching
// technical-design.md Section 9.3's example shape.
func deploymentManifestYAML(stackName string) string {
	return fmt.Sprintf(`version: "1"
stacks:
  - name: %s
    compose: stacks/%s.yml
    services:
      web:
        type: application
        secret_project: e2e
        secrets: []
`, stackName, stackName)
}

func nginxComposeYAML(tag string) string {
	return fmt.Sprintf(`services:
  web:
    image: nginx:%s
    deploy:
      replicas: 1
      update_config:
        order: start-first
        failure_action: rollback
`, tag)
}

func TestE2E_DeploysARealStackAndItBecomesHealthy(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-e2e-deploy-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":                     deploymentManifestYAML(stackName),
		"stacks/" + stackName + ".yml":     nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)

	if err := exec.Command("docker", "service", "ls", "--filter", "name="+stackName+"_web").Run(); err != nil {
		t.Errorf("docker service ls failed for %s_web, want the service to exist: %v", stackName, err)
	}
}

func TestE2E_ImageTagChangeTriggersRollingUpdate(t *testing.T) {
	skipUnlessSwarmActive(t)

	stackName := fmt.Sprintf("homestead-e2e-rolling-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":                 deploymentManifestYAML(stackName),
		"stacks/" + stackName + ".yml": nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)

	pushGitUpdate(t, remoteDir, map[string]string{
		"stacks/" + stackName + ".yml": nginxComposeYAML("1.27"),
	}, "bump nginx image tag")

	agent.waitForNewLine(t, fmt.Sprintf("deployment succeeded for stack %s", stackName), 60*time.Second)

	out, err := exec.Command("docker", "service", "inspect", stackName+"_web", "--format", "{{.Spec.TaskTemplate.ContainerSpec.Image}}").Output()
	if err != nil {
		t.Fatalf("docker service inspect %s_web: %v", stackName, err)
	}
	if !contains(string(out), "1.27") {
		t.Errorf("service image = %q, want it to reference the updated tag 1.27", out)
	}
}

func TestE2E_BadImageTagRetriesThenMarksFailedWithoutBlockingOtherStacks(t *testing.T) {
	skipUnlessSwarmActive(t)

	badStack := fmt.Sprintf("homestead-e2e-badtag-%d", time.Now().UnixNano())
	goodStack := fmt.Sprintf("homestead-e2e-goodtag-%d", time.Now().UnixNano())
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":                    deploymentManifestYAML(badStack) + stacksYAMLSuffix(goodStack),
		"stacks/" + badStack + ".yml":     nginxComposeYAML("this-tag-does-not-exist-xyz123"),
		"stacks/" + goodStack + ".yml":    nginxComposeYAML("1.25"),
	})
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", badStack).Run()
		exec.Command("docker", "stack", "rm", goodStack).Run()
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	// Short retry settings so the failing stack's 4-attempt backoff
	// (base, 2x, 4x wait) completes in seconds rather than minutes.
	overrides := bootstrapEnv(sharedPostgresDSN)
	agent := startAgent(t, writeAgentConfigWithRetrySettings(t, configPath), buildEnv(overrides))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("deployment succeeded for stack %s", goodStack), 30*time.Second)
	agent.waitForLine(t, fmt.Sprintf("deployment failed for stack %s", badStack), 30*time.Second)

	if !agent.isAlive(t) {
		t.Fatal("agent process died after a stack's deployment exhausted retries, want it to keep running")
	}
	if err := exec.Command("docker", "service", "ls", "--filter", "name="+goodStack+"_web").Run(); err != nil {
		t.Errorf("docker service ls failed for %s_web, want the unrelated stack's service to exist despite the other stack's failure: %v", goodStack, err)
	}
}

// stacksYAMLSuffix appends a second stack entry to a manifest.yml already
// produced by deploymentManifestYAML, since that helper only emits one
// stacks: entry and manifest.yml only allows one top-level stacks: list.
func stacksYAMLSuffix(stackName string) string {
	return fmt.Sprintf(`  - name: %s
    compose: stacks/%s.yml
    services:
      web:
        type: application
        secret_project: e2e
        secrets: []
`, stackName, stackName)
}

// writeAgentConfigWithRetrySettings rewrites configPath's file, appending
// a deployment: block with a short retry_base_interval so this test's
// failing-stack retry sequence (4 total attempts) finishes in seconds.
// agent.yml's Duration fields parse via time.ParseDuration-style strings
// (internal/config.Duration), so "1s" is valid.
func writeAgentConfigWithRetrySettings(t *testing.T, configPath string) string {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("reading agent config: %v", err)
	}
	data = append(data, []byte("\ndeployment:\n  max_retries: 1\n  retry_base_interval: 1s\n")...)
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
		t.Fatalf("rewriting agent config: %v", err)
	}
	return configPath
}
```

This file's import block should read:

```go
import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)
```

- [ ] **Step 2: Run the full e2e suite**

Run: `just test-e2e` (or `go test -tags=e2e ./test/e2e/... -v -timeout 10m -count=1`), budget extra time in this run for the three real Swarm stack deploys plus one retry-backoff sequence.
Expected: all tests PASS, including every pre-existing test and the three new ones. Confirm no leftover Docker containers/stacks afterward: `docker stack ls` should show none of the `homestead-e2e-*` test stacks, and `docker ps -a --filter "name=homestead-e2e"` should be empty.

- [ ] **Step 3: Commit**

```bash
git add test/e2e/deployment_test.go
git commit -m "test(e2e): cover real stack deploy, rolling update, and retry/failure isolation"
```

---

### Task 8: Full-Suite Verification

**Files:** none created or modified, verification only, matching Milestones 5/6's final task pattern.

**Interfaces:** none.

- [ ] **Step 1: Run the full local check suite**

Run: `just check`
Expected: `gofmt -l .` prints nothing, `go vet ./...` is clean, `go test ./... -race` passes, and the e2e suite passes with no leftover containers/stacks.

- [ ] **Step 2: Sweep for stray placeholders or em dashes in new code**

Run: `grep -rn "TODO\|FIXME\|," internal/deployment/ internal/agent/dispatch.go internal/agent/dispatch_test.go cmd/agent/main.go test/e2e/deployment_test.go`
Expected: no matches.

- [ ] **Step 3: Confirm `go.mod`'s floor is unaffected**

Run: `git diff <milestone-7-first-commit>~1 -- go.mod`
Expected: no diff in `go.mod`'s `require` block; `go` directive unchanged at `1.24.0` (this milestone adds zero new dependencies).

- [ ] **Step 4: No commit for this task**

Verification only. If your human partner asks afterward to update the installation guide with a Milestone 7 section, do that as a separate, explicitly requested step, matching every prior milestone's pattern in this project.
