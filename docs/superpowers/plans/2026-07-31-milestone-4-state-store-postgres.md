# Milestone 4: State Store (PostgreSQL, Manually Provisioned) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Durable state persistence against a manually-started PostgreSQL container: schema migrations applied automatically on startup, a `state.StateStore` implementation backed by `pgx/v5/pgxpool`, a fatal startup check if PostgreSQL is unreachable, Milestone 2's stand-in `manifest_validation_failed` logging rewired to `StateStore.RecordEvent`, and `state_store` reachability added to `/status`.

**Architecture:** A new `internal/providers/state/postgres` package holds the schema (as embedded SQL migration files applied via `golang-migrate`) and a `Store` type implementing Milestone 1's `state.StateStore` interface over a `pgxpool.Pool`. `internal/health` gets a small, deliberate refactor: `ConfigProviderStatus` and the new `StateStoreStatus` both embed a shared `DependencyStatus{Reachable, LastPollAt}`, and `/status`'s aggregate `status` field becomes an AND across every dependency, not a single `if`. State store reachability is checked *live* on every `/status` request (a `pgxpool.Pool.Ping` call is cheap and gives the freshest answer), unlike the config provider, whose reachability is inherently tied to the last periodic poll.

**Tech Stack:** Go 1.23, `github.com/jackc/pgx/v5` (`pgxpool`, already implied by the project's tech stack), `github.com/golang-migrate/migrate/v4` (new) with its `database/pgx/v5` driver and `source/iofs` source, Docker (for real `postgres:16` integration tests, already required by this project).

## Global Constraints

- `pipeline_events.deployment_id` is **nullable**, a deliberate deviation from the literal `NOT NULL` shown in technical-design.md Section 8.2's example SQL, confirmed as a decision for this milestone: manifest-level validation failures (Section 9.4) are not scoped to any single deployment, so `RecordEvent`'s `deploymentID` parameter being an empty string `""` means "no associated deployment" and is stored as SQL `NULL`. Every other column matches Section 8.2 exactly.
- The `homestead_portal` role (Section 8.3) is created with `LOGIN` and no password set in the migration (no secret value is ever written to disk, including in version-controlled SQL). An operator must run `ALTER ROLE homestead_portal PASSWORD '...'` before Phase 2 can actually use it; nothing in Phase 1 depends on that having happened yet.
- Every subprocess invocation uses `exec.CommandContext` with explicit argument slices, never a shell-interpolated command string (this milestone's only subprocess use is in tests, starting a real `postgres:16` Docker container for integration testing).
- No secret value (including `POSTGRES_DSN`) is ever written to disk, the state store, or a log line.
- Provider interfaces are never modified to leak implementation details. `postgres.Store` implements `state.StateStore` (`internal/providers/state`) exactly as Milestone 1 defined it; only a doc comment on `RecordEvent` is updated to state the nullable-deployment-ID semantics, the method signature itself does not change.
- Well-documented, well-modularized code; conventional commit messages; a test for every new behavior; `gofmt -l .`, `go vet ./...`, and `go test ./...` all clean after every task.
- No `// path/to/file.go` comment immediately preceding any `package` declaration. No em-dashes anywhere in code comments, per this project's writing style (AGENTS.md). Every exported identifier gets a doc comment starting with its own name.
- Tests that need a real PostgreSQL instance start and tear down a real `postgres:16` Docker container themselves (via `TestMain`), consistent with this project's established preference for real integration tests over mocks (Milestone 2's local-git-repo fixtures, Milestone 3's real-socket HTTP tests). Docker is a required dependency of the host running these tests, same as it already is for the agent itself.

---

## File Structure

```
homestead/
├── internal/
│   ├── providers/
│   │   └── state/
│   │       ├── store.go                          # modified: RecordEvent doc comment only
│   │       └── postgres/
│   │           ├── migrations/
│   │           │   ├── 000001_initial_schema.up.sql
│   │           │   └── 000001_initial_schema.down.sql
│   │           ├── migrate.go                     # RunMigrations
│   │           ├── main_test.go                   # TestMain: real postgres:16 container lifecycle
│   │           ├── migrate_test.go
│   │           ├── store.go                       # Store implementing state.StateStore
│   │           └── store_test.go
│   └── health/
│       ├── status.go        # modified: DependencyStatus, ConfigProviderStatus embeds it
│       ├── handler.go        # modified: StateStoreChecker, StateStoreStatus, aggregation
│       ├── handler_test.go   # modified
│       ├── server.go         # modified: NewServer gains a StateStoreChecker parameter
│       └── server_test.go    # modified
└── cmd/
    └── agent/
        └── main.go            # modified: postgres wiring, manifest_validation_failed rewire
```

---

### Task 1: Schema Migrations and RunMigrations

**Files:**
- Create: `internal/providers/state/postgres/migrations/000001_initial_schema.up.sql`
- Create: `internal/providers/state/postgres/migrations/000001_initial_schema.down.sql`
- Create: `internal/providers/state/postgres/migrate.go`
- Create: `internal/providers/state/postgres/main_test.go`
- Test: `internal/providers/state/postgres/migrate_test.go`

**Interfaces:**
- Produces: `func RunMigrations(dsn string) error`. Consumed by Task 5 (`main.go`). Also produces the package-level test fixture `testPostgresDSN` and helper `mustConnect(t *testing.T, dsn string) *pgxpool.Pool`, both reused by Task 2 and Task 3's test files (same package, no import needed).

- [ ] **Step 1: Add the migration dependencies**

Run:
```bash
go get github.com/golang-migrate/migrate/v4@v4.19.1
go get github.com/golang-migrate/migrate/v4/database/pgx/v5@v4.19.1
go get github.com/golang-migrate/migrate/v4/source/iofs@v4.19.1
```

- [ ] **Step 2: Write the migration SQL files**

```sql
-- internal/providers/state/postgres/migrations/000001_initial_schema.up.sql
CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Tracks each deployment attempt for a service.
CREATE TABLE deployments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    stack_name      TEXT NOT NULL,
    service_name    TEXT NOT NULL,
    manifest_hash   TEXT NOT NULL,
    image           TEXT NOT NULL,
    status          TEXT NOT NULL,
    retry_count     INT NOT NULL DEFAULT 0,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);

-- Individual events within a deployment, or a manifest-level event with no
-- associated deployment (deployment_id NULL), e.g. manifest_validation_failed.
CREATE TABLE pipeline_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id   UUID REFERENCES deployments(id),
    event_type      TEXT NOT NULL,
    message         TEXT NOT NULL,
    metadata        JSONB,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Records the current live state of each deployed service.
CREATE TABLE service_state (
    stack_name      TEXT NOT NULL,
    service_name    TEXT NOT NULL,
    current_image   TEXT NOT NULL,
    status          TEXT NOT NULL,
    last_deployed_at TIMESTAMPTZ,
    PRIMARY KEY (stack_name, service_name)
);

-- Records backup job outcomes, keyed by cluster name.
CREATE TABLE backup_records (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster_name    TEXT NOT NULL,
    backup_type     TEXT NOT NULL,
    status          TEXT NOT NULL,
    destination     TEXT NOT NULL,
    size_bytes      BIGINT,
    error_message   TEXT,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);

-- Portal read-only role (technical-design.md Section 8.3). Created with no
-- password: an operator must ALTER ROLE ... PASSWORD '...' before Phase 2
-- can use it. Nothing in Phase 1 depends on the role being able to log in.
CREATE ROLE homestead_portal LOGIN;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO homestead_portal;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO homestead_portal;
```

```sql
-- internal/providers/state/postgres/migrations/000001_initial_schema.down.sql
DROP OWNED BY homestead_portal;
DROP ROLE IF EXISTS homestead_portal;
DROP TABLE IF EXISTS backup_records;
DROP TABLE IF EXISTS service_state;
DROP TABLE IF EXISTS pipeline_events;
DROP TABLE IF EXISTS deployments;
```

- [ ] **Step 3: Write RunMigrations**

```go
// internal/providers/state/postgres/migrate.go
package postgres

import (
	"embed"
	"errors"
	"fmt"
	"net/url"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// RunMigrations applies all pending schema migrations (technical-design.md
// Section 8.2) to the database at dsn, using golang-migrate. It is safe to
// call on every agent startup: already-applied migrations are skipped, and
// migrations already at the latest version return no error.
func RunMigrations(dsn string) error {
	sourceDriver, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("loading embedded migrations: %w", err)
	}

	migrateDSN, err := toPgx5URL(dsn)
	if err != nil {
		return fmt.Errorf("preparing migration DSN: %w", err)
	}

	m, err := migrate.NewWithSourceInstance("iofs", sourceDriver, migrateDSN)
	if err != nil {
		return fmt.Errorf("initializing migrator: %w", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("applying migrations: %w", err)
	}

	return nil
}

// toPgx5URL rewrites dsn's scheme to "pgx5", the scheme the golang-migrate
// pgx/v5 database driver registers itself under.
func toPgx5URL(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parsing DSN: %w", err)
	}
	u.Scheme = "pgx5"
	return u.String(), nil
}
```

- [ ] **Step 4: Write the TestMain container harness**

This starts a real `postgres:16` Docker container once for this package's whole test suite, and tears it down afterward. Note the use of a helper function (`runTestMain`) rather than putting cleanup logic directly in `TestMain`: `os.Exit` does not run deferred functions, so cleanup must happen in a function that returns normally before `TestMain` calls `os.Exit`.

```go
// internal/providers/state/postgres/main_test.go
package postgres

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// testPostgresDSN is the DSN for the ephemeral postgres:16 container
// started by TestMain, shared by every test in this package.
var testPostgresDSN string

// TestMain starts a real postgres:16 container for the duration of this
// package's tests and tears it down afterward. Tests exercise real SQL
// against a real database rather than mocking pgx, consistent with this
// project's established testing conventions.
func TestMain(m *testing.M) {
	os.Exit(runTestMain(m))
}

// runTestMain does the actual work. Its cleanup steps run via defer before
// it returns an exit code to TestMain, since TestMain's own os.Exit call
// would otherwise skip any defers registered directly in TestMain.
func runTestMain(m *testing.M) int {
	containerName := fmt.Sprintf("homestead-test-postgres-%d", time.Now().UnixNano())

	runArgs := []string{
		"run", "-d", "--rm",
		"--name", containerName,
		"-e", "POSTGRES_PASSWORD=postgres",
		"-e", "POSTGRES_USER=postgres",
		"-e", "POSTGRES_DB=homestead_test",
		"-p", "127.0.0.1::5432",
		"postgres:16",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "starting postgres test container: %v: %s\n", err, out)
		return 1
	}
	defer func() {
		exec.Command("docker", "rm", "-f", containerName).Run()
	}()

	portOut, err := exec.Command("docker", "port", containerName, "5432/tcp").CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "getting postgres test container port: %v: %s\n", err, portOut)
		return 1
	}
	portLine := strings.TrimSpace(string(portOut))
	idx := strings.LastIndex(portLine, ":")
	if idx < 0 {
		fmt.Fprintf(os.Stderr, "unexpected docker port output: %q\n", portLine)
		return 1
	}
	hostPort := portLine[idx+1:]

	testPostgresDSN = fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%s/homestead_test?sslmode=disable", hostPort)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := waitForPostgres(ctx, testPostgresDSN); err != nil {
		fmt.Fprintf(os.Stderr, "waiting for postgres test container: %v\n", err)
		return 1
	}

	return m.Run()
}

// waitForPostgres polls until a connection to dsn succeeds or ctx expires.
func waitForPostgres(ctx context.Context, dsn string) error {
	for {
		pool, err := pgxpool.New(ctx, dsn)
		if err == nil {
			pingErr := pool.Ping(ctx)
			pool.Close()
			if pingErr == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// mustConnect returns a connection pool to dsn, failing the test
// immediately if it cannot connect.
func mustConnect(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connecting to %s: %v", dsn, err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Fatalf("pinging %s: %v", dsn, err)
	}
	return pool
}
```

- [ ] **Step 5: Write the failing tests**

```go
// internal/providers/state/postgres/migrate_test.go
package postgres

import (
	"context"
	"testing"
)

func TestRunMigrations_CreatesExpectedTables(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}

	pool := mustConnect(t, testPostgresDSN)
	defer pool.Close()

	for _, table := range []string{"deployments", "pipeline_events", "service_state", "backup_records"} {
		var exists bool
		err := pool.QueryRow(context.Background(),
			`SELECT EXISTS (SELECT FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)`,
			table,
		).Scan(&exists)
		if err != nil {
			t.Fatalf("checking table %s exists: %v", table, err)
		}
		if !exists {
			t.Errorf("table %q does not exist after RunMigrations()", table)
		}
	}
}

func TestRunMigrations_Idempotent(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("first RunMigrations() returned unexpected error: %v", err)
	}
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("second RunMigrations() returned unexpected error: %v", err)
	}
}

func TestRunMigrations_PipelineEventsDeploymentIDIsNullable(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}

	pool := mustConnect(t, testPostgresDSN)
	defer pool.Close()

	_, err := pool.Exec(context.Background(),
		`INSERT INTO pipeline_events (deployment_id, event_type, message) VALUES (NULL, 'test_event', 'test')`,
	)
	if err != nil {
		t.Fatalf("inserting pipeline_event with NULL deployment_id: %v", err)
	}
}

func TestRunMigrations_HomesteadPortalRoleCanSelect(t *testing.T) {
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}

	pool := mustConnect(t, testPostgresDSN)
	defer pool.Close()

	var hasSelect bool
	err := pool.QueryRow(context.Background(),
		`SELECT has_table_privilege('homestead_portal', 'public.deployments', 'SELECT')`,
	).Scan(&hasSelect)
	if err != nil {
		t.Fatalf("checking homestead_portal privileges: %v", err)
	}
	if !hasSelect {
		t.Error("homestead_portal does not have SELECT on public.deployments")
	}
}
```

- [ ] **Step 6: Run tests to verify they fail, then pass**

Run: `go test ./internal/providers/state/postgres/... -v`
Expected: this is the first code in the package, so it FAILS to even compile until Steps 3-4 exist; once `migrate.go` and `main_test.go` are in place, all four tests should PASS against the real container `TestMain` starts. Confirm Docker is running first (`docker info`).

- [ ] **Step 7: Commit**

```bash
git add go.mod go.sum internal/providers/state/postgres/migrations internal/providers/state/postgres/migrate.go internal/providers/state/postgres/main_test.go internal/providers/state/postgres/migrate_test.go
git commit -m "feat: add postgres schema migrations"
```

---

### Task 2: Store: NewStore, RecordDeployment, UpdateDeployment

**Files:**
- Create: `internal/providers/state/postgres/store.go`
- Test: `internal/providers/state/postgres/store_test.go`

**Interfaces:**
- Consumes: `RunMigrations`, `testPostgresDSN`, `mustConnect` (Task 1). `state.Deployment`, `state.DeploymentStatus` (+ constants), `state.DeploymentOutcome`, `state.StateStore` (Milestone 1, `internal/providers/state`).
- Produces: `type Store struct{...}`, `func NewStore(pool *pgxpool.Pool) *Store`, `func (s *Store) RecordDeployment(ctx context.Context, d state.Deployment) (string, error)`, `func (s *Store) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error`. Extended by Task 3 with the remaining `StateStore` methods.

- [ ] **Step 1: Write the failing tests**

```go
// internal/providers/state/postgres/store_test.go
package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// newTestStore runs migrations against the shared test container and
// returns a Store plus the underlying pool (the caller must Close it).
func newTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	if err := RunMigrations(testPostgresDSN); err != nil {
		t.Fatalf("RunMigrations() returned unexpected error: %v", err)
	}
	pool := mustConnect(t, testPostgresDSN)
	return NewStore(pool), pool
}

// uniqueName returns a value unique to this test run, so tests can insert
// rows without colliding with rows left by other tests sharing the same
// container.
func uniqueName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
}

func TestStore_RecordAndUpdateDeployment(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	id, err := store.RecordDeployment(ctx, state.Deployment{
		StackName:    stack,
		ServiceName:  "api",
		ManifestHash: "abc123",
		Image:        "nginx:latest",
		Status:       state.DeploymentStatusPending,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}
	if id == "" {
		t.Fatal("RecordDeployment() returned an empty id")
	}

	completedAt := time.Now().UTC()
	if err := store.UpdateDeployment(ctx, id, state.DeploymentStatusSucceeded, &state.DeploymentOutcome{RetryCount: 2, CompletedAt: completedAt}); err != nil {
		t.Fatalf("UpdateDeployment() returned unexpected error: %v", err)
	}

	var status string
	var retryCount int
	err = pool.QueryRow(ctx, `SELECT status, retry_count FROM deployments WHERE id = $1`, id).Scan(&status, &retryCount)
	if err != nil {
		t.Fatalf("querying updated deployment: %v", err)
	}
	if status != string(state.DeploymentStatusSucceeded) {
		t.Errorf("status = %q, want %q", status, state.DeploymentStatusSucceeded)
	}
	if retryCount != 2 {
		t.Errorf("retry_count = %d, want 2", retryCount)
	}
}

func TestStore_UpdateDeployment_UnknownIDReturnsError(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()

	err := store.UpdateDeployment(context.Background(), "00000000-0000-0000-0000-000000000000", state.DeploymentStatusFailed, nil)
	if err == nil {
		t.Fatal("UpdateDeployment() with an unknown id returned nil error, want an error")
	}
}

func TestStore_UpdateDeployment_NilOutcomeLeavesRetryCountAndCompletedAtUnchanged(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	id, err := store.RecordDeployment(ctx, state.Deployment{
		StackName:    stack,
		ServiceName:  "api",
		ManifestHash: "abc123",
		Image:        "nginx:latest",
		Status:       state.DeploymentStatusPending,
		RetryCount:   1,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}

	if err := store.UpdateDeployment(ctx, id, state.DeploymentStatusRunning, nil); err != nil {
		t.Fatalf("UpdateDeployment() returned unexpected error: %v", err)
	}

	var status string
	var retryCount int
	var completedAt *time.Time
	err = pool.QueryRow(ctx, `SELECT status, retry_count, completed_at FROM deployments WHERE id = $1`, id).Scan(&status, &retryCount, &completedAt)
	if err != nil {
		t.Fatalf("querying updated deployment: %v", err)
	}
	if status != string(state.DeploymentStatusRunning) {
		t.Errorf("status = %q, want %q", status, state.DeploymentStatusRunning)
	}
	if retryCount != 1 {
		t.Errorf("retry_count = %d, want unchanged 1, got %d", retryCount, retryCount)
	}
	if completedAt != nil {
		t.Errorf("completed_at = %v, want nil (unchanged)", completedAt)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/state/postgres/... -run TestStore`
Expected: FAIL, `Store`/`NewStore` undefined.

- [ ] **Step 3: Implement Store, NewStore, RecordDeployment, UpdateDeployment**

```go
// internal/providers/state/postgres/store.go
package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// Store implements state.StateStore (internal/providers/state) against a
// PostgreSQL database, using a connection pool. Per technical-design.md
// Section 11.5's "state store writes" note, writes from concurrent
// goroutines are serialized at the database level; no additional
// application-level lock is needed. Each operation is its own short
// transaction (implicit, one statement per call).
type Store struct {
	pool *pgxpool.Pool
}

// NewStore constructs a Store backed by pool. The caller owns the pool's
// lifecycle (creation and Close).
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// RecordDeployment implements state.StateStore.RecordDeployment.
func (s *Store) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	const query = `
		INSERT INTO deployments (stack_name, service_name, manifest_hash, image, status, retry_count)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`
	var id string
	err := s.pool.QueryRow(ctx, query, d.StackName, d.ServiceName, d.ManifestHash, d.Image, d.Status, d.RetryCount).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("recording deployment: %w", err)
	}
	return id, nil
}

// UpdateDeployment implements state.StateStore.UpdateDeployment. A nil
// outcome updates only status, leaving retry_count and completed_at
// unchanged.
func (s *Store) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error {
	var (
		retryCount  *int
		completedAt *time.Time
	)
	if outcome != nil {
		retryCount = &outcome.RetryCount
		completedAt = &outcome.CompletedAt
	}

	const query = `
		UPDATE deployments
		SET status = $2, retry_count = COALESCE($3, retry_count), completed_at = COALESCE($4, completed_at)
		WHERE id = $1
	`
	tag, err := s.pool.Exec(ctx, query, id, status, retryCount, completedAt)
	if err != nil {
		return fmt.Errorf("updating deployment %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("updating deployment %s: no such deployment", id)
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/state/postgres/... -v`
Expected: PASS (all tests from Task 1 and Task 2).

- [ ] **Step 5: Commit**

```bash
git add internal/providers/state/postgres/store.go internal/providers/state/postgres/store_test.go
git commit -m "feat: add postgres StateStore RecordDeployment and UpdateDeployment"
```

---

### Task 3: Store: RecordEvent, RecordBackup, UpdateServiceState

**Files:**
- Modify: `internal/providers/state/postgres/store.go` (add three methods)
- Modify: `internal/providers/state/postgres/store_test.go` (add tests)
- Modify: `internal/providers/state/store.go` (Milestone 1's interface file: doc comment only)

**Interfaces:**
- Consumes: `Store`, `NewStore` (Task 2). `state.PipelineEvent`, `state.BackupRecord`, `state.BackupType`/`state.BackupStatus` (+ constants), `state.ServiceState`, `state.ServiceStateStatus` (+ constants) (Milestone 1).
- Produces: `func (s *Store) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error`, `func (s *Store) RecordBackup(ctx context.Context, b state.BackupRecord) error`, `func (s *Store) UpdateServiceState(ctx context.Context, svc state.ServiceState) error`. `Store` now fully implements `state.StateStore`, consumed by Task 5 (`main.go`).

- [ ] **Step 1: Update the interface doc comment for nullable deploymentID**

In `internal/providers/state/store.go`, update `RecordEvent`'s doc comment (leave the method signature itself unchanged):

```go
	// RecordEvent records a pipeline event, optionally associated with a
	// deployment. Pass an empty string for deploymentID to record an event
	// with no associated deployment (for example, a manifest-level
	// validation failure detected before any deployment sequence begins).
	RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error
```

- [ ] **Step 2: Write the failing tests**

Add to `internal/providers/state/postgres/store_test.go`:

```go
func TestStore_RecordEvent_WithDeployment(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	deploymentID, err := store.RecordDeployment(ctx, state.Deployment{
		StackName:    stack,
		ServiceName:  "api",
		ManifestHash: "abc123",
		Image:        "nginx:latest",
		Status:       state.DeploymentStatusPending,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}

	event := state.PipelineEvent{
		EventType:  "fetching_secrets",
		Message:    "fetching secrets",
		Metadata:   map[string]interface{}{"count": float64(3)},
		OccurredAt: time.Now().UTC(),
	}
	if err := store.RecordEvent(ctx, deploymentID, event); err != nil {
		t.Fatalf("RecordEvent() returned unexpected error: %v", err)
	}

	var eventType, message string
	var storedDeploymentID *string
	err = pool.QueryRow(ctx, `SELECT event_type, message, deployment_id::text FROM pipeline_events WHERE deployment_id = $1`, deploymentID).
		Scan(&eventType, &message, &storedDeploymentID)
	if err != nil {
		t.Fatalf("querying recorded event: %v", err)
	}
	if eventType != "fetching_secrets" {
		t.Errorf("event_type = %q, want %q", eventType, "fetching_secrets")
	}
	if storedDeploymentID == nil || *storedDeploymentID != deploymentID {
		t.Errorf("deployment_id = %v, want %q", storedDeploymentID, deploymentID)
	}
}

func TestStore_RecordEvent_WithoutDeployment(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()

	event := state.PipelineEvent{
		EventType:  "manifest_validation_failed",
		Message:    "stacks[myapp]: compose file not found",
		OccurredAt: time.Now().UTC(),
	}
	if err := store.RecordEvent(ctx, "", event); err != nil {
		t.Fatalf("RecordEvent() with no deployment returned unexpected error: %v", err)
	}

	var count int
	err := pool.QueryRow(ctx,
		`SELECT count(*) FROM pipeline_events WHERE event_type = 'manifest_validation_failed' AND deployment_id IS NULL AND message = $1`,
		event.Message,
	).Scan(&count)
	if err != nil {
		t.Fatalf("querying recorded event: %v", err)
	}
	if count != 1 {
		t.Errorf("found %d matching rows, want 1", count)
	}
}

func TestStore_RecordBackup(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	cluster := uniqueName(t)

	sizeBytes := int64(1024)
	err := store.RecordBackup(ctx, state.BackupRecord{
		ClusterName: cluster,
		BackupType:  state.BackupTypeScheduled,
		Status:      state.BackupStatusSucceeded,
		Destination: "/mnt/backup/" + cluster,
		SizeBytes:   &sizeBytes,
	})
	if err != nil {
		t.Fatalf("RecordBackup() returned unexpected error: %v", err)
	}

	var status string
	var storedSize *int64
	err = pool.QueryRow(ctx, `SELECT status, size_bytes FROM backup_records WHERE cluster_name = $1`, cluster).Scan(&status, &storedSize)
	if err != nil {
		t.Fatalf("querying recorded backup: %v", err)
	}
	if status != string(state.BackupStatusSucceeded) {
		t.Errorf("status = %q, want %q", status, state.BackupStatusSucceeded)
	}
	if storedSize == nil || *storedSize != 1024 {
		t.Errorf("size_bytes = %v, want 1024", storedSize)
	}
}

func TestStore_UpdateServiceState_InsertsThenUpserts(t *testing.T) {
	store, pool := newTestStore(t)
	defer pool.Close()
	ctx := context.Background()
	stack := uniqueName(t)

	if err := store.UpdateServiceState(ctx, state.ServiceState{
		StackName:    stack,
		ServiceName:  "api",
		CurrentImage: "nginx:1.0",
		Status:       state.ServiceStateStatusRunning,
	}); err != nil {
		t.Fatalf("first UpdateServiceState() returned unexpected error: %v", err)
	}

	if err := store.UpdateServiceState(ctx, state.ServiceState{
		StackName:    stack,
		ServiceName:  "api",
		CurrentImage: "nginx:2.0",
		Status:       state.ServiceStateStatusRunning,
	}); err != nil {
		t.Fatalf("second UpdateServiceState() returned unexpected error: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM service_state WHERE stack_name = $1 AND service_name = 'api'`, stack).Scan(&count); err != nil {
		t.Fatalf("counting service_state rows: %v", err)
	}
	if count != 1 {
		t.Errorf("found %d rows for %s/api, want 1 (upsert, not duplicate insert)", count, stack)
	}

	var currentImage string
	if err := pool.QueryRow(ctx, `SELECT current_image FROM service_state WHERE stack_name = $1 AND service_name = 'api'`, stack).Scan(&currentImage); err != nil {
		t.Fatalf("querying service_state: %v", err)
	}
	if currentImage != "nginx:2.0" {
		t.Errorf("current_image = %q, want %q (the second update)", currentImage, "nginx:2.0")
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/providers/state/postgres/... -run 'TestStore_RecordEvent|TestStore_RecordBackup|TestStore_UpdateServiceState'`
Expected: FAIL, `RecordEvent`/`RecordBackup`/`UpdateServiceState` undefined.

- [ ] **Step 4: Implement the remaining three methods**

Add to `internal/providers/state/postgres/store.go` (add `"encoding/json"` to the imports):

```go
// RecordEvent implements state.StateStore.RecordEvent. An empty
// deploymentID records the event with no associated deployment (NULL in
// pipeline_events.deployment_id).
func (s *Store) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error {
	var metadataJSON []byte
	if event.Metadata != nil {
		var err error
		metadataJSON, err = json.Marshal(event.Metadata)
		if err != nil {
			return fmt.Errorf("marshaling event metadata: %w", err)
		}
	}

	var depID *string
	if deploymentID != "" {
		depID = &deploymentID
	}

	const query = `
		INSERT INTO pipeline_events (deployment_id, event_type, message, metadata)
		VALUES ($1, $2, $3, $4)
	`
	if _, err := s.pool.Exec(ctx, query, depID, event.EventType, event.Message, metadataJSON); err != nil {
		return fmt.Errorf("recording pipeline event: %w", err)
	}
	return nil
}

// RecordBackup implements state.StateStore.RecordBackup.
func (s *Store) RecordBackup(ctx context.Context, b state.BackupRecord) error {
	var errMsg *string
	if b.ErrorMessage != "" {
		errMsg = &b.ErrorMessage
	}

	const query = `
		INSERT INTO backup_records (cluster_name, backup_type, status, destination, size_bytes, error_message, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	if _, err := s.pool.Exec(ctx, query, b.ClusterName, b.BackupType, b.Status, b.Destination, b.SizeBytes, errMsg, b.CompletedAt); err != nil {
		return fmt.Errorf("recording backup: %w", err)
	}
	return nil
}

// UpdateServiceState implements state.StateStore.UpdateServiceState,
// inserting a new row or updating the existing one for the same
// stack/service (service_state's primary key).
func (s *Store) UpdateServiceState(ctx context.Context, svc state.ServiceState) error {
	const query = `
		INSERT INTO service_state (stack_name, service_name, current_image, status, last_deployed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (stack_name, service_name)
		DO UPDATE SET current_image = EXCLUDED.current_image, status = EXCLUDED.status, last_deployed_at = EXCLUDED.last_deployed_at
	`
	if _, err := s.pool.Exec(ctx, query, svc.StackName, svc.ServiceName, svc.CurrentImage, svc.Status, svc.LastDeployedAt); err != nil {
		return fmt.Errorf("updating service state: %w", err)
	}
	return nil
}
```

Also add the compile-time interface assertion near the top of the file (after the imports, before `Store`'s definition, or in `store_test.go`; either is fine, but pick `store_test.go` to match this project's established pattern):

```go
var _ state.StateStore = (*Store)(nil)
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/providers/state/postgres/... -v`
Expected: PASS (all tests from Tasks 1, 2, and 3).

- [ ] **Step 6: Commit**

```bash
git add internal/providers/state/store.go internal/providers/state/postgres/store.go internal/providers/state/postgres/store_test.go
git commit -m "feat: complete postgres StateStore implementation"
```

---

### Task 4: Health Status Refactor for Multiple Dependencies

**Files:**
- Modify: `internal/health/status.go`
- Modify: `internal/health/handler.go`
- Modify: `internal/health/handler_test.go`
- Modify: `internal/health/server.go`
- Modify: `internal/health/server_test.go`

**Interfaces:**
- Produces: `type DependencyStatus struct{...}` (embedded by `ConfigProviderStatus` and the new `StateStoreStatus`), `type StateStoreStatus struct{...}`, `type StateStoreChecker interface{ Ping(ctx context.Context) error }`. Changes `Handler(status *Status) http.Handler` to `Handler(status *Status, stateStore StateStoreChecker) http.Handler`, and `NewServer(bindAddress string, port int, status *Status) (*Server, error)` to `NewServer(bindAddress string, port int, status *Status, stateStore StateStoreChecker) (*Server, error)`. Consumed by Task 5 (`main.go`), which passes a `*pgxpool.Pool` directly as the `StateStoreChecker` argument (it already has a matching `Ping(ctx context.Context) error` method).

- [ ] **Step 1: Refactor status.go**

```go
// internal/health/status.go
package health

import (
	"sync"
	"time"
)

// DependencyStatus is the reachability information common to every
// dependency reported by GET /status: whether it is currently reachable,
// and when that was last determined.
type DependencyStatus struct {
	Reachable  bool       `json:"reachable"`
	LastPollAt *time.Time `json:"last_poll_at,omitempty"`
}

// ConfigProviderStatus is the config_provider section of the GET /status
// JSON body (technical-design.md Section 4.6).
type ConfigProviderStatus struct {
	DependencyStatus
	LastManifestHash string `json:"last_manifest_hash,omitempty"`
}

// StateStoreStatus is the state_store section of the GET /status JSON
// body. Unlike the config provider, which is polled periodically, state
// store reachability is checked live on every /status request (a database
// ping is cheap and gives the freshest possible answer), so nothing in
// this package records it in advance; see internal/health's Handler.
type StateStoreStatus struct {
	DependencyStatus
}

// Status is a thread-safe holder of the dependency status the /status
// endpoint reports on. The polling loop calls RecordConfigProviderPoll
// after every fetch attempt; the HTTP handler reads a snapshot via
// ConfigProvider.
type Status struct {
	mu             sync.RWMutex
	configProvider ConfigProviderStatus
}

// NewStatus returns a Status with no recorded polls yet. Its zero-value
// ConfigProviderStatus reports Reachable false and a nil LastPollAt,
// reflecting that readiness is unknown until the first poll completes.
func NewStatus() *Status {
	return &Status{}
}

// RecordConfigProviderPoll records the outcome of a single config provider
// poll attempt: whether the provider was reachable, and the manifest hash
// currently known to be current (the caller's lastHash, whether or not
// this particular poll changed it). LastPollAt only advances when
// reachable is true, since it reflects the last successful poll, not
// merely the last attempt; on an unreachable poll it is left unchanged
// (nil if there has never been a successful poll yet).
func (s *Status) RecordConfigProviderPoll(reachable bool, manifestHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastPollAt := s.configProvider.LastPollAt
	if reachable {
		now := time.Now().UTC()
		lastPollAt = &now
	}
	s.configProvider = ConfigProviderStatus{
		DependencyStatus: DependencyStatus{
			Reachable:  reachable,
			LastPollAt: lastPollAt,
		},
		LastManifestHash: manifestHash,
	}
}

// ConfigProvider returns a snapshot of the current config provider status.
func (s *Status) ConfigProvider() ConfigProviderStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configProvider
}
```

(`status_test.go` needs no changes: Go promotes an embedded struct's fields, so `cp.Reachable`, `cp.LastPollAt`, and `cp.LastManifestHash` continue to compile and behave exactly as before.)

- [ ] **Step 2: Refactor handler.go**

```go
// internal/health/handler.go
package health

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// StateStoreChecker reports whether the state store is currently
// reachable. *pgxpool.Pool (github.com/jackc/pgx/v5/pgxpool) satisfies
// this interface via its own Ping method, so it can be passed directly
// without a wrapper.
type StateStoreChecker interface {
	Ping(ctx context.Context) error
}

// statusResponse is the JSON body returned by GET /status. Later
// milestones add secret_provider and backup_container fields to this same
// struct as those providers land.
type statusResponse struct {
	Status         string               `json:"status"`
	ConfigProvider ConfigProviderStatus `json:"config_provider"`
	StateStore     StateStoreStatus     `json:"state_store"`
}

// Handler returns an http.Handler serving GET /health and GET /status
// against status and stateStore (technical-design.md Section 4.6). Both
// endpoints are read-only and unauthenticated, consistent with the server
// being bound to loopback only.
func Handler(status *Status, stateStore StateStoreChecker) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", handleHealth)
	mux.HandleFunc("/status", handleStatus(status, stateStore))
	return mux
}

// handleHealth is a simple liveness check: it returns 200 OK with the
// plain body "ok" whenever the HTTP server itself is able to respond. It
// never reflects dependency state.
func handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

// handleStatus returns a handler reporting readiness and dependency
// detail. It responds 200 OK only if every dependency is reachable, or
// 503 Service Unavailable with the same JSON body otherwise.
func handleStatus(status *Status, stateStore StateStoreChecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cp := status.ConfigProvider()

		now := time.Now().UTC()
		ssReachable := stateStore.Ping(r.Context()) == nil
		ss := StateStoreStatus{
			DependencyStatus: DependencyStatus{
				Reachable:  ssReachable,
				LastPollAt: &now,
			},
		}

		resp := statusResponse{
			Status:         "ok",
			ConfigProvider: cp,
			StateStore:     ss,
		}

		code := http.StatusOK
		if !cp.Reachable || !ss.Reachable {
			resp.Status = "degraded"
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(resp)
	}
}
```

- [ ] **Step 3: Rewrite handler_test.go**

```go
// internal/health/handler_test.go
package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeStateStoreChecker is a test double for StateStoreChecker.
type fakeStateStoreChecker struct {
	err error
}

func (f fakeStateStoreChecker) Ping(ctx context.Context) error {
	return f.err
}

func TestHandleHealth_ReturnsOK(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus(), fakeStateStoreChecker{}).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec.Body.String() != "ok" {
		t.Errorf("body = %q, want %q", rec.Body.String(), "ok")
	}
}

func TestHandleHealth_IgnoresDependencyState(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(false, "")

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	Handler(status, fakeStateStoreChecker{err: errors.New("db down")}).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d even when dependencies are unreachable", rec.Code, http.StatusOK)
	}
	if rec.Body.String() != "ok" {
		t.Errorf("body = %q, want %q even when dependencies are unreachable", rec.Body.String(), "ok")
	}
}

func TestHandleStatus_AllReachableReturnsOK(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(true, "abc123")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status, fakeStateStoreChecker{}).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshaling response body: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("body.Status = %q, want %q", body.Status, "ok")
	}
	if !body.ConfigProvider.Reachable {
		t.Errorf("body.ConfigProvider.Reachable = false, want true")
	}
	if body.ConfigProvider.LastManifestHash != "abc123" {
		t.Errorf("body.ConfigProvider.LastManifestHash = %q, want %q", body.ConfigProvider.LastManifestHash, "abc123")
	}
	if !body.StateStore.Reachable {
		t.Errorf("body.StateStore.Reachable = false, want true")
	}
}

func TestHandleStatus_ConfigProviderUnreachableReturns503(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(false, "")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status, fakeStateStoreChecker{}).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}

	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshaling response body: %v", err)
	}
	if body.Status != "degraded" {
		t.Errorf("body.Status = %q, want %q", body.Status, "degraded")
	}
}

func TestHandleStatus_StateStoreUnreachableReturns503(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(true, "abc123")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status, fakeStateStoreChecker{err: errors.New("connection refused")}).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}

	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshaling response body: %v", err)
	}
	if body.Status != "degraded" {
		t.Errorf("body.Status = %q, want %q", body.Status, "degraded")
	}
	if body.StateStore.Reachable {
		t.Errorf("body.StateStore.Reachable = true, want false")
	}
	if !body.ConfigProvider.Reachable {
		t.Error("body.ConfigProvider.Reachable = false, want true (only the state store is unreachable in this test)")
	}
}

func TestHandleStatus_NoPollYetReturns503(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus(), fakeStateStoreChecker{}).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestHandleStatus_ContentTypeIsJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus(), fakeStateStoreChecker{}).ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json")
	}
}
```

- [ ] **Step 4: Update server.go's NewServer signature**

```go
// internal/health/server.go
package health

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Server is the agent's local-only health/status HTTP server
// (technical-design.md Section 4.6). It is bound to a loopback address by
// default and is never intended to be reachable off-host.
type Server struct {
	listener   net.Listener
	httpServer *http.Server
}

// NewServer binds a listener at bindAddress:port and constructs a Server
// serving Handler(status, stateStore) on it. It returns a descriptive
// error if binding fails, for example if the port is already in use,
// consistent with this project's fail-loudly-on-startup convention.
func NewServer(bindAddress string, port int, status *Status, stateStore StateStoreChecker) (*Server, error) {
	addr := net.JoinHostPort(bindAddress, fmt.Sprintf("%d", port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("binding health server to %s: %w", addr, err)
	}

	return &Server{
		listener: listener,
		httpServer: &http.Server{
			Handler:      Handler(status, stateStore),
			ReadTimeout:  5 * time.Second,
			WriteTimeout: 5 * time.Second,
		},
	}, nil
}

// Addr returns the address the server is actually listening on, useful
// when port 0 was requested and the OS assigned an ephemeral port.
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// Start begins serving in a background goroutine and returns immediately.
// Any Serve error other than the expected http.ErrServerClosed (returned
// after Shutdown) is sent to errCh.
func (s *Server) Start(errCh chan<- error) {
	go func() {
		if err := s.httpServer.Serve(s.listener); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()
}

// Shutdown gracefully stops the server, waiting for in-flight requests to
// finish until ctx's deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}
```

- [ ] **Step 5: Update server_test.go for the new NewServer signature**

```go
// internal/health/server_test.go
package health

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestServer_HealthEndpointServesOverRealHTTP(t *testing.T) {
	server, err := NewServer("127.0.0.1", 0, NewStatus(), fakeStateStoreChecker{})
	if err != nil {
		t.Fatalf("NewServer() returned unexpected error: %v", err)
	}

	errCh := make(chan error, 1)
	server.Start(errCh)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()

	resp, err := http.Get("http://" + server.Addr() + "/health")
	if err != nil {
		t.Fatalf("GET /health returned unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /health status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	select {
	case err := <-errCh:
		t.Fatalf("server reported an unexpected error: %v", err)
	default:
	}
}

func TestServer_BindFailureReturnsDescriptiveError(t *testing.T) {
	first, err := NewServer("127.0.0.1", 0, NewStatus(), fakeStateStoreChecker{})
	if err != nil {
		t.Fatalf("first NewServer() returned unexpected error: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = first.Shutdown(ctx)
	}()

	_, portStr, err := net.SplitHostPort(first.Addr())
	if err != nil {
		t.Fatalf("splitting address %q: %v", first.Addr(), err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parsing port %q: %v", portStr, err)
	}

	if _, err := NewServer("127.0.0.1", port, NewStatus(), fakeStateStoreChecker{}); err == nil {
		t.Fatal("second NewServer() on an already-bound port returned nil error, want a bind error")
	}
}

func TestServer_ShutdownStopsServing(t *testing.T) {
	server, err := NewServer("127.0.0.1", 0, NewStatus(), fakeStateStoreChecker{})
	if err != nil {
		t.Fatalf("NewServer() returned unexpected error: %v", err)
	}

	errCh := make(chan error, 1)
	server.Start(errCh)

	addr := server.Addr()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() returned unexpected error: %v", err)
	}

	if _, err := http.Get("http://" + addr + "/health"); err == nil {
		t.Error("GET /health after Shutdown() succeeded, want a connection error")
	}
}
```

- [ ] **Step 6: Run tests to verify they pass**

Run: `go test ./internal/health/... -v -race`
Expected: PASS (all tests, including the refactored ones).

- [ ] **Step 7: Commit**

```bash
git add internal/health
git commit -m "refactor: extend /status to aggregate multiple dependencies"
```

---

### Task 5: Wire main.go

**Files:**
- Modify: `cmd/agent/main.go`

**Interfaces:**
- Consumes: `postgres.RunMigrations`, `postgres.NewStore` (Tasks 1-3), `health.NewServer` (now 4-arg, Task 4), `providers.Registry.RegisterStateStore`/`NewStateStore` (Milestone 1), `pgxpool.New`/`(*pgxpool.Pool).Ping` (`github.com/jackc/pgx/v5/pgxpool`).
- Produces: the running agent's Postgres-backed state persistence and `/status`'s `state_store` field, which the acceptance criteria are checked against.

- [ ] **Step 1: Replace main.go with the postgres-integrated startup sequence**

```go
// cmd/agent/main.go
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/health"
	"github.com/outoforbitdev/homestead/internal/providers"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/config/git"
	"github.com/outoforbitdev/homestead/internal/providers/state"
	"github.com/outoforbitdev/homestead/internal/providers/state/postgres"
)

func main() {
	configPath := flag.String("config", "/etc/homestead/agent.yml", "path to the agent configuration file")
	flag.Parse()

	cfg, err := agentconfig.Load(*configPath)
	if err != nil {
		log.Fatalf("homestead: configuration error: %v", err)
	}

	if err := agentconfig.ValidateBootstrapEnv(os.Getenv); err != nil {
		log.Fatalf("homestead: %v", err)
	}

	if err := agent.CheckToolsPresent(exec.LookPath); err != nil {
		log.Fatalf("homestead: %v", err)
	}

	dsn := os.Getenv("POSTGRES_DSN")
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		log.Fatalf("homestead: state store: %v", err)
	}
	defer pool.Close()

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	pingErr := pool.Ping(pingCtx)
	pingCancel()
	if pingErr != nil {
		log.Fatalf("homestead: state store unreachable: %v", pingErr)
	}

	if err := postgres.RunMigrations(dsn); err != nil {
		log.Fatalf("homestead: state store: %v", err)
	}

	registry := providers.NewRegistry()
	registry.RegisterStateStore("postgres", func(rawConfig interface{}) (state.StateStore, error) {
		return postgres.NewStore(pool), nil
	})
	stateStore, err := registry.NewStateStore(cfg.StateStore.Type, cfg.StateStore.Postgres)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}

	registry.RegisterConfigProvider("git", func(rawConfig interface{}) (configprovider.ConfigProvider, error) {
		gitCfg, ok := rawConfig.(agentconfig.GitConfig)
		if !ok {
			return nil, fmt.Errorf("git config provider: unexpected config type %T", rawConfig)
		}
		return git.NewProvider(gitCfg), nil
	})
	configProvider, err := registry.NewConfigProvider(cfg.ConfigProvider.Type, cfg.ConfigProvider.Git)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}

	status := health.NewStatus()
	healthServer, err := health.NewServer(cfg.Health.BindAddress, cfg.Health.Port, status, pool)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}
	healthErrCh := make(chan error, 1)
	healthServer.Start(healthErrCh)

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lastHash := pollManifest(ctx, configProvider, stateStore, status, "")

	log.Println("homestead: agent running")

	ticker := time.NewTicker(time.Duration(cfg.ConfigProvider.Git.PollInterval))
	defer ticker.Stop()

pollLoop:
	for {
		select {
		case <-ctx.Done():
			break pollLoop
		case err := <-healthErrCh:
			log.Fatalf("homestead: health server error: %v", err)
		case <-ticker.C:
			lastHash = pollManifest(ctx, configProvider, stateStore, status, lastHash)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := healthServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("homestead: health server shutdown error: %v", err)
	}

	log.Println("homestead: shutdown signal received, exiting")
}

// pollManifest calls Fetch once, records the outcome in status, logs the
// outcome, and returns the hash to use as lastHash on the next call. A
// *git.DependencyError is fatal (technical-design.md Section 6.3). A
// *git.GitOperationError marks the config provider unreachable in status
// but is otherwise recoverable. Any other error is a manifest parse or
// validation failure: the config provider is marked reachable (the remote
// itself was fine), the failure is recorded via stateStore.RecordEvent
// with no associated deployment, and lastHash is left unchanged so the
// agent keeps operating on the last valid manifest.
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, stateStore state.StateStore, status *health.Status, lastHash string) string {
	m, hash, err := configProvider.Fetch(ctx, lastHash)
	if err != nil {
		var depErr *git.DependencyError
		if errors.As(err, &depErr) {
			log.Fatalf("homestead: %v", err)
		}
		var gitOpErr *git.GitOperationError
		if errors.As(err, &gitOpErr) {
			status.RecordConfigProviderPoll(false, lastHash)
			log.Printf("homestead: config_fetch_failed: %v", err)
			return lastHash
		}
		status.RecordConfigProviderPoll(true, lastHash)
		recordManifestValidationFailure(ctx, stateStore, err)
		return lastHash
	}
	if m == nil {
		status.RecordConfigProviderPoll(true, lastHash)
		log.Println("homestead: manifest unchanged")
		return lastHash
	}
	status.RecordConfigProviderPoll(true, hash)
	log.Printf("homestead: manifest changed: %s, %d stacks, %d clusters", hash, len(m.Stacks), len(m.DatabaseClusters))
	return hash
}

// recordManifestValidationFailure logs a manifest parse or validation
// failure and records it as a pipeline_event with no associated
// deployment (technical-design.md Section 9.4), since the failure occurs
// at the config-fetch level, before any deployment sequence begins.
func recordManifestValidationFailure(ctx context.Context, stateStore state.StateStore, fetchErr error) {
	log.Printf("homestead: manifest_validation_failed: %v", fetchErr)
	event := state.PipelineEvent{
		EventType:  "manifest_validation_failed",
		Message:    fetchErr.Error(),
		OccurredAt: time.Now().UTC(),
	}
	if recErr := stateStore.RecordEvent(ctx, "", event); recErr != nil {
		log.Printf("homestead: failed to record manifest_validation_failed event: %v", recErr)
	}
}
```

- [ ] **Step 2: Verify it builds and the full test suite passes**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./...`
Expected: builds cleanly, `go vet` reports nothing, `gofmt -l .` prints no filenames, all tests pass (the `internal/providers/state/postgres` package needs Docker running to pass, same as Task 1).

- [ ] **Step 3: Manual smoke test against a real Postgres container and a local test git repo**

This combines Milestone 2's local-bare-repo technique with a real `postgres:16` container, exercising the full path: manifest polling, `pipeline_events` rows, and `/status`'s `state_store` field.

```bash
# Start a real Postgres container.
docker run -d --rm --name homestead-smoke-pg \
  -e POSTGRES_PASSWORD=postgres -e POSTGRES_USER=postgres -e POSTGRES_DB=homestead \
  -p 127.0.0.1:55432:5432 postgres:16
sleep 3

# Set up a local bare git "remote" with a valid manifest.
REMOTE=$(mktemp -d)
git init --bare -b main "$REMOTE"
SCRATCH=$(mktemp -d)
git clone "$REMOTE" "$SCRATCH"
git -C "$SCRATCH" config user.email test@example.com
git -C "$SCRATCH" config user.name Test
mkdir -p "$SCRATCH/stacks"
cat <<'EOF' > "$SCRATCH/manifest.yml"
version: "1"
stacks:
  - name: myapp
    compose: stacks/myapp.yml
    services:
      api:
        type: application
        secret_project: myapp-prod
        secrets: []
EOF
cat <<'EOF' > "$SCRATCH/stacks/myapp.yml"
services:
  api:
    image: nginx:latest
EOF
git -C "$SCRATCH" add -A
git -C "$SCRATCH" commit -m "initial manifest"
git -C "$SCRATCH" push origin main

mkdir -p /tmp/homestead-test/ssh
ssh-keygen -t ed25519 -N "" -f /tmp/homestead-test/ssh/id_ed25519 -q
chmod 600 /tmp/homestead-test/ssh/id_ed25519

cat <<EOF > /tmp/homestead-test/agent.yml
config_provider:
  type: git
  git:
    repo_url: $REMOTE
    branch: main
    local_path: /tmp/homestead-test/clone
    ssh_key_path: /tmp/homestead-test/ssh/id_ed25519
    poll_interval: 3s
secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com
state_store:
  type: postgres
health:
  bind_address: 127.0.0.1
  port: 19090
EOF

INFISICAL_CLIENT_ID=x INFISICAL_CLIENT_SECRET=y \
  POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:55432/homestead?sslmode=disable" \
  go run ./cmd/agent -config /tmp/homestead-test/agent.yml &
sleep 4
```

```bash
curl -s http://127.0.0.1:19090/status
```

Expected: `200` with `"state_store":{"reachable":true,...}` alongside `"config_provider":{"reachable":true,...}`.

```bash
# Push an invalid manifest and confirm a pipeline_events row appears.
sed -i '' 's#stacks/myapp.yml#stacks/does-not-exist.yml#' "$SCRATCH/manifest.yml" 2>/dev/null || \
  sed -i 's#stacks/myapp.yml#stacks/does-not-exist.yml#' "$SCRATCH/manifest.yml"
git -C "$SCRATCH" add -A
git -C "$SCRATCH" commit -m "break the manifest"
git -C "$SCRATCH" push origin main
sleep 4

docker exec homestead-smoke-pg psql -U postgres -d homestead -c \
  "SELECT event_type, deployment_id, message FROM pipeline_events WHERE event_type = 'manifest_validation_failed';"
```

Expected: at least one row, `deployment_id` is `NULL`, `message` contains `compose file "stacks/does-not-exist.yml" not found`.

```bash
# Kill the Postgres container and confirm /status reports it unreachable.
docker rm -f homestead-smoke-pg
sleep 2
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:19090/status
curl -s http://127.0.0.1:19090/status
```

Expected: `503`, with `"state_store":{"reachable":false,...}`. Confirm via `kill -0` that the agent process itself is still alive (a state store outage doesn't crash the agent, only degrades `/status`).

```bash
# Clean up.
kill %1 2>/dev/null
wait 2>/dev/null
rm -rf "$REMOTE" "$SCRATCH" /tmp/homestead-test
```

- [ ] **Step 4: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat: wire postgres state store into the agent startup sequence"
```

---

### Task 6: Full-Suite Verification and Documentation Pass

**Files:**
- Modify: none, unless gaps are found.

- [ ] **Step 1: Run the full test suite and linters**

Run: `go build ./... && go vet ./... && gofmt -l . && go mod tidy && go test ./... -v -race`
Expected: clean build, no vet issues, no unformatted files, `go mod tidy` makes no unexpected changes, all tests pass (Docker must be running for `internal/providers/state/postgres`'s tests).

- [ ] **Step 2: Confirm every exported identifier has a doc comment**

Review every file created or modified in this plan (`internal/providers/state/postgres/*.go`, `internal/providers/state/store.go`, `internal/health/*.go`, `cmd/agent/main.go`) and confirm every exported identifier (`Store`, `NewStore`, `RunMigrations`, `DependencyStatus`, `StateStoreStatus`, `StateStoreChecker`, and the updated `Handler`/`NewServer`) has a doc comment starting with its own name. Also grep for any remaining em-dash character or bare `// path/to/file.go` comment immediately preceding a `package` declaration. Fix any gaps found.

- [ ] **Step 3: Re-run the full acceptance criteria against a real Postgres container**

Perform the milestone's actual acceptance criteria on this machine (Docker is available here, so this doesn't need to wait for the real production host):

```bash
docker run -d --rm --name homestead-acceptance-pg \
  -e POSTGRES_PASSWORD=postgres -e POSTGRES_USER=postgres -e POSTGRES_DB=homestead \
  -p 127.0.0.1:55432:5432 postgres:16
```

Point a running agent's `POSTGRES_DSN` at it (reuse Task 5 Step 3's local-git-repo setup if the agent isn't already running), confirm via `psql` that `pipeline_events` gains rows as the agent polls and, if you push an invalid manifest, records a validation failure with a `NULL` `deployment_id`. Kill the Postgres container and confirm `/status` reports `state_store.reachable: false` with a `503`. This mirrors Task 5 Step 3 exactly; skip re-running it if Step 2 required no changes to `cmd/agent/main.go` or the postgres package.

- [ ] **Step 4: Commit any fixes**

```bash
git add -A
git commit -m "docs: add missing doc comments across Milestone 4 packages"
```

(Skip this commit if Step 2 found nothing to fix.)

---

## Milestone 4 Acceptance Criteria (from implementation-plan.md, verify manually on the real host)

- Manually run `docker run postgres:16` on the host with the schema's expected role/database, point `POSTGRES_DSN` at it, start the agent, and confirm via `psql` that `pipeline_events` gains rows as the agent polls and (if you push an invalid manifest) records validation failures.
- Kill the Postgres container and confirm `/status` reports `state_store.reachable: false` with a `503`.
