# Milestone 6: Docker Swarm Foundations Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The agent can talk to the Docker daemon, verifies it is running as an active Swarm manager (a manual prerequisite, not something the agent initializes itself), and creates the `homestead_backup` Docker network on startup if it doesn't already exist.

**Architecture:** Two small, focused, non-provider packages (this is infrastructure wiring, not a pluggable provider, so neither goes through `internal/providers`'s `Registry`): `internal/docker` verifies Swarm mode via `docker info`, and `internal/network` ensures a named overlay network exists via `docker network inspect`/`docker network create`. Both shell out to the real `docker` CLI via `os/exec`, matching this project's established pattern (git config provider, `docker stack deploy` design in Section 10.2) of avoiding heavyweight SDKs in favor of the same CLI an operator would use by hand. `cmd/agent/main.go` calls both, fatally, early in startup.

**Tech Stack:** Go stdlib only (`os/exec`, `context`, `strings`, `fmt`). No new third-party dependencies.

## Global Constraints

- No new third-party dependencies, shell out to the real `docker` CLI via `os/exec`, matching the git provider's and the (design-only, not yet implemented) `docker stack deploy` pattern, not the Docker Engine SDK.
- `internal/docker` and `internal/network` are plain packages, not `SecretProvider`/`ConfigProvider`/`StateStore`-style pluggable providers, do not add them to `internal/providers`'s `Registry`.
- The agent verifies Swarm mode is active; it does **not** run `docker swarm init` itself (technical-design.md Section 10.1, single-node Swarm manager is a manual prerequisite).
- The agent creates `homestead_backup` on startup if absent and does **not** delete it on shutdown (technical-design.md Section 13.4).
- Per the confirmed decision for this milestone: automated tests must never mutate the host's real Swarm state (no `docker swarm init`/`leave` inside any automated test). The "Swarm not initialized causes a fatal startup error" acceptance criterion is verified via a pure unit test of the error-decision logic, not by toggling the real daemon's Swarm state; the true end-to-end "before/after `docker swarm init`" acceptance test is manual, documented for a human to run on a disposable/scratch host, mirroring Milestone 5's real-Infisical manual acceptance test precedent.
- Go module floor stays at `1.24.0`.

---

## File Structure

- `internal/docker/swarm.go`, create: `VerifySwarmActive`, plus the pure `swarmStateReport` decision function.
- `internal/docker/swarm_test.go`, create: unit tests for `swarmStateReport`, plus one non-asserting smoke test against the real host daemon.
- `internal/network/network.go`, create: `EnsureNetwork`.
- `internal/network/network_test.go`, create: real-daemon integration tests (create, idempotent re-create, cleanup).
- `cmd/agent/main.go`, modify: call `docker.VerifySwarmActive` (fatal) and `network.EnsureNetwork` (fatal) during startup, in Startup-Sequence order.
- `test/e2e/swarm_test.go`, create: one e2e test confirming the real agent binary creates `homestead_backup` on a real Docker daemon, skipping gracefully if Swarm isn't active in the environment running the suite.

---

### Task 1: `internal/docker`, Swarm Verification

**Files:**
- Create: `internal/docker/swarm.go`
- Test: `internal/docker/swarm_test.go`

**Interfaces:**
- Produces (used by Task 3's wiring):
  ```go
  package docker

  // VerifySwarmActive confirms the local Docker daemon is the active
  // participant of an initialized Swarm, returning a descriptive error
  // naming the required remediation ("docker swarm init") if not.
  func VerifySwarmActive(ctx context.Context) error
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/docker/swarm_test.go`:

```go
package docker

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestSwarmStateReport_Active(t *testing.T) {
	if err := swarmStateReport("active"); err != nil {
		t.Errorf("swarmStateReport(\"active\") returned unexpected error: %v", err)
	}
}

func TestSwarmStateReport_Inactive(t *testing.T) {
	err := swarmStateReport("inactive")
	if err == nil {
		t.Fatal("swarmStateReport(\"inactive\") returned nil error, want an error naming the remediation")
	}
	if !strings.Contains(err.Error(), "docker swarm init") {
		t.Errorf("swarmStateReport(\"inactive\") error = %q, want it to mention %q", err.Error(), "docker swarm init")
	}
}

func TestSwarmStateReport_Pending(t *testing.T) {
	// "pending" is a real Docker-reported transitional state (e.g. mid-join
	// on a multi-node cluster); it is not "active" and must still be
	// treated as not-ready.
	if err := swarmStateReport("pending"); err == nil {
		t.Fatal("swarmStateReport(\"pending\") returned nil error, want an error")
	}
}

func TestSwarmStateReport_Locked(t *testing.T) {
	// "locked" is a real Docker-reported state for an autolock-enabled
	// manager that hasn't been unlocked yet after a restart.
	if err := swarmStateReport("locked"); err == nil {
		t.Fatal("swarmStateReport(\"locked\") returned nil error, want an error")
	}
}

// TestVerifySwarmActive_RealDockerDaemon exercises VerifySwarmActive
// against whatever real Docker daemon is available in this environment,
// without asserting a specific outcome: the host's actual Swarm state is
// unknown and must not be mutated by any automated test (see this
// project's Milestone 6 plan's Global Constraints). This is a smoke test
// confirming the command actually runs and its output parses without a
// Go-level error, not an assertion that Swarm is (or isn't) active.
func TestVerifySwarmActive_RealDockerDaemon(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH, skipping real-daemon smoke test")
	}
	err := VerifySwarmActive(context.Background())
	t.Logf("VerifySwarmActive() against the real host daemon returned: %v", err)
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/docker/... -v`
Expected: build FAILs (`swarmStateReport`, `VerifySwarmActive` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/docker/swarm.go`:

```go
// Package docker wraps the subset of the "docker" CLI the agent needs at
// startup: confirming Swarm mode is active. This shells out to the real
// docker binary via os/exec rather than the Docker Engine SDK, matching
// this project's established pattern (the git config provider, and the
// design's "docker stack deploy" approach in technical-design.md Section
// 10.2) of avoiding heavyweight client libraries in favor of the same CLI
// an operator would use by hand.
package docker

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// VerifySwarmActive confirms the local Docker daemon is the active
// participant of an initialized Swarm (technical-design.md Section 10.1).
// A single-node Swarm manager is a manual operator prerequisite; the agent
// verifies this but never runs "docker swarm init" itself.
func VerifySwarmActive(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "docker", "info", "--format", "{{.Swarm.LocalNodeState}}")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("checking docker swarm state: %w: %s", err, output)
	}
	return swarmStateReport(strings.TrimSpace(string(output)))
}

// swarmStateReport interprets a docker daemon's reported
// Swarm.LocalNodeState value (one of "inactive", "pending", "active",
// "locked", "error" per Docker's own documented states) and returns a
// descriptive error naming the required remediation if the daemon is not
// the active participant of an initialized Swarm.
func swarmStateReport(state string) error {
	if state != "active" {
		return fmt.Errorf("docker swarm is not initialized on this host (state: %q); run 'docker swarm init' before starting the agent", state)
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/docker/... -v`
Expected: PASS for all tests. The real-daemon smoke test logs its result (visible with `-v`) but does not fail regardless of the host's actual Swarm state.

- [ ] **Step 5: Commit**

```bash
git add internal/docker/swarm.go internal/docker/swarm_test.go
git commit -m "feat(docker): add Swarm mode verification"
```

---

### Task 2: `internal/network`, Network Ensure

**Files:**
- Create: `internal/network/network.go`
- Test: `internal/network/network_test.go`

**Interfaces:**
- Consumes: Task 1's `docker.VerifySwarmActive` (used only inside this task's own tests, to skip gracefully if the test environment's Swarm isn't active, creating an overlay network requires an active Swarm manager, so this task's tests need the same environment precondition Task 1's tests do).
- Produces (used by Task 3's wiring and Task 4's e2e test):
  ```go
  package network

  // EnsureNetwork confirms a Docker network named name exists, creating it
  // as an attachable overlay network if absent.
  func EnsureNetwork(ctx context.Context, name string) error
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/network/network_test.go`:

```go
package network

import (
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// skipUnlessSwarmActive skips t with a clear message if this environment's
// Docker daemon isn't an active Swarm manager: creating an overlay network
// requires it, and per this project's Milestone 6 plan, automated tests
// must never mutate the host's real Swarm state (no docker swarm init/leave
// here) to make it active themselves.
func skipUnlessSwarmActive(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping overlay network test: %v", err)
	}
}

func TestEnsureNetwork_CreatesWhenAbsent(t *testing.T) {
	skipUnlessSwarmActive(t)

	name := fmt.Sprintf("homestead-network-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })

	if err := EnsureNetwork(context.Background(), name); err != nil {
		t.Fatalf("EnsureNetwork() returned unexpected error: %v", err)
	}

	if err := exec.Command("docker", "network", "inspect", name).Run(); err != nil {
		t.Errorf("docker network inspect %s failed after EnsureNetwork(), want the network to exist: %v", name, err)
	}
}

func TestEnsureNetwork_IdempotentWhenAlreadyExists(t *testing.T) {
	skipUnlessSwarmActive(t)

	name := fmt.Sprintf("homestead-network-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { exec.Command("docker", "network", "rm", name).Run() })

	if err := EnsureNetwork(context.Background(), name); err != nil {
		t.Fatalf("first EnsureNetwork() call returned unexpected error: %v", err)
	}
	if err := EnsureNetwork(context.Background(), name); err != nil {
		t.Fatalf("second EnsureNetwork() call (network already exists) returned unexpected error: %v", err)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/network/... -v`
Expected: build FAILs (`EnsureNetwork` doesn't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/network/network.go`:

```go
// Package network manages the lifecycle of the Docker networks the agent
// depends on directly (currently just homestead_backup; per-cluster
// networks are added in Milestone 8). Like internal/docker, this shells
// out to the real docker CLI rather than the Docker Engine SDK.
package network

import (
	"context"
	"fmt"
	"os/exec"
)

// EnsureNetwork confirms a Docker network named name exists, creating it
// as an attachable overlay network if absent (technical-design.md Section
// 13.3/13.4). Overlay is required for Docker Swarm stack services to
// attach to it; attachable additionally allows a plain, non-service
// container (such as the dedicated backup container, Section 12.7, not
// yet implemented) to join it directly via "docker network connect" or
// "docker run --network". Creating this network requires the local Docker
// daemon to already be an active Swarm manager; callers are expected to
// have already confirmed that (see docker.VerifySwarmActive), so this
// function does not check it itself.
func EnsureNetwork(ctx context.Context, name string) error {
	inspectCmd := exec.CommandContext(ctx, "docker", "network", "inspect", name)
	if err := inspectCmd.Run(); err == nil {
		return nil
	}

	createCmd := exec.CommandContext(ctx, "docker", "network", "create", "--driver", "overlay", "--attachable", name)
	if output, err := createCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("creating docker network %s: %w: %s", name, err, output)
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/network/... -v`
Expected: PASS for both tests (or both skip with a clear message, if this environment's Swarm isn't active, should not skip in this session's sandbox, since Swarm was initialized here for exactly this purpose).

- [ ] **Step 5: Commit**

```bash
git add internal/network/network.go internal/network/network_test.go
git commit -m "feat(network): add homestead_backup network ensure-exists logic"
```

---

### Task 3: Wire `cmd/agent/main.go`

**Files:**
- Modify: `cmd/agent/main.go` (currently 253 lines)

**Interfaces:**
- Consumes: Task 1's `docker.VerifySwarmActive(ctx) error`; Task 2's `network.EnsureNetwork(ctx, name string) error`.
- Produces: no new exported interface, this task only wires the two new packages into `main()`, matching technical-design.md Section 4.4's Startup Sequence ordering (step 3 tool check already exists; this task adds the Swarm check right after it, and the network ensure-exists call between the existing state-store setup and the existing health-server startup, matching steps 5-6-7).

- [ ] **Step 1: No new automated test for this task**

Like Milestone 5's Task 5, `main.go`'s wiring has never had its own `main_test.go` in this project; it's exercised end-to-end by the e2e suite (Task 4). Proceed directly to implementation.

- [ ] **Step 2: Add the imports**

In `cmd/agent/main.go`, add to the import block (alphabetically among the existing `github.com/outoforbitdev/homestead/internal/...` imports):

```go
	"github.com/outoforbitdev/homestead/internal/docker"
	"github.com/outoforbitdev/homestead/internal/health"
	"github.com/outoforbitdev/homestead/internal/network"
```

(`internal/health` is already imported; only `internal/docker` and `internal/network` are new, insert them in their correct alphabetical positions relative to the existing import list.)

- [ ] **Step 3: Verify Swarm mode right after the existing tool-presence check**

Change:

```go
	if err := agent.CheckToolsPresent(exec.LookPath); err != nil {
		log.Fatalf("homestead: %v", err)
	}
```

to:

```go
	if err := agent.CheckToolsPresent(exec.LookPath); err != nil {
		log.Fatalf("homestead: %v", err)
	}

	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		log.Fatalf("homestead: %v", err)
	}
```

This runs Swarm verification immediately after confirming the `docker` binary is even present on `PATH`, and before any provider or network setup, since nothing downstream can succeed if Swarm isn't active.

- [ ] **Step 4: Ensure the `homestead_backup` network exists, between state-store setup and health-server startup**

`homestead_backup` is a fixed name, not something operators configure per technical-design.md Section 13.3 (it's a single network for the whole agent, unlike per-cluster networks added in Milestone 8), so define it as an unexported constant at the top of `main.go`, just below the import block:

```go
// homestead_backup is the fixed name of the network the agent ensures
// exists on every startup (technical-design.md Section 13.3). It is not
// configurable via agent.yml.
const homesteadBackupNetwork = "homestead_backup"
```

Then, right after the existing `configProvider, err := registry.NewConfigProvider(...)` block and its error check, and before the existing `registry.RegisterSecretProvider(...)` block, add:

```go
	if err := network.EnsureNetwork(context.Background(), homesteadBackupNetwork); err != nil {
		log.Fatalf("homestead: %v", err)
	}
```

(Placement note: the exact line-for-line position relative to the secret-provider/health-server blocks doesn't affect correctness, since network creation has no dependency on providers, this placement keeps it close to the other early-startup infrastructure checks and matches technical-design.md Section 4.4's step ordering of "verify state store" (already done above this point) before "ensure homestead_backup network" (this step) before "start health server" (a few lines further down, unchanged).)

- [ ] **Step 5: Build and run the full non-e2e suite**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./... -race`
Expected: builds cleanly, `gofmt -l .` prints nothing, all tests PASS.

- [ ] **Step 6: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat(agent): verify Docker Swarm mode and ensure homestead_backup network at startup"
```

---

### Task 4: E2E Coverage

**Files:**
- Create: `test/e2e/swarm_test.go`

**Interfaces:**
- Consumes: nothing from other Go packages, like every other e2e test in this package, this drives the real built `homestead-agent` binary as a subprocess and inspects real Docker state, using the existing `startAgent`, `writeAgentConfig`, `agentConfigOptions`, `bootstrapEnv`, `buildEnv`, `freePort`, `newSSHKey`, `newGitFixture`, `validManifestYAML`, `validComposeYAML`, `sharedPostgresDSN` helpers already defined in this package (`test/e2e/fixtures_test.go`, `test/e2e/main_test.go`).

- [ ] **Step 1: Write the test**

Create `test/e2e/swarm_test.go`:

```go
//go:build e2e

package e2e

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// TestE2E_AgentCreatesHomesteadBackupNetworkOnStartup exercises Milestone
// 6's acceptance criteria for the success path: with Docker Swarm already
// active, the agent starts successfully and "docker network ls" shows
// homestead_backup present afterward. The complementary failure path (a
// host WITHOUT Swarm active fails to start with a message pointing at
// "docker swarm init") is deliberately not automated here: it would
// require this test to run "docker swarm leave"/"docker swarm init"
// against the real host's Docker daemon, mutating global state that could
// affect anything else on that host relying on Swarm mode. That path has
// a documented manual test procedure instead (see the installation guide).
func TestE2E_AgentCreatesHomesteadBackupNetworkOnStartup(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}

	networkName := "homestead_backup"
	// Clean up any network a previous run in this environment left behind
	// (the agent itself never deletes it, per technical-design.md Section
	// 13.4, so a prior run's leftover would otherwise make this test pass
	// even if EnsureNetwork were broken).
	exec.Command("docker", "network", "rm", networkName).Run()
	t.Cleanup(func() { exec.Command("docker", "network", "rm", networkName).Run() })

	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:      remoteDir,
		localPath:    t.TempDir(),
		sshKeyPath:   newSSHKey(t),
		pollInterval: "1s",
		healthPort:   freePort(t),
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, "agent running", 10*time.Second)

	if err := exec.Command("docker", "network", "inspect", networkName).Run(); err != nil {
		t.Errorf("docker network inspect %s failed after agent startup, want the network to exist: %v", networkName, err)
	}
}
```

- [ ] **Step 2: Run the full e2e suite**

Run: `just test-e2e` (or `go test -tags=e2e ./test/e2e/... -v -timeout 5m -count=1`)
Expected: all tests PASS, including every pre-existing test (unaffected by this change) and the new one, which should actually run (not skip) in this session's sandbox, since Swarm was initialized here for exactly this purpose. Confirm no leftover Docker containers afterward: `docker ps -a --filter "name=homestead-e2e"` should be empty. The `homestead_backup` network itself is expected to exist after this test run (the test's own cleanup removes it, so a subsequent run starts clean).

- [ ] **Step 3: Commit**

```bash
git add test/e2e/swarm_test.go
git commit -m "test(e2e): cover homestead_backup network creation on startup"
```

---

### Task 5: Full-Suite Verification and Manual Acceptance Test Instructions

**Files:** none created or modified, verification and a documentation note only (no code changes), matching Milestone 5's Task 7 pattern.

**Interfaces:** none.

- [ ] **Step 1: Run the full local check suite**

Run: `just check`
Expected: `gofmt -l .` prints nothing, `go vet ./...` is clean, `go test ./... -race` passes, and the e2e suite passes with no leftover containers.

- [ ] **Step 2: Sweep for stray placeholders or em dashes in new code**

Run: `grep -rn "TODO\|FIXME\|," internal/docker/ internal/network/ cmd/agent/main.go test/e2e/swarm_test.go`
Expected: no matches.

- [ ] **Step 3: Confirm `go.mod`'s floor is unaffected**

Run: `git diff <milestone-6-first-commit>~1 -- go.mod`
Expected: no diff in `go.mod`'s `require` block; `go` directive unchanged at `1.24.0` (this milestone adds zero new dependencies).

- [ ] **Step 4: Document the manual "Swarm not initialized" acceptance test**

This is the one acceptance criterion this milestone deliberately does not automate (per this plan's Global Constraints), since verifying it for real means toggling the real host's Swarm state, which is not safe to do inside an automated test suite. Perform this manually once, on a disposable/scratch host or VM (not a shared machine, since `docker swarm leave --force` affects any other Swarm workloads on that host), and report the outcome to your human partner:

1. On a host with Docker installed but Swarm mode inactive (a fresh install, or run `docker swarm leave --force` on a scratch host you don't mind disrupting), start the agent (`./bin/homestead-agent -config agent.yml`, with `POSTGRES_DSN`/`INFISICAL_CLIENT_ID`/`INFISICAL_CLIENT_SECRET` set as usual).
2. Confirm it fails to start with a message containing `docker swarm is not initialized` and `docker swarm init`, not a stack trace.
3. Run `docker swarm init` on that host.
4. Restart the agent and confirm it now starts successfully, logs proceeding past the Swarm check, and `docker network ls` shows `homestead_backup` present.

- [ ] **Step 5: No commit for this task**

This task produces no file changes (Steps 1-3 are verification; Step 4 is manual, human-performed testing). If your human partner asks afterward to update the installation guide with a Milestone 6 section, do that as a separate, explicitly requested step, matching every prior milestone's pattern in this project.
