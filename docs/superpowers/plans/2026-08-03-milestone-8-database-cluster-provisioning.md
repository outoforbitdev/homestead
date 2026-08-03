# Milestone 8: Database Cluster Provisioning Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The agent provisions a database cluster (a single Postgres 16 container), every logical database declared on it, and every access-tier role and credential those databases grant, entirely from the cluster's own `database_clusters:` manifest entry, with no application stack able to consume any of it yet.

**Architecture:** A new `internal/database` package mirrors the shape of Milestone 7's `internal/deployment` package but for clusters: change detection over `database_clusters:`, a Postgres/16 compose template, a `docker exec`-based admin SQL executor (piping SQL over stdin, never as a CLI argument), and a retry-capable `ClusterOrchestrator` that reuses Milestone 6/7's existing `network.EnsureNetwork`, `deployment.StackDeploy`, and `deployment.WaitForHealthy` building blocks rather than reinventing them. A `ClusterDispatcher`, mirroring Milestone 7's `agent.Dispatcher`, adds a per-cluster lock and dispatches on every poll (not just when the manifest hash changes) with a per-cluster failure cooldown, applying the exact lesson Milestone 7's final review surfaced the hard way.

**Tech Stack:** Go stdlib (`os/exec`, `crypto/rand`, `encoding/hex`, `regexp`, `sync`, `time`) plus this project's existing `gopkg.in/yaml.v3`. No new third-party dependencies. The agent never connects to a cluster container over TCP or via the `pgx` driver, all admin SQL runs via `docker exec <container> psql`, SQL piped over stdin, matching the project's established "shell out to the real `docker` CLI" pattern and keeping cluster containers genuinely network-isolated (technical-design.md Section 13.2).

## Global Constraints

- Provisioning is driven **solely** by a cluster's own `database_clusters:` manifest entry, no scan of `stacks:` at any point in this milestone (technical-design.md Section 12.1).
- The administrative credential is generated once per cluster, written to Infisical under the `homestead-databases` project keyed by cluster name, and is never returned via a consumer's `GetSecrets()` call (Section 12.2).
- Every grantee (owner, and every `read_write`/`read_only` entry) gets its own dedicated role and credential, never one shared role per tier (Section 12.2).
- Provisioning happens once per `(cluster, database, grantee)` triple: redeploying an unchanged cluster entry must not regenerate credentials, recreate roles, or change any password (Section 12.2, this milestone's acceptance criteria).
- Per-cluster deployment lock, structurally identical to Milestone 7's per-stack lock (a `sync.Map` keyed by cluster name), a cluster's own provisioning cannot run concurrently with itself (Section 11.5).
- Change detection for `database_clusters:` covers `databases[]` and `access[]` content, not just whole-cluster add/remove (Section 11.2).
- Network creation only in this milestone: the agent creates `homestead_cluster_<name>` on first provisioning; attaching a consuming stack to it is Milestone 9's scope (Section 12.3), do not implement consumer attachment here.
- Generated passwords are hex-encoded random bytes (`encoding/hex` over `crypto/rand` output) specifically so they never need SQL-string escaping, no password-embedding code in this milestone should ever need to escape a quote character.
- Every SQL identifier this milestone builds (role names, database names) is derived from manifest-controlled input (cluster/database/stack/service names) and must pass a strict allowlist validator (`^[a-zA-Z0-9_-]+$`) before being used in any SQL string, the manifest schema does not yet enforce this at the config-repo level (confirmed: `internal/manifest/validate.go` checks only uniqueness, not character format), so this package is the last line of defense against SQL injection via a crafted manifest entry.
- No new third-party dependencies. Go module floor stays at `1.24.0`.

---

## File Structure

- `internal/database/identifiers.go`, create: identifier sanitization/validation, role-name and Infisical-key builders.
- `internal/database/identifiers_test.go`, create.
- `internal/database/password.go`, create: `GeneratePassword`.
- `internal/database/password_test.go`, create.
- `internal/database/sql.go`, create: SQL statement builders (owner/grantee creation, existence checks).
- `internal/database/sql_test.go`, create.
- `internal/database/template.go`, create: Postgres/16 compose YAML generation.
- `internal/database/template_test.go`, create.
- `internal/database/exec.go`, create: `FindClusterContainerID`, `RunAdminSQL` (the `docker exec` + stdin-piped `psql` wrapper).
- `internal/database/exec_test.go`, create.
- `internal/database/snapshot.go`, create: cluster-level change detection, mirroring `deployment.DetectChanges`'s shape.
- `internal/database/snapshot_test.go`, create.
- `internal/database/orchestrator.go`, create: `ClusterOrchestrator`, the full 7-step provisioning sequence.
- `internal/database/orchestrator_test.go`, create.
- `internal/database/dispatch.go`, create: `ClusterDispatcher`, per-cluster lock + dispatch-every-poll with failure cooldown.
- `internal/database/dispatch_test.go`, create.
- `cmd/agent/main.go`, modify: wire `ClusterOrchestrator`/`ClusterDispatcher` into the poll loop.
- `test/e2e/cluster_test.go`, create: real cluster provisioning e2e coverage.

---

### Task 1: Identifiers and Password Generation

**Files:**
- Create: `internal/database/identifiers.go`
- Test: `internal/database/identifiers_test.go`
- Create: `internal/database/password.go`
- Test: `internal/database/password_test.go`

**Interfaces:**
- Consumes: nothing from other tasks.
- Produces (used by Tasks 3-5):
  ```go
  package database

  // ValidateIdentifierComponent returns an error if s contains anything
  // outside [a-zA-Z0-9_-], since s will be used to build a SQL identifier
  // or Infisical key from manifest-controlled input.
  func ValidateIdentifierComponent(s string) error

  // OwnerRoleName returns the Postgres role name for a database's owner,
  // e.g. "myapp_owner".
  func OwnerRoleName(database string) (string, error)

  // GranteeRoleName returns the Postgres role name for one grantee of a
  // database, e.g. "myapp_analytics_reporting".
  func GranteeRoleName(database, stack, service string) (string, error)

  // AdminCredentialKey returns the Infisical secret key for a cluster's
  // administrative credential, e.g. "MYAPP_POSTGRES_ADMIN_URL".
  func AdminCredentialKey(cluster string) (string, error)

  // GranteeCredentialKey returns the Infisical secret key for one
  // grantee's credential, e.g.
  // "MYAPP_POSTGRES_MYAPP_ANALYTICS_REPORTING_URL".
  func GranteeCredentialKey(cluster, database, stack, service string) (string, error)

  // ClusterNetworkName returns the Docker network name for a cluster,
  // e.g. "homestead_cluster_myapp-postgres".
  func ClusterNetworkName(cluster string) string

  // GeneratePassword returns a cryptographically random, hex-encoded
  // password (64 hex characters from 32 random bytes) that never
  // requires SQL-string escaping.
  func GeneratePassword() (string, error)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/database/identifiers_test.go`:

```go
package database

import "testing"

func TestValidateIdentifierComponent_Valid(t *testing.T) {
	for _, s := range []string{"myapp", "myapp-postgres", "my_app", "Analytics123"} {
		if err := ValidateIdentifierComponent(s); err != nil {
			t.Errorf("ValidateIdentifierComponent(%q) returned unexpected error: %v", s, err)
		}
	}
}

func TestValidateIdentifierComponent_Invalid(t *testing.T) {
	for _, s := range []string{"myapp; DROP TABLE users;", "my app", "my'app", "", "myapp/service"} {
		if err := ValidateIdentifierComponent(s); err == nil {
			t.Errorf("ValidateIdentifierComponent(%q) returned nil error, want an error rejecting unsafe characters", s)
		}
	}
}

func TestOwnerRoleName(t *testing.T) {
	got, err := OwnerRoleName("myapp")
	if err != nil {
		t.Fatalf("OwnerRoleName() returned unexpected error: %v", err)
	}
	if got != "myapp_owner" {
		t.Errorf("OwnerRoleName(\"myapp\") = %q, want %q", got, "myapp_owner")
	}
}

func TestOwnerRoleName_RejectsUnsafeInput(t *testing.T) {
	if _, err := OwnerRoleName("myapp; --"); err == nil {
		t.Fatal("OwnerRoleName() returned nil error for unsafe input, want an error")
	}
}

func TestGranteeRoleName(t *testing.T) {
	got, err := GranteeRoleName("myapp", "analytics", "reporting")
	if err != nil {
		t.Fatalf("GranteeRoleName() returned unexpected error: %v", err)
	}
	if got != "myapp_analytics_reporting" {
		t.Errorf("GranteeRoleName(...) = %q, want %q", got, "myapp_analytics_reporting")
	}
}

func TestAdminCredentialKey(t *testing.T) {
	got, err := AdminCredentialKey("myapp-postgres")
	if err != nil {
		t.Fatalf("AdminCredentialKey() returned unexpected error: %v", err)
	}
	if got != "MYAPP_POSTGRES_ADMIN_URL" {
		t.Errorf("AdminCredentialKey(\"myapp-postgres\") = %q, want %q", got, "MYAPP_POSTGRES_ADMIN_URL")
	}
}

func TestGranteeCredentialKey(t *testing.T) {
	got, err := GranteeCredentialKey("myapp-postgres", "myapp", "analytics", "reporting")
	if err != nil {
		t.Fatalf("GranteeCredentialKey() returned unexpected error: %v", err)
	}
	want := "MYAPP_POSTGRES_MYAPP_ANALYTICS_REPORTING_URL"
	if got != want {
		t.Errorf("GranteeCredentialKey(...) = %q, want %q", got, want)
	}
}

func TestClusterNetworkName(t *testing.T) {
	got := ClusterNetworkName("myapp-postgres")
	if got != "homestead_cluster_myapp-postgres" {
		t.Errorf("ClusterNetworkName(\"myapp-postgres\") = %q, want %q", got, "homestead_cluster_myapp-postgres")
	}
}
```

Create `internal/database/password_test.go`:

```go
package database

import "testing"

func TestGeneratePassword_ReturnsHexEncoded64Chars(t *testing.T) {
	got, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword() returned unexpected error: %v", err)
	}
	if len(got) != 64 {
		t.Errorf("GeneratePassword() returned %d characters, want 64 (32 random bytes hex-encoded)", len(got))
	}
	for _, r := range got {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			t.Fatalf("GeneratePassword() returned a non-hex character %q, want only [0-9a-f] (no SQL-escaping-relevant characters)", r)
		}
	}
}

func TestGeneratePassword_ReturnsDistinctValues(t *testing.T) {
	a, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword() returned unexpected error: %v", err)
	}
	b, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword() (second call) returned unexpected error: %v", err)
	}
	if a == b {
		t.Error("GeneratePassword() returned the same value twice in a row, want cryptographically distinct passwords")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/database/... -v`
Expected: build FAILs (package/functions don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/identifiers.go`:

```go
// Package database implements database cluster provisioning
// (technical-design.md Section 12): change detection over
// database_clusters:, a Postgres/16 compose template, a docker-exec-based
// admin SQL executor, and the retry-capable ClusterOrchestrator that ties
// them together with Milestone 6/7's existing network/deployment
// building blocks.
package database

import (
	"fmt"
	"regexp"
	"strings"
)

var identifierPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// ValidateIdentifierComponent returns an error if s contains anything
// outside [a-zA-Z0-9_-]. Cluster, database, stack, and service names all
// originate from the git-controlled manifest, which does not yet enforce
// this format itself (internal/manifest/validate.go only checks
// uniqueness), so this is the last line of defense before s is used to
// build a SQL identifier or an Infisical secret key.
func ValidateIdentifierComponent(s string) error {
	if s == "" || !identifierPattern.MatchString(s) {
		return fmt.Errorf("identifier component %q contains characters outside [a-zA-Z0-9_-], refusing to use it in SQL or a secret key", s)
	}
	return nil
}

func sqlSafeName(s string) string {
	return strings.ReplaceAll(s, "-", "_")
}

// OwnerRoleName returns the Postgres role name for a database's owner.
func OwnerRoleName(database string) (string, error) {
	if err := ValidateIdentifierComponent(database); err != nil {
		return "", err
	}
	return sqlSafeName(database) + "_owner", nil
}

// GranteeRoleName returns the Postgres role name for one grantee of a
// database.
func GranteeRoleName(database, stack, service string) (string, error) {
	for _, s := range []string{database, stack, service} {
		if err := ValidateIdentifierComponent(s); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s_%s_%s", sqlSafeName(database), sqlSafeName(stack), sqlSafeName(service)), nil
}

// AdminCredentialKey returns the Infisical secret key for a cluster's
// administrative credential (technical-design.md Section 12.2).
func AdminCredentialKey(cluster string) (string, error) {
	if err := ValidateIdentifierComponent(cluster); err != nil {
		return "", err
	}
	return strings.ToUpper(sqlSafeName(cluster)) + "_ADMIN_URL", nil
}

// GranteeCredentialKey returns the Infisical secret key for one grantee's
// credential, keyed by cluster, database, and grantee (Section 12.2).
func GranteeCredentialKey(cluster, database, stack, service string) (string, error) {
	for _, s := range []string{cluster, database, stack, service} {
		if err := ValidateIdentifierComponent(s); err != nil {
			return "", err
		}
	}
	return strings.ToUpper(fmt.Sprintf("%s_%s_%s_%s_URL", sqlSafeName(cluster), sqlSafeName(database), sqlSafeName(stack), sqlSafeName(service))), nil
}

// ClusterNetworkName returns the Docker network name for a cluster
// (technical-design.md Section 12.3). Unlike the other builders in this
// file, this does not validate cluster (network.EnsureNetwork, which
// consumes this name, will itself reject a malformed Docker network name
// via the daemon), since a Docker network name is not a SQL identifier
// and has its own, separately-enforced naming rules.
func ClusterNetworkName(cluster string) string {
	return "homestead_cluster_" + cluster
}
```

Create `internal/database/password.go`:

```go
package database

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// GeneratePassword returns a cryptographically random, hex-encoded
// password. Hex encoding is deliberate: the resulting string contains
// only [0-9a-f], so it never requires SQL-string escaping when embedded
// directly into a generated CREATE ROLE statement.
func GeneratePassword() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating password: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/database/... -v`
Expected: PASS for every test in the package.

- [ ] **Step 5: Commit**

```bash
git add internal/database/identifiers.go internal/database/identifiers_test.go internal/database/password.go internal/database/password_test.go
git commit -m "feat(database): add identifier validation and password generation"
```

---

### Task 2: SQL Statement Builders

**Files:**
- Create: `internal/database/sql.go`
- Test: `internal/database/sql_test.go`

**Interfaces:**
- Consumes: Task 1's `OwnerRoleName`, `GranteeRoleName`, `ValidateIdentifierComponent`.
- Produces (used by Task 5's orchestrator):
  ```go
  package database

  // RoleExistsSQL returns a query whose single-row, single-column output
  // is "1" if role exists, or empty output if it does not.
  func RoleExistsSQL(role string) string

  // DatabaseExistsSQL returns a query whose single-row, single-column
  // output is "1" if database exists, or empty output if it does not.
  func DatabaseExistsSQL(database string) string

  // CreateOwnerSQL returns the SQL that creates database's owner role and
  // the database itself, owned by that role (technical-design.md Section
  // 12.2 step 1). ownerRole and password must already be validated/safe
  // (ownerRole via OwnerRoleName, password via GeneratePassword).
  func CreateOwnerSQL(database, ownerRole, password string) string

  // CreateGranteeSQL returns the SQL that creates one grantee role for
  // database with the given access tier's grants (Section 12.2 step 2).
  // tier must be "read_write" or "read_only". role, ownerRole, and
  // password must already be validated/safe.
  func CreateGranteeSQL(tier, database, role, ownerRole, password string) (string, error)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/database/sql_test.go`:

```go
package database

import (
	"strings"
	"testing"
)

func TestRoleExistsSQL_ContainsRoleName(t *testing.T) {
	got := RoleExistsSQL("myapp_owner")
	if !strings.Contains(got, "myapp_owner") {
		t.Errorf("RoleExistsSQL() = %q, want it to reference the role name", got)
	}
	if !strings.Contains(got, "pg_roles") {
		t.Errorf("RoleExistsSQL() = %q, want it to query pg_roles", got)
	}
}

func TestDatabaseExistsSQL_ContainsDatabaseName(t *testing.T) {
	got := DatabaseExistsSQL("myapp")
	if !strings.Contains(got, "myapp") {
		t.Errorf("DatabaseExistsSQL() = %q, want it to reference the database name", got)
	}
	if !strings.Contains(got, "pg_database") {
		t.Errorf("DatabaseExistsSQL() = %q, want it to query pg_database", got)
	}
}

func TestCreateOwnerSQL_ContainsRoleDatabaseAndPassword(t *testing.T) {
	got := CreateOwnerSQL("myapp", "myapp_owner", "abc123")
	if !strings.Contains(got, "CREATE ROLE myapp_owner") {
		t.Errorf("CreateOwnerSQL() = %q, want it to create the owner role", got)
	}
	if !strings.Contains(got, "abc123") {
		t.Errorf("CreateOwnerSQL() = %q, want it to set the given password", got)
	}
	if !strings.Contains(got, "CREATE DATABASE myapp OWNER myapp_owner") {
		t.Errorf("CreateOwnerSQL() = %q, want it to create the database owned by the role", got)
	}
}

func TestCreateGranteeSQL_ReadWrite(t *testing.T) {
	got, err := CreateGranteeSQL("read_write", "myapp", "myapp_analytics_reporting", "myapp_owner", "xyz789")
	if err != nil {
		t.Fatalf("CreateGranteeSQL() returned unexpected error: %v", err)
	}
	for _, want := range []string{
		"CREATE ROLE myapp_analytics_reporting",
		"xyz789",
		"GRANT CONNECT ON DATABASE myapp TO myapp_analytics_reporting",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO myapp_analytics_reporting",
		"ALTER DEFAULT PRIVILEGES FOR ROLE myapp_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO myapp_analytics_reporting",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("CreateGranteeSQL(read_write) = %q, want it to contain %q", got, want)
		}
	}
}

func TestCreateGranteeSQL_ReadOnly(t *testing.T) {
	got, err := CreateGranteeSQL("read_only", "myapp", "myapp_monitoring_grafana", "myapp_owner", "def456")
	if err != nil {
		t.Fatalf("CreateGranteeSQL() returned unexpected error: %v", err)
	}
	if !strings.Contains(got, "GRANT SELECT ON ALL TABLES IN SCHEMA public TO myapp_monitoring_grafana") {
		t.Errorf("CreateGranteeSQL(read_only) = %q, want SELECT-only grants", got)
	}
	if strings.Contains(got, "INSERT") || strings.Contains(got, "UPDATE") || strings.Contains(got, "DELETE") {
		t.Errorf("CreateGranteeSQL(read_only) = %q, want no write grants", got)
	}
}

func TestCreateGranteeSQL_UnknownTierReturnsError(t *testing.T) {
	_, err := CreateGranteeSQL("owner", "myapp", "myapp_owner", "myapp_owner", "abc123")
	if err == nil {
		t.Fatal("CreateGranteeSQL(\"owner\") returned nil error, want an error naming an unsupported tier (owner is handled by CreateOwnerSQL, not this function)")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/database/... -run TestRoleExistsSQL -v`
Expected: build FAILs (functions don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/sql.go`:

```go
package database

import "fmt"

// RoleExistsSQL returns a query whose output (via psql -tAc) is "1" if
// role exists, or empty if it does not. role must already be
// validated/safe (e.g. via OwnerRoleName or GranteeRoleName).
func RoleExistsSQL(role string) string {
	return fmt.Sprintf("SELECT 1 FROM pg_roles WHERE rolname = '%s';", role)
}

// DatabaseExistsSQL returns a query whose output (via psql -tAc) is "1"
// if database exists, or empty if it does not. database must already be
// validated/safe (e.g. via ValidateIdentifierComponent).
func DatabaseExistsSQL(database string) string {
	return fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname = '%s';", database)
}

// CreateOwnerSQL returns the SQL that creates database's owner role and
// the database itself, owned by that role (technical-design.md Section
// 12.2 step 1). All three arguments must already be validated/safe.
func CreateOwnerSQL(database, ownerRole, password string) string {
	return fmt.Sprintf(
		"CREATE ROLE %s WITH PASSWORD '%s' LOGIN;\nCREATE DATABASE %s OWNER %s;\n",
		ownerRole, password, database, ownerRole,
	)
}

// CreateGranteeSQL returns the SQL that creates one grantee role for
// database with the given access tier's grants (Section 12.2 step 2).
// tier must be "read_write" or "read_only". All string arguments must
// already be validated/safe.
func CreateGranteeSQL(tier, database, role, ownerRole, password string) (string, error) {
	var privileges string
	switch tier {
	case "read_write":
		privileges = "SELECT, INSERT, UPDATE, DELETE"
	case "read_only":
		privileges = "SELECT"
	default:
		return "", fmt.Errorf("database: unsupported access tier %q (owner is handled by CreateOwnerSQL, not CreateGranteeSQL)", tier)
	}
	return fmt.Sprintf(
		"CREATE ROLE %s WITH PASSWORD '%s' LOGIN;\n"+
			"GRANT CONNECT ON DATABASE %s TO %s;\n"+
			"GRANT USAGE ON SCHEMA public TO %s;\n"+
			"GRANT %s ON ALL TABLES IN SCHEMA public TO %s;\n"+
			"ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT %s ON TABLES TO %s;\n",
		role, password,
		database, role,
		role,
		privileges, role,
		ownerRole, privileges, role,
	), nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/database/... -v`
Expected: PASS for every test in the package so far.

- [ ] **Step 5: Commit**

```bash
git add internal/database/sql.go internal/database/sql_test.go
git commit -m "feat(database): add SQL statement builders for role/database provisioning"
```

---

### Task 3: Postgres Compose Template

**Files:**
- Create: `internal/database/template.go`
- Test: `internal/database/template_test.go`

**Interfaces:**
- Consumes: Task 1's `ClusterNetworkName`.
- Produces (used by Task 5's orchestrator):
  ```go
  package database

  // ComposeYAML returns a single-service Docker Compose spec for a
  // Postgres 16 cluster container, using ${POSTGRES_PASSWORD} for
  // interpolation from the deploy subprocess's environment (never
  // embedded literally in the generated file), attached to the cluster's
  // dedicated external network (technical-design.md Section 12.1, 12.3).
  // clusterName must already be validated/safe.
  func ComposeYAML(clusterName string) string
  ```

- [ ] **Step 1: Write the failing test**

Create `internal/database/template_test.go`:

```go
package database

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestComposeYAML_IsValidYAMLWithExpectedShape(t *testing.T) {
	got := ComposeYAML("myapp-postgres")

	var parsed map[string]interface{}
	if err := yaml.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("ComposeYAML() did not produce valid YAML: %v\n%s", err, got)
	}

	if !strings.Contains(got, "image: postgres:16") {
		t.Errorf("ComposeYAML() = %q, want the postgres:16 image", got)
	}
	if !strings.Contains(got, "POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}") {
		t.Errorf("ComposeYAML() = %q, want POSTGRES_PASSWORD interpolated from the environment, not embedded literally", got)
	}
	if !strings.Contains(got, "homestead_cluster_myapp-postgres") {
		t.Errorf("ComposeYAML() = %q, want it to attach to the cluster's dedicated network", got)
	}
	if !strings.Contains(got, "external: true") {
		t.Errorf("ComposeYAML() = %q, want the network declared external (created separately by network.EnsureNetwork, not by this compose file)", got)
	}
	if !strings.Contains(got, "healthcheck") || !strings.Contains(got, "pg_isready") {
		t.Errorf("ComposeYAML() = %q, want a pg_isready healthcheck", got)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/database/... -run TestComposeYAML -v`
Expected: build FAILs (`ComposeYAML` doesn't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/template.go`:

```go
package database

import "fmt"

// ComposeYAML returns a single-service Docker Compose spec for a
// Postgres 16 cluster container (technical-design.md Section 12.1's
// built-in template, the only supported engine/version combination in
// Phase 1). POSTGRES_PASSWORD is interpolated from the deploy
// subprocess's environment via ${POSTGRES_PASSWORD}, never embedded
// literally in this generated file, matching this project's "secrets
// injected via subprocess environment only" pattern. The named volume is
// created once by the first "docker stack deploy" and persists across
// every subsequent redeploy of the same stack, since Swarm never removes
// a stack's volumes on update, only on "docker stack rm" (an explicit,
// separate operation, not implemented until a later milestone's cluster
// removal work, technical-design.md Section 12.4). clusterName must
// already be validated/safe (see ValidateIdentifierComponent).
func ComposeYAML(clusterName string) string {
	network := ClusterNetworkName(clusterName)
	return fmt.Sprintf(`services:
  %s:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
    volumes:
      - %s_data:/var/lib/postgresql/data
    networks:
      - %s
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 5s
      timeout: 5s
      retries: 5
    deploy:
      replicas: 1

networks:
  %s:
    external: true

volumes:
  %s_data:
`, clusterName, clusterName, network, network, clusterName)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/database/... -v`
Expected: PASS for every test in the package so far.

- [ ] **Step 5: Commit**

```bash
git add internal/database/template.go internal/database/template_test.go
git commit -m "feat(database): add Postgres 16 compose template"
```

---

### Task 4: Admin SQL Executor

**Files:**
- Create: `internal/database/exec.go`
- Test: `internal/database/exec_test.go`

**Interfaces:**
- Consumes: nothing from other tasks (this task's tests need Docker Swarm active, matching the `skipUnlessSwarmActive` pattern already established in `internal/network`/`internal/deployment`).
- Produces (used by Task 5's orchestrator):
  ```go
  package database

  // FindClusterContainerID returns the container ID of clusterName's
  // running single-replica cluster container, deployed as a Swarm
  // service named "<clusterName>_<clusterName>" (technical-design.md
  // Section 12.1's single-service-stack model, where the stack name and
  // its one service name are the same).
  func FindClusterContainerID(ctx context.Context, clusterName string) (string, error)

  // RunAdminSQL runs sql against containerID via "docker exec -i
  // <containerID> psql -U postgres -v ON_ERROR_STOP=1", piping sql over
  // the subprocess's stdin (never as a CLI argument, so a password never
  // appears in a host process listing), with adminPassword set as
  // PGPASSWORD on the exec subprocess's environment only. Returns psql's
  // captured stdout (used by the orchestrator's existence checks).
  func RunAdminSQL(ctx context.Context, containerID, adminPassword, sql string) (string, error)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/database/exec_test.go`:

```go
package database

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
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

// deployTestCluster deploys a real postgres:16 stack named clusterName
// (single service, same name as the stack, matching this package's
// single-service-stack convention) directly via docker CLI calls (not
// through this package's own ComposeYAML/orchestrator, to keep this
// test focused on exec.go alone), waits for it to become healthy, and
// registers cleanup.
func deployTestCluster(t *testing.T, clusterName, password string) {
	t.Helper()
	dir := t.TempDir()
	composePath := dir + "/compose.yml"
	content := fmt.Sprintf("services:\n  %s:\n    image: postgres:16\n    environment:\n      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}\n    healthcheck:\n      test: [\"CMD-SHELL\", \"pg_isready -U postgres\"]\n      interval: 5s\n      timeout: 5s\n      retries: 5\n    deploy:\n      replicas: 1\n", clusterName)
	if err := os.WriteFile(composePath, []byte(content), 0o644); err != nil {
		t.Fatalf("writing test compose file: %v", err)
	}
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", clusterName).Run() })

	cmd := exec.Command("docker", "stack", "deploy", "--compose-file", composePath, clusterName)
	cmd.Env = append(os.Environ(), "POSTGRES_PASSWORD="+password)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("deploying test cluster: %v: %s", err, out)
	}

	deadline := time.Now().Add(60 * time.Second)
	for {
		out, _ := exec.Command("docker", "stack", "services", clusterName, "--format", "{{.Replicas}}").Output()
		if strings.TrimSpace(string(out)) == "1/1" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("test cluster %s did not become healthy within 60s", clusterName)
		}
		time.Sleep(2 * time.Second)
	}
}

func TestFindClusterContainerID_ReturnsRunningContainer(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("homestead-db-test-%d", time.Now().UnixNano())
	deployTestCluster(t, clusterName, "testpassword123")

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}
	if id == "" {
		t.Fatal("FindClusterContainerID() returned an empty container ID")
	}

	if err := exec.Command("docker", "inspect", id).Run(); err != nil {
		t.Errorf("docker inspect %s failed, want a valid container ID: %v", id, err)
	}
}

func TestRunAdminSQL_ExecutesQueryAndReturnsOutput(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("homestead-db-test-%d", time.Now().UnixNano())
	password := "testpassword456"
	deployTestCluster(t, clusterName, password)

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}

	output, err := RunAdminSQL(context.Background(), id, password, "SELECT 1;")
	if err != nil {
		t.Fatalf("RunAdminSQL() returned unexpected error: %v", err)
	}
	if !strings.Contains(output, "1") {
		t.Errorf("RunAdminSQL(\"SELECT 1;\") output = %q, want it to contain \"1\"", output)
	}
}

func TestRunAdminSQL_InvalidSQLReturnsError(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := fmt.Sprintf("homestead-db-test-%d", time.Now().UnixNano())
	password := "testpassword789"
	deployTestCluster(t, clusterName, password)

	id, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}

	_, err = RunAdminSQL(context.Background(), id, password, "THIS IS NOT VALID SQL;")
	if err == nil {
		t.Fatal("RunAdminSQL() returned nil error for invalid SQL, want an error (ON_ERROR_STOP=1 should make psql fail loudly)")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/database/... -run TestFindClusterContainerID -v -timeout 3m`
Expected: build FAILs (`FindClusterContainerID`, `RunAdminSQL` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/exec.go`:

```go
package database

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// FindClusterContainerID returns the container ID of clusterName's
// running cluster container. Cluster stacks are single-service, with the
// service name equal to the stack name (this package's convention,
// matching ComposeYAML), so the Swarm-qualified service name is
// "<clusterName>_<clusterName>".
func FindClusterContainerID(ctx context.Context, clusterName string) (string, error) {
	qualified := clusterName + "_" + clusterName
	cmd := exec.CommandContext(ctx, "docker", "ps", "-q", "--filter", "name="+qualified)
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("finding container for cluster %s: %w: %s", clusterName, err, exitErr.Stderr)
		}
		return "", fmt.Errorf("finding container for cluster %s: %w", clusterName, err)
	}
	ids := strings.Fields(strings.TrimSpace(string(output)))
	if len(ids) == 0 {
		return "", fmt.Errorf("no running container found for cluster %s (service %s)", clusterName, qualified)
	}
	return ids[0], nil
}

// RunAdminSQL runs sql against containerID by piping it over stdin to
// "docker exec -i <containerID> psql -U postgres -v ON_ERROR_STOP=1",
// with adminPassword set as PGPASSWORD on the subprocess's environment
// only. Passing sql over stdin rather than as a CLI argument means a
// generated password embedded in sql never appears in a host process
// listing (technical-design.md Section 15.4's "subprocess environment
// only, never logged" pattern, extended here to "never in argv" too).
// Uses "-tA" (tuples only, unaligned) so a single-value query's output
// (used by the orchestrator's existence checks) is trivial to parse.
func RunAdminSQL(ctx context.Context, containerID, adminPassword, sql string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", containerID, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-tA")
	cmd.Env = []string{"PGPASSWORD=" + adminPassword}
	cmd.Stdin = strings.NewReader(sql)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("running admin SQL in container %s: %w: %s", containerID, err, stderr.String())
	}
	return stdout.String(), nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/database/... -v -timeout 3m`
Expected: PASS for every test in the package (this involves real Docker Swarm stack deploys, budget real time).

- [ ] **Step 5: Commit**

```bash
git add internal/database/exec.go internal/database/exec_test.go
git commit -m "feat(database): add docker exec + psql admin SQL executor"
```

---

### Task 5: Cluster Change Detection

**Files:**
- Create: `internal/database/snapshot.go`
- Test: `internal/database/snapshot_test.go`

**Interfaces:**
- Consumes: `github.com/outoforbitdev/homestead/internal/manifest.Manifest`, `.DatabaseCluster{Name, Engine, Version string, Databases []Database, Backup Backup}`, `.Database{Name string, Access []AccessTier}`, `.AccessTier{Tier string, Grants []string}` (existing types, read `internal/manifest/manifest.go` directly to confirm exact field names).
- Produces (used by Task 7's dispatcher):
  ```go
  package database

  // ClusterSnapshot captures everything change detection needs to
  // compare one cluster's databases[]/access[] content between polls.
  // Engine/version changes are explicitly out of scope (technical-design.md
  // Section 19, Open Question 2) and are not compared here.
  type ClusterSnapshot struct {
      ContentHash string
  }

  // DetectClusterChanges returns the names of clusters in m whose
  // databases[]/access[] content differs from prevSnapshots (an absent
  // entry means "never provisioned"), and the freshly computed snapshot
  // for every cluster in m regardless of whether anything changed. The
  // caller decides when to adopt newSnapshots[clusterName] as the new
  // baseline, only once that cluster's provisioning actually succeeds.
  func DetectClusterChanges(m *manifest.Manifest, prevSnapshots map[string]ClusterSnapshot) (changedClusters []string, newSnapshots map[string]ClusterSnapshot)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/database/snapshot_test.go`:

```go
package database

import (
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

func sampleCluster(name string, grants ...string) manifest.DatabaseCluster {
	return manifest.DatabaseCluster{
		Name:    name,
		Engine:  "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{
				Name: "myapp",
				Access: []manifest.AccessTier{
					{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: manifest.AccessTierReadOnly, Grants: grants},
				},
			},
		},
	}
}

func TestDetectClusterChanges_NewClusterIsChanged(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}

	changed, newSnapshots := DetectClusterChanges(m, map[string]ClusterSnapshot{})
	if len(changed) != 1 || changed[0] != "myapp-postgres" {
		t.Errorf("changed = %v, want [\"myapp-postgres\"]", changed)
	}
	if _, ok := newSnapshots["myapp-postgres"]; !ok {
		t.Fatal("newSnapshots has no entry for \"myapp-postgres\"")
	}
}

func TestDetectClusterChanges_UnchangedClusterReportsNoChanges(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}

	_, first := DetectClusterChanges(m, map[string]ClusterSnapshot{})
	changed, _ := DetectClusterChanges(m, first)
	if len(changed) != 0 {
		t.Errorf("changed = %v, want empty (nothing changed since the snapshot was taken)", changed)
	}
}

func TestDetectClusterChanges_NewGrantIsDetected(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}
	_, prev := DetectClusterChanges(m, map[string]ClusterSnapshot{})

	m.DatabaseClusters[0].Databases[0].Access[1].Grants = []string{"analytics/reporting", "monitoring/grafana"}
	changed, _ := DetectClusterChanges(m, prev)
	if len(changed) != 1 || changed[0] != "myapp-postgres" {
		t.Errorf("changed = %v, want [\"myapp-postgres\"] after adding a new grant", changed)
	}
}

func TestDetectClusterChanges_NewDatabaseIsDetected(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}
	_, prev := DetectClusterChanges(m, map[string]ClusterSnapshot{})

	m.DatabaseClusters[0].Databases = append(m.DatabaseClusters[0].Databases, manifest.Database{
		Name:   "second",
		Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}},
	})
	changed, _ := DetectClusterChanges(m, prev)
	if len(changed) != 1 || changed[0] != "myapp-postgres" {
		t.Errorf("changed = %v, want [\"myapp-postgres\"] after adding a new logical database", changed)
	}
}

func TestDetectClusterChanges_UnrelatedClusterUnaffected(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{
		sampleCluster("cluster-a", "analytics/reporting"),
		sampleCluster("cluster-b", "monitoring/grafana"),
	}}
	_, prev := DetectClusterChanges(m, map[string]ClusterSnapshot{})

	m.DatabaseClusters[0].Databases[0].Access[1].Grants = []string{"analytics/reporting", "extra/service"}
	changed, _ := DetectClusterChanges(m, prev)
	if len(changed) != 1 || changed[0] != "cluster-a" {
		t.Errorf("changed = %v, want exactly [\"cluster-a\"] (cluster-b's content is unchanged)", changed)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/database/... -run TestDetectClusterChanges -v`
Expected: build FAILs (`ClusterSnapshot`, `DetectClusterChanges` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/snapshot.go`:

```go
package database

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// ClusterSnapshot captures everything change detection needs to compare
// one cluster's databases[]/access[] content between polls. Engine and
// version changes are out of scope for Phase 1 (technical-design.md
// Section 19, Open Question 2) and are not compared here.
type ClusterSnapshot struct {
	ContentHash string
}

// DetectClusterChanges returns the names of clusters in m whose
// databases[]/access[] content differs from prevSnapshots, and the
// freshly computed snapshot for every cluster in m regardless of whether
// anything changed (technical-design.md Section 11.2, extended to
// database_clusters:).
func DetectClusterChanges(m *manifest.Manifest, prevSnapshots map[string]ClusterSnapshot) ([]string, map[string]ClusterSnapshot) {
	var changed []string
	newSnapshots := make(map[string]ClusterSnapshot, len(m.DatabaseClusters))

	for _, cluster := range m.DatabaseClusters {
		hash := clusterContentHash(cluster)
		prev, had := prevSnapshots[cluster.Name]
		if !had || prev.ContentHash != hash {
			changed = append(changed, cluster.Name)
		}
		newSnapshots[cluster.Name] = ClusterSnapshot{ContentHash: hash}
	}

	return changed, newSnapshots
}

// clusterContentHash returns a deterministic hash of a cluster's
// databases[]/access[] content, independent of map/slice ordering
// quirks a YAML re-parse might introduce (grants within a tier are
// sorted before hashing, since their order carries no meaning).
func clusterContentHash(cluster manifest.DatabaseCluster) string {
	h := sha256.New()
	for _, db := range cluster.Databases {
		fmt.Fprintf(h, "db:%s\n", db.Name)
		for _, tier := range db.Access {
			grants := append([]string(nil), tier.Grants...)
			sort.Strings(grants)
			fmt.Fprintf(h, "tier:%s\n", tier.Tier)
			for _, g := range grants {
				fmt.Fprintf(h, "grant:%s\n", g)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/database/... -v`
Expected: PASS for every test in the package.

- [ ] **Step 5: Commit**

```bash
git add internal/database/snapshot.go internal/database/snapshot_test.go
git commit -m "feat(database): add cluster-level change detection"
```

---

### Task 6: Cluster Orchestrator (7-Step Provisioning Sequence)

**Files:**
- Create: `internal/database/orchestrator.go`
- Test: `internal/database/orchestrator_test.go`

**Interfaces:**
- Consumes: Task 1's `OwnerRoleName`, `GranteeRoleName`, `AdminCredentialKey`, `GranteeCredentialKey`, `ClusterNetworkName`, `GeneratePassword`; Task 2's `RoleExistsSQL`, `DatabaseExistsSQL`, `CreateOwnerSQL`, `CreateGranteeSQL`; Task 3's `ComposeYAML`; Task 4's `FindClusterContainerID`, `RunAdminSQL`; `github.com/outoforbitdev/homestead/internal/network.EnsureNetwork(ctx, name string) error` (Milestone 6); `github.com/outoforbitdev/homestead/internal/deployment.StackDeploy(ctx, stackName, composePath string, env []string) error` and `.WaitForHealthy(ctx, stackName string, serviceNames []string, timeout time.Duration) error` (Milestone 7); `github.com/outoforbitdev/homestead/internal/providers/state.StateStore` (existing interface, same as Milestone 7's orchestrator uses); `github.com/outoforbitdev/homestead/internal/providers/secret.SecretProvider` (existing interface: `GetSecrets`, `SetSecret(ctx, projectRef, key, value string) error`); `github.com/outoforbitdev/homestead/internal/manifest.DatabaseCluster`, `.Database`, `.AccessTier`, `.AccessTierOwner/ReadWrite/ReadOnly` constants.
- Produces (used by Task 7's dispatcher):
  ```go
  package database

  const SecretsProjectRef = "homestead-databases"

  // ClusterOrchestrator runs the 7-step cluster provisioning sequence
  // (technical-design.md Section 12.1, steps limited to this milestone's
  // scope: no consumer network attachment, no backup, no removal).
  type ClusterOrchestrator struct {
      StateStore        state.StateStore
      SecretProvider     secret.SecretProvider
      MaxRetries         int
      RetryBaseInterval  time.Duration
      HealthTimeout      time.Duration
  }

  // ProvisionCluster runs the sequence for cluster. Retries the whole
  // sequence up to MaxRetries additional times with exponential backoff
  // (RetryBaseInterval, 2x, 4x) on failure, identical in shape to
  // deployment.Orchestrator.DeployStack's retry loop.
  func (o *ClusterOrchestrator) ProvisionCluster(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/database/orchestrator_test.go`. This uses the same hand-rolled fake `state.StateStore`/`secret.SecretProvider` pattern already established in `internal/deployment/orchestrator_test.go` (read that file directly for the exact fake shapes to reuse the same style), plus real Docker Swarm for the actual provisioning:

```go
package database

import (
	"context"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

type fakeClusterStateStore struct {
	mu          sync.Mutex
	deployments []state.Deployment
	updates     map[string]state.DeploymentStatus
	serviceStates []state.ServiceState
	nextID      int
}

func newFakeClusterStateStore() *fakeClusterStateStore {
	return &fakeClusterStateStore{updates: make(map[string]state.DeploymentStatus)}
}

func (f *fakeClusterStateStore) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "cluster-dep-" + string(rune('a'+f.nextID))
	f.deployments = append(f.deployments, d)
	return id, nil
}

func (f *fakeClusterStateStore) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates[id] = status
	return nil
}

func (f *fakeClusterStateStore) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error {
	return nil
}

func (f *fakeClusterStateStore) RecordBackup(ctx context.Context, b state.BackupRecord) error { return nil }

func (f *fakeClusterStateStore) UpdateServiceState(ctx context.Context, s state.ServiceState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serviceStates = append(f.serviceStates, s)
	return nil
}

type fakeClusterSecretProvider struct {
	mu      sync.Mutex
	secrets map[string]string
}

func newFakeClusterSecretProvider() *fakeClusterSecretProvider {
	return &fakeClusterSecretProvider{secrets: make(map[string]string)}
}

func (f *fakeClusterSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok := f.secrets[k]
		if !ok {
			return nil, &missingSecretError{key: k}
		}
		result[k] = v
	}
	return result, nil
}

func (f *fakeClusterSecretProvider) SetSecret(ctx context.Context, projectRef, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[key] = value
	return nil
}

type missingSecretError struct{ key string }

func (e *missingSecretError) Error() string { return "secret not found: " + e.key }

func TestClusterOrchestrator_ProvisionCluster_CreatesDatabaseAndRoles(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := "homestead-db-orch-test"
	exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	exec.Command("docker", "stack", "rm", clusterName).Run()
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	})

	fakeStore := newFakeClusterStateStore()
	fakeSecrets := newFakeClusterSecretProvider()
	o := &ClusterOrchestrator{
		StateStore:        fakeStore,
		SecretProvider:    fakeSecrets,
		MaxRetries:        1,
		RetryBaseInterval: time.Second,
		HealthTimeout:     90 * time.Second,
	}

	cluster := manifest.DatabaseCluster{
		Name:    clusterName,
		Engine:  "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{
				Name: "myapp",
				Access: []manifest.AccessTier{
					{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: manifest.AccessTierReadOnly, Grants: []string{"analytics/reporting"}},
				},
			},
		},
	}

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("ProvisionCluster() returned unexpected error: %v", err)
	}

	adminKey, _ := AdminCredentialKey(clusterName)
	fakeSecrets.mu.Lock()
	adminPassword, ok := fakeSecrets.secrets[adminKey]
	fakeSecrets.mu.Unlock()
	if !ok {
		t.Fatalf("admin credential %q was not written to Infisical", adminKey)
	}

	ownerKey, _ := GranteeCredentialKey(clusterName, "myapp", "myapp", "api")
	fakeSecrets.mu.Lock()
	_, ok = fakeSecrets.secrets[ownerKey]
	fakeSecrets.mu.Unlock()
	if !ok {
		t.Errorf("owner credential %q was not written to Infisical", ownerKey)
	}

	readOnlyKey, _ := GranteeCredentialKey(clusterName, "myapp", "analytics", "reporting")
	fakeSecrets.mu.Lock()
	_, ok = fakeSecrets.secrets[readOnlyKey]
	fakeSecrets.mu.Unlock()
	if !ok {
		t.Errorf("read-only grantee credential %q was not written to Infisical", readOnlyKey)
	}

	containerID, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}
	output, err := RunAdminSQL(context.Background(), containerID, adminPassword, DatabaseExistsSQL("myapp"))
	if err != nil {
		t.Fatalf("RunAdminSQL() returned unexpected error: %v", err)
	}
	if output == "" {
		t.Error("logical database \"myapp\" does not exist after ProvisionCluster()")
	}
}

func TestClusterOrchestrator_ProvisionCluster_RedeployDoesNotRegenerateCredentials(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := "homestead-db-orch-idempotent-test"
	exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	exec.Command("docker", "stack", "rm", clusterName).Run()
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	})

	fakeStore := newFakeClusterStateStore()
	fakeSecrets := newFakeClusterSecretProvider()
	o := &ClusterOrchestrator{
		StateStore:        fakeStore,
		SecretProvider:    fakeSecrets,
		MaxRetries:        1,
		RetryBaseInterval: time.Second,
		HealthTimeout:     90 * time.Second,
	}

	cluster := manifest.DatabaseCluster{
		Name:   clusterName,
		Engine: "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{Name: "myapp", Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}}},
		},
	}

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("first ProvisionCluster() returned unexpected error: %v", err)
	}

	ownerKey, _ := GranteeCredentialKey(clusterName, "myapp", "myapp", "api")
	fakeSecrets.mu.Lock()
	firstPassword := fakeSecrets.secrets[ownerKey]
	fakeSecrets.mu.Unlock()

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("second ProvisionCluster() (redeploy, unchanged) returned unexpected error: %v", err)
	}

	fakeSecrets.mu.Lock()
	secondPassword := fakeSecrets.secrets[ownerKey]
	fakeSecrets.mu.Unlock()

	if firstPassword != secondPassword {
		t.Error("redeploying an unchanged cluster regenerated the owner's credential, want it unchanged")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/database/... -run TestClusterOrchestrator -v -timeout 3m`
Expected: build FAILs (`ClusterOrchestrator`, `ProvisionCluster` don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/orchestrator.go`:

```go
package database

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/outoforbitdev/homestead/internal/deployment"
	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/network"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// SecretsProjectRef is the fixed Infisical project every cluster
// credential (administrative and per-grantee) is written to
// (technical-design.md Section 12.2). Unlike a consumer's own
// secret_project, this is not configurable per manifest entry.
const SecretsProjectRef = "homestead-databases"

// ClusterOrchestrator runs the cluster provisioning sequence
// (technical-design.md Section 12.1). This milestone's scope excludes
// consumer network attachment (Section 12.3, Milestone 9), backups
// (Section 12.5-12.8), volume validation (Section 12.6), and removal
// (Section 12.4), those all come later.
type ClusterOrchestrator struct {
	StateStore        state.StateStore
	SecretProvider    secret.SecretProvider
	MaxRetries        int
	RetryBaseInterval time.Duration
	HealthTimeout     time.Duration
}

// ProvisionCluster runs the 7-step sequence for cluster: RecordDeployment,
// generate the container spec, docker stack deploy, wait for health,
// generate+store the admin credential, provision every logical database
// and its access tiers (reading only cluster's own manifest entry),
// UpdateDeployment+UpdateServiceState. Retries the whole sequence up to
// MaxRetries additional times with exponential backoff (RetryBaseInterval,
// 2x, 4x), identical in shape to deployment.Orchestrator.DeployStack.
func (o *ClusterOrchestrator) ProvisionCluster(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error {
	if err := ValidateIdentifierComponent(cluster.Name); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	deploymentID, err := o.StateStore.RecordDeployment(ctx, state.Deployment{
		StackName:    cluster.Name,
		ServiceName:  cluster.Name,
		ManifestHash: manifestHash,
		Image:        "postgres:16",
		Status:       state.DeploymentStatusPending,
		StartedAt:    time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("cluster %s: recording deployment: %w", cluster.Name, err)
	}

	var lastErr error
	attempt := 0
	for ; attempt <= o.MaxRetries; attempt++ {
		if attempt > 0 {
			wait := o.RetryBaseInterval * time.Duration(uint(1)<<(uint(attempt)-1))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				o.updateFailed(ctx, deploymentID, ctx.Err())
				return ctx.Err()
			}
		}

		if updErr := o.StateStore.UpdateDeployment(ctx, deploymentID, state.DeploymentStatusRunning, nil); updErr != nil {
			o.recordEvent(ctx, deploymentID, "update_deployment_failed", updErr.Error())
		}

		lastErr = o.attemptProvision(ctx, cluster)
		if lastErr == nil {
			completedAt := time.Now().UTC()
			if err := o.StateStore.UpdateDeployment(ctx, deploymentID, state.DeploymentStatusSucceeded, &state.DeploymentOutcome{
				RetryCount:  attempt,
				CompletedAt: completedAt,
			}); err != nil {
				o.recordEvent(ctx, deploymentID, "update_deployment_failed", err.Error())
			}
			if err := o.StateStore.UpdateServiceState(ctx, state.ServiceState{
				StackName:      cluster.Name,
				ServiceName:    cluster.Name,
				CurrentImage:   "postgres:16",
				Status:         state.ServiceStateStatusRunning,
				LastDeployedAt: &completedAt,
			}); err != nil {
				o.recordEvent(ctx, deploymentID, "update_service_state_failed", err.Error())
			}
			o.recordEvent(ctx, deploymentID, "cluster_provisioned", fmt.Sprintf("cluster %s provisioned successfully after %d retr(y/ies)", cluster.Name, attempt))
			return nil
		}

		o.recordEvent(ctx, deploymentID, "cluster_provision_attempt_failed", fmt.Sprintf("attempt %d: %v", attempt+1, lastErr))
	}

	o.updateFailed(ctx, deploymentID, lastErr)
	return lastErr
}

func (o *ClusterOrchestrator) updateFailed(ctx context.Context, deploymentID string, cause error) {
	if err := o.StateStore.UpdateDeployment(ctx, deploymentID, state.DeploymentStatusFailed, &state.DeploymentOutcome{
		CompletedAt: time.Now().UTC(),
		Error:       cause.Error(),
	}); err != nil {
		o.recordEvent(ctx, deploymentID, "update_deployment_failed", err.Error())
	}
}

// attemptProvision runs one attempt of steps 2-6 of the sequence: deploy
// the cluster container, wait for health, generate/store the admin
// credential (idempotent: reuses an existing one if already stored), and
// provision every logical database and access tier (idempotent: skips
// any role/database that already exists in Postgres).
func (o *ClusterOrchestrator) attemptProvision(ctx context.Context, cluster manifest.DatabaseCluster) error {
	if err := network.EnsureNetwork(ctx, ClusterNetworkName(cluster.Name)); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	adminKey, err := AdminCredentialKey(cluster.Name)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	adminPassword, err := o.existingOrNewPassword(ctx, adminKey)
	if err != nil {
		return fmt.Errorf("cluster %s: resolving admin credential: %w", cluster.Name, err)
	}

	composeYAML := ComposeYAML(cluster.Name)
	composePath, cleanup, err := writeTempCompose(composeYAML)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}
	defer cleanup()

	if err := deployment.StackDeploy(ctx, cluster.Name, composePath, deploySubprocessEnvWithPassword(adminPassword)); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}
	if err := deployment.WaitForHealthy(ctx, cluster.Name, []string{cluster.Name}, o.HealthTimeout); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	if err := o.SecretProvider.SetSecret(ctx, SecretsProjectRef, adminKey, adminPassword); err != nil {
		return fmt.Errorf("cluster %s: storing admin credential: %w", cluster.Name, err)
	}

	containerID, err := FindClusterContainerID(ctx, cluster.Name)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	for _, db := range cluster.Databases {
		if err := o.provisionDatabase(ctx, containerID, adminPassword, cluster.Name, db); err != nil {
			return fmt.Errorf("cluster %s: database %s: %w", cluster.Name, db.Name, err)
		}
	}
	return nil
}

// provisionDatabase provisions one logical database and every access
// tier's grantees, checking Postgres itself (not Infisical) as the
// source of truth for idempotency: a role that already exists is never
// recreated and its stored credential is never touched, so a redeploy
// never regenerates a password (this milestone's acceptance criteria).
func (o *ClusterOrchestrator) provisionDatabase(ctx context.Context, containerID, adminPassword, clusterName string, db manifest.Database) error {
	if err := ValidateIdentifierComponent(db.Name); err != nil {
		return err
	}

	dbExists, err := o.existsInPostgres(ctx, containerID, adminPassword, DatabaseExistsSQL(db.Name))
	if err != nil {
		return err
	}

	var ownerRole string
	for _, tier := range db.Access {
		if tier.Tier != manifest.AccessTierOwner {
			continue
		}
		if len(tier.Grants) != 1 {
			return fmt.Errorf("database %s: owner tier must have exactly one grant, found %d (should have been caught by manifest validation)", db.Name, len(tier.Grants))
		}
		stack, service, ok := splitGrant(tier.Grants[0])
		if !ok {
			return fmt.Errorf("database %s: owner grant %q is not in \"stack/service\" form", db.Name, tier.Grants[0])
		}
		role, err := OwnerRoleName(db.Name)
		if err != nil {
			return err
		}
		ownerRole = role
		if !dbExists {
			password, err := GeneratePassword()
			if err != nil {
				return err
			}
			if _, err := RunAdminSQL(ctx, containerID, adminPassword, CreateOwnerSQL(db.Name, role, password)); err != nil {
				return fmt.Errorf("creating owner role/database: %w", err)
			}
			key, err := GranteeCredentialKey(clusterName, db.Name, stack, service)
			if err != nil {
				return err
			}
			if err := o.SecretProvider.SetSecret(ctx, SecretsProjectRef, key, password); err != nil {
				return fmt.Errorf("storing owner credential: %w", err)
			}
		}
	}

	for _, tier := range db.Access {
		if tier.Tier == manifest.AccessTierOwner {
			continue
		}
		for _, grant := range tier.Grants {
			stack, service, ok := splitGrant(grant)
			if !ok {
				return fmt.Errorf("database %s: grant %q is not in \"stack/service\" form", db.Name, grant)
			}
			role, err := GranteeRoleName(db.Name, stack, service)
			if err != nil {
				return err
			}
			exists, err := o.existsInPostgres(ctx, containerID, adminPassword, RoleExistsSQL(role))
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			password, err := GeneratePassword()
			if err != nil {
				return err
			}
			sql, err := CreateGranteeSQL(tier.Tier, db.Name, role, ownerRole, password)
			if err != nil {
				return err
			}
			if _, err := RunAdminSQL(ctx, containerID, adminPassword, sql); err != nil {
				return fmt.Errorf("creating grantee role %s: %w", role, err)
			}
			key, err := GranteeCredentialKey(clusterName, db.Name, stack, service)
			if err != nil {
				return err
			}
			if err := o.SecretProvider.SetSecret(ctx, SecretsProjectRef, key, password); err != nil {
				return fmt.Errorf("storing grantee credential for %s: %w", role, err)
			}
		}
	}
	return nil
}

// existsInPostgres runs an existence-check query (RoleExistsSQL or
// DatabaseExistsSQL) and reports whether it returned a non-empty result.
func (o *ClusterOrchestrator) existsInPostgres(ctx context.Context, containerID, adminPassword, query string) (bool, error) {
	output, err := RunAdminSQL(ctx, containerID, adminPassword, query)
	if err != nil {
		return false, err
	}
	return len(trimSpace(output)) > 0, nil
}

// existingOrNewPassword returns the cluster's already-stored admin
// password if one exists in Infisical, or a freshly generated one if
// not, Postgres itself is the source of truth for whether ROLES exist,
// but the admin credential is generated once, before the container even
// exists, so Infisical is necessarily the source of truth for it
// specifically (there is no container to query yet on first
// provisioning).
func (o *ClusterOrchestrator) existingOrNewPassword(ctx context.Context, key string) (string, error) {
	existing, err := o.SecretProvider.GetSecrets(ctx, SecretsProjectRef, []string{key})
	if err == nil {
		if v, ok := existing[key]; ok {
			return v, nil
		}
	}
	return GeneratePassword()
}

func (o *ClusterOrchestrator) recordEvent(ctx context.Context, deploymentID, eventType, message string) {
	_ = o.StateStore.RecordEvent(ctx, deploymentID, state.PipelineEvent{
		EventType:  eventType,
		Message:    message,
		OccurredAt: time.Now().UTC(),
	})
}

// deploySubprocessEnvWithPassword builds the minimal subprocess
// environment for deploying the cluster container: PATH/HOME plus
// POSTGRES_PASSWORD (interpolated into ComposeYAML's ${POSTGRES_PASSWORD}
// reference), never the agent's own bootstrap credentials, matching
// deployment.Orchestrator's deploySubprocessEnv pattern.
func deploySubprocessEnvWithPassword(password string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"POSTGRES_PASSWORD=" + password,
	}
}

// writeTempCompose writes composeYAML to a fresh temp file, returning
// its path and a cleanup function to remove it.
func writeTempCompose(composeYAML string) (string, func(), error) {
	f, err := os.CreateTemp("", "homestead-cluster-compose-*.yml")
	if err != nil {
		return "", func() {}, fmt.Errorf("creating temp compose file: %w", err)
	}
	if _, err := f.WriteString(composeYAML); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", func() {}, fmt.Errorf("writing temp compose file: %w", err)
	}
	f.Close()
	return f.Name(), func() { os.Remove(f.Name()) }, nil
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\n' || s[start] == '\t' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\n' || s[end-1] == '\t' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

// splitGrant splits a "<stack>/<service>" grant reference into its two
// parts, reporting ok=false if it isn't in that form. Duplicated from
// internal/manifest (unexported there) rather than importing a private
// helper across package boundaries.
func splitGrant(grant string) (stack, service string, ok bool) {
	idx := -1
	for i, r := range grant {
		if r == '/' {
			idx = i
			break
		}
	}
	if idx <= 0 || idx == len(grant)-1 {
		return "", "", false
	}
	return grant[:idx], grant[idx+1:], true
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/database/... -v -timeout 5m`
Expected: PASS for every test in the package (real Docker Swarm cluster provisioning, budget real time, this is the slowest test in the package).

- [ ] **Step 5: Commit**

```bash
git add internal/database/orchestrator.go internal/database/orchestrator_test.go
git commit -m "feat(database): add cluster provisioning orchestrator"
```

---

### Task 7: Per-Cluster Dispatch and Locking

**Files:**
- Create: `internal/database/dispatch.go`
- Test: `internal/database/dispatch_test.go`

**Interfaces:**
- Consumes: Task 5's `DetectClusterChanges`, `ClusterSnapshot`; Task 6's `ClusterOrchestrator`, `.ProvisionCluster`; `github.com/outoforbitdev/homestead/internal/manifest.Manifest`, `.DatabaseCluster`.
- Produces (used by Task 8's `main.go` wiring):
  ```go
  package database

  // ClusterDispatcher tracks per-cluster provisioning locks and the last
  // successfully provisioned snapshot of each cluster, across polls, and
  // dispatches on every poll (not just when the manifest hash changes) ,
  // mirroring internal/agent.Dispatcher's design, including the lesson
  // Milestone 7's final review surfaced: a dispatcher that only runs when
  // the manifest hash changes silently stops retrying a lock-contended or
  // permanently-failing cluster the moment the hash stops moving.
  type ClusterDispatcher struct {
      FailureCooldown time.Duration
      // unexported fields for the orchestrator, locks, and snapshots
  }

  func NewClusterDispatcher(o *ClusterOrchestrator) *ClusterDispatcher

  // DispatchChangedClusters diffs m against the dispatcher's current
  // snapshots and, for each changed cluster not currently provisioning
  // and not within its failure cooldown, starts a provisioning goroutine.
  func (d *ClusterDispatcher) DispatchChangedClusters(ctx context.Context, m *manifest.Manifest, manifestHash string)
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/database/dispatch_test.go`. This mirrors `internal/agent/dispatch_test.go`'s structure exactly (read that file directly for the established pattern this milestone must match, including its Task 5 fix-round lessons: use real synchronization barriers, not sleeps, for concurrency proof; prove the commit-on-success case with a third call, not just the not-committed-on-failure case):

```go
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

type provisionFunc func(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error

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
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/database/... -run TestClusterDispatcher -v -race`
Expected: build FAILs (`ClusterDispatcher`, `NewClusterDispatcher`, etc. don't exist yet).

- [ ] **Step 3: Write the implementation**

Create `internal/database/dispatch.go`:

```go
package database

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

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

// DispatchChangedClusters diffs m against the dispatcher's current
// snapshots and, for each changed cluster whose lock isn't already held
// and isn't within its failure cooldown, starts a provisioning goroutine
// (fire-and-forget).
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
			continue
		}
		cluster := clustersByName[name]
		snapshot := newSnapshots[name]
		err := d.provisionFunc(ctx, manifestHash, cluster)
		d.recordAttempt(name, snapshot, err)
		lock.Unlock()
	}
}

func (d *ClusterDispatcher) shouldSkipCooldown(name string) bool {
	d.mu.Lock()
	last, had := d.lastAttempt[name]
	d.mu.Unlock()
	if had && last.failed && time.Since(last.at) < d.FailureCooldown {
		log.Printf("homestead: cluster %s still cooling down after a recent failed provisioning attempt, retry possible after %s", name, last.at.Add(d.FailureCooldown).Format(time.RFC3339))
		return true
	}
	return false
}

func (d *ClusterDispatcher) recordAttempt(name string, snapshot ClusterSnapshot, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastAttempt[name] = clusterAttemptRecord{at: time.Now(), failed: err != nil}
	if err == nil {
		d.snapshots[name] = snapshot
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/database/... -v -race`
Expected: PASS for every test in the package (the dispatch tests use fakes, no real Docker needed for these four specifically, though the package as a whole still needs Docker for Tasks 4/6's tests).

- [ ] **Step 5: Commit**

```bash
git add internal/database/dispatch.go internal/database/dispatch_test.go
git commit -m "feat(database): add per-cluster dispatch, locking, and failure cooldown"
```

---

### Task 8: Wire `cmd/agent/main.go`

**Files:**
- Modify: `cmd/agent/main.go`

**Interfaces:**
- Consumes: Task 6's `database.ClusterOrchestrator`; Task 7's `database.NewClusterDispatcher`, `.DispatchChangedClusters`.
- Produces: no new exported interface, wires existing pieces together.

- [ ] **Step 1: No new automated test for this task**

Matches every prior milestone's `main.go` pattern in this project, wiring is exercised end-to-end by the e2e suite (Task 9).

- [ ] **Step 2: Read the current file, add the import, construct the orchestrator and dispatcher**

Read `cmd/agent/main.go` in full first (it currently wires a `deployment.Orchestrator` and `agent.NewDispatcher` following Milestone 7's pattern, find that exact block, since this task's block goes right alongside it).

Add to the import block:

```go
	"github.com/outoforbitdev/homestead/internal/database"
```

Right after the existing `dispatcher := agent.NewDispatcher(orchestrator, cfg.ConfigProvider.Git.LocalPath)` line, add:

```go
	clusterOrchestrator := &database.ClusterOrchestrator{
		StateStore:        stateStore,
		SecretProvider:    secretProvider,
		MaxRetries:        cfg.Deployment.MaxRetries,
		RetryBaseInterval: time.Duration(cfg.Deployment.RetryBaseInterval),
		HealthTimeout:     time.Duration(cfg.Deployment.HealthTimeout),
	}
	clusterDispatcher := database.NewClusterDispatcher(clusterOrchestrator)
```

- [ ] **Step 3: Thread `clusterDispatcher` into `pollManifest` exactly like `dispatcher`**

Read `pollManifest`'s current signature and body (Milestone 7's final review fix wave changed it to accept a `dispatcher *agent.Dispatcher` parameter and to re-dispatch on every non-fatal poll outcome via a `dispatchIfManifestKnown` helper, using a `lastManifest *manifest.Manifest` carried across polls, confirm this exact shape by reading the file, since this task must extend that same shape rather than reintroduce the "only dispatch when the hash changes" bug for clusters).

Add a `clusterDispatcher *database.ClusterDispatcher` parameter to `pollManifest`'s signature, in the same position pattern as the existing `dispatcher` parameter. Everywhere the function currently calls `dispatcher.DispatchChangedStacks(ctx, m, hash)` or the `dispatchIfManifestKnown(ctx, dispatcher, lastManifest, lastHash)` helper, add an equivalent call for clusters immediately alongside it:

```go
	dispatcher.DispatchChangedStacks(ctx, m, hash)
	clusterDispatcher.DispatchChangedClusters(ctx, m, hash)
```

and, in the helper (rename/extend it to also take `clusterDispatcher`, or add a second small helper `dispatchClustersIfManifestKnown` following the exact same shape as `dispatchIfManifestKnown`, match whichever is more consistent with the existing helper's structure once you've read it):

```go
func dispatchIfManifestKnown(ctx context.Context, dispatcher *agent.Dispatcher, clusterDispatcher *database.ClusterDispatcher, lastManifest *manifest.Manifest, lastHash string) {
	if lastManifest != nil {
		dispatcher.DispatchChangedStacks(ctx, lastManifest, lastHash)
		clusterDispatcher.DispatchChangedClusters(ctx, lastManifest, lastHash)
	}
}
```

Update every call site of `pollManifest` and `dispatchIfManifestKnown` in the file (both in `main()`'s two `pollManifest(...)` calls, and every branch inside `pollManifest` itself that calls the helper) to pass `clusterDispatcher` through consistently.

- [ ] **Step 4: Log both dispatchers' presence in the startup log line**

Find the existing `log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)", ...)` line, leave it unchanged; cluster provisioning doesn't need its own startup log field, since `database_clusters:` is optional and its presence/absence is already implied by what the manifest itself declares (visible in the existing `"homestead: manifest changed: %s, %d stacks, %d clusters"` log line, which already counts `len(m.DatabaseClusters)`).

- [ ] **Step 5: Build and run the full non-e2e suite**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./... -race`
Expected: builds cleanly, `gofmt -l .` prints nothing, all tests PASS.

- [ ] **Step 6: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat(agent): wire cluster provisioning dispatch into the poll loop"
```

---

### Task 9: E2E Coverage

**Files:**
- Create: `test/e2e/cluster_test.go`

**Interfaces:**
- Consumes: nothing from other Go packages, drives the real built `homestead-agent` binary as a subprocess against a real Docker Swarm daemon, using the existing `startAgent`, `writeAgentConfig`, `agentConfigOptions`, `bootstrapEnv`, `buildEnv`, `freePort`, `newSSHKey`, `newGitFixture`, `sharedPostgresDSN`, `newFakeInfisicalServer` helpers already defined in `test/e2e/fixtures_test.go`/`test/e2e/main_test.go`.

- [ ] **Step 1: Write the test**

Create `test/e2e/cluster_test.go`:

```go
//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/docker"
)

// skipUnlessSwarmActiveForClusterTest mirrors the same-named helper
// already used by test/e2e/swarm_test.go and test/e2e/deployment_test.go.
func skipUnlessSwarmActiveForClusterTest(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH")
	}
	if err := docker.VerifySwarmActive(context.Background()); err != nil {
		t.Skipf("docker swarm not active in this environment, skipping: %v", err)
	}
}

func clusterManifestYAML(clusterName string) string {
	return fmt.Sprintf(`version: "1"
database_clusters:
  - name: %s
    engine: postgres
    version: "16"
    databases:
      - name: myapp
        access:
          - tier: owner
            grants:
              - myapp/api
          - tier: read_only
            grants:
              - analytics/reporting
`, clusterName)
}

// TestE2E_ProvisionsClusterDatabaseAndRoles exercises Milestone 8's
// acceptance criteria: the agent provisions a real Postgres 16 cluster
// container, its dedicated network, its logical database, and one owner
// plus one read-only role, each with a distinct generated credential
// stored in Infisical, purely from a database_clusters: manifest entry
// (no application stack needed to exist).
func TestE2E_ProvisionsClusterDatabaseAndRoles(t *testing.T) {
	skipUnlessSwarmActiveForClusterTest(t)

	clusterName := fmt.Sprintf("homestead-e2e-cluster-%d", time.Now().UnixNano())
	networkName := "homestead_cluster_" + clusterName
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", networkName).Run()
	})

	secretsServer := newFakeInfisicalServer(t, map[string]string{})

	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml": clusterManifestYAML(clusterName),
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           remoteDir,
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		pollInterval:      "1s",
		healthPort:        freePort(t),
		secretProviderURL: secretsServer.URL,
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, fmt.Sprintf("cluster provisioning succeeded for %s", clusterName), 90*time.Second)

	if err := exec.Command("docker", "network", "inspect", networkName).Run(); err != nil {
		t.Errorf("docker network inspect %s failed, want the cluster's dedicated network to exist: %v", networkName, err)
	}

	containerID := strings.TrimSpace(dockerOutput(t, "ps", "-q", "--filter", "name="+clusterName+"_"+clusterName))
	if containerID == "" {
		t.Fatal("no running container found for the cluster")
	}

	// Read the admin credential the fake Infisical server received via
	// SetSecret, so this test can connect as admin without knowing the
	// password out of band (the fake server's newFakeInfisicalServer
	// helper accepts any credentials and serves back whatever was
	// written to it via SetSecret).
	adminPassword := fakeInfisicalStoredSecret(t, secretsServer, strings.ToUpper(clusterName)+"_ADMIN_URL")
	if adminPassword == "" {
		t.Fatal("admin credential was not written to the fake Infisical server")
	}

	dbCheck := dockerOutputWithEnv(t, []string{"PGPASSWORD=" + adminPassword}, "exec", "-i", containerID, "psql", "-U", "postgres", "-tAc", "SELECT 1 FROM pg_database WHERE datname = 'myapp';")
	if strings.TrimSpace(dbCheck) == "" {
		t.Error("logical database \"myapp\" does not exist")
	}

	ownerRoleCheck := dockerOutputWithEnv(t, []string{"PGPASSWORD=" + adminPassword}, "exec", "-i", containerID, "psql", "-U", "postgres", "-tAc", "SELECT 1 FROM pg_roles WHERE rolname = 'myapp_owner';")
	if strings.TrimSpace(ownerRoleCheck) == "" {
		t.Error("owner role \"myapp_owner\" does not exist")
	}

	readOnlyRoleCheck := dockerOutputWithEnv(t, []string{"PGPASSWORD=" + adminPassword}, "exec", "-i", containerID, "psql", "-U", "postgres", "-tAc", "SELECT 1 FROM pg_roles WHERE rolname = 'myapp_analytics_reporting';")
	if strings.TrimSpace(readOnlyRoleCheck) == "" {
		t.Error("read-only role \"myapp_analytics_reporting\" does not exist")
	}

	ownerPassword := fakeInfisicalStoredSecret(t, secretsServer, strings.ToUpper(clusterName)+"_MYAPP_MYAPP_API_URL")
	readOnlyPassword := fakeInfisicalStoredSecret(t, secretsServer, strings.ToUpper(clusterName)+"_MYAPP_ANALYTICS_REPORTING_URL")
	if ownerPassword == "" || readOnlyPassword == "" {
		t.Fatal("owner or read-only grantee credential was not written to the fake Infisical server")
	}
	if ownerPassword == readOnlyPassword {
		t.Error("owner and read-only grantee received the same generated password, want distinct passwords per grantee")
	}
}

func dockerOutput(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		t.Fatalf("docker %v: %v", args, err)
	}
	return string(out)
}

func dockerOutputWithEnv(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker %v: %v", args, err)
	}
	return string(out)
}
```

This test references a `fakeInfisicalStoredSecret(t, server, key) string` helper that doesn't exist yet, read `test/e2e/fixtures_test.go`'s existing `newFakeInfisicalServer`/`fakeInfisicalHandler` implementation directly first (from Milestone 5) to see exactly how the fake server stores secrets written via `SetSecret`, and add a small accessor matching its actual internal storage shape (the fake server's handler must already track secrets written via `POST`/`PATCH /api/v4/secrets/{key}` in an in-memory map keyed by secret name for `GetSecrets` to later serve them back, expose that same map, or a thread-safe accessor over it, so this test can read back a credential the agent wrote). Implement `fakeInfisicalStoredSecret` in `test/e2e/cluster_test.go` itself if the existing fake server doesn't already expose an accessor, following whatever locking pattern the existing fake server code uses (if any), read the existing code first, since the exact approach depends on how `newFakeInfisicalServer`'s handler currently stores state internally.

- [ ] **Step 2: Run the full e2e suite**

Run: `just test-e2e` (or `go test -tags=e2e ./test/e2e/... -v -timeout 10m -count=1`), budget real time for a real Postgres cluster container provisioning.
Expected: all tests PASS, including every pre-existing test and the new one. Confirm no leftover Docker containers/stacks/networks afterward: `docker stack ls`, `docker ps -a --filter "name=homestead-e2e"`, and `docker network ls` should show none of this test's resources.

- [ ] **Step 3: Commit**

```bash
git add test/e2e/cluster_test.go
git commit -m "test(e2e): cover real cluster provisioning (database, roles, credentials)"
```

---

### Task 10: Full-Suite Verification

**Files:** none created or modified, verification only, matching Milestones 5-7's final task pattern.

**Interfaces:** none.

- [ ] **Step 1: Run the full local check suite**

Run: `just check`
Expected: `gofmt -l .` prints nothing, `go vet ./...` is clean, `go test ./... -race` passes, and the e2e suite passes with no leftover containers/stacks/networks.

- [ ] **Step 2: Sweep for stray placeholders or em dashes in new code**

Run: `grep -rn "TODO\|FIXME\|," internal/database/ cmd/agent/main.go test/e2e/cluster_test.go`
Expected: no matches.

- [ ] **Step 3: Confirm `go.mod`'s floor is unaffected**

Run: `git diff <milestone-8-first-commit>~1 -- go.mod`
Expected: no diff in `go.mod`'s `require` block; `go` directive unchanged at `1.24.0` (this milestone adds zero new dependencies).

- [ ] **Step 4: No commit for this task**

Verification only. If your human partner asks afterward to update the installation guide with a Milestone 8 section, do that as a separate, explicitly requested step.
