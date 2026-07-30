# Milestone 2: Git Config Provider and Manifest Parsing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The agent polls a real Git repository on `poll_interval`, detects commits, parses and validates `manifest.yml` against Section 9.4's rules, and keeps operating on the last valid manifest when a new commit is invalid, the first milestone with a visible, continuous production behavior.

**Architecture:** A `git.Provider` (`internal/providers/config/git`) implements Milestone 1's `ConfigProvider` interface: it clones/fetches a repository with `exec.CommandContext` git subprocesses, compares `origin/<branch>`'s SHA to the caller-supplied `lastHash`, and on change, checks out the new commit and hands the raw bytes to `internal/manifest` for parsing and validation. `internal/manifest` gets its full schema now (both `stacks:` and `database_clusters:`) plus two validation passes: structural rules that need only the manifest itself, and cross-file rules that read the referenced compose files. `main.go` registers the git provider with Milestone 1's factory `Registry`, does one synchronous fetch at startup, then runs a ticking poll loop until `SIGINT`/`SIGTERM`.

**Tech Stack:** Go 1.23, `gopkg.in/yaml.v3` (already a dependency), `github.com/robfig/cron/v3` (new, for validating `backup.schedule` cron syntax only; no scheduling yet, that's Milestone 10).

## Global Constraints

- Every subprocess invocation (`git`) uses `exec.CommandContext` with an explicit context and explicit argument slices, never a shell-interpolated command string (carried forward from Milestone 1's Global Constraints; this milestone is the first to actually shell out).
- No secret value is ever written to disk, the state store, or a log line. The SSH private key's *path* may be logged; its *contents* never are.
- Provider interfaces are never modified to leak implementation details: `git.Provider` implements `configprovider.ConfigProvider` (`internal/providers/config`) exactly as Milestone 1 defined it; no interface changes in this milestone.
- Validation failures are **not** written to the state store yet (it doesn't exist until Milestone 4); use structured `log.Printf` with an `event_type`-style prefix as a stand-in, matching Milestone 1's precedent of deferring state-store writes.
- Well-documented, well-modularized code; conventional commit messages; a test for every new behavior; `gofmt -l .`, `go vet ./...`, and `go test ./...` all clean after every task.
- No `// path/to/file.go` comment immediately preceding any `package` declaration (breaks godoc, a recurring Milestone 1 defect; every file in this plan starts directly with `package X`).
- No em-dashes anywhere in code comments, per this project's writing style (AGENTS.md).
- Every exported identifier gets a doc comment starting with its own name, independent of whether a code sample in this plan happens to show one (a recurring Milestone 1 gap corrected task-by-task; don't repeat it).
- Package structure extends `technical-design.md` Section 4.5: `internal/providers/config/git/` for the Git implementation, `internal/manifest/` for schema + parser + validators.

---

## File Structure

```
homestead/
├── internal/
│   ├── manifest/
│   │   ├── manifest.go              # schema types + Parse() (replaces Milestone 1's placeholder)
│   │   ├── manifest_test.go
│   │   ├── validate.go              # Section 9.4 structural rules (no filesystem access)
│   │   ├── validate_test.go
│   │   ├── compose.go               # Section 9.4 cross-file rules (reads compose files)
│   │   └── compose_test.go
│   └── providers/
│       └── config/
│           └── git/
│               ├── dependencies.go       # SSH key perms, local path writable, remote reachable, sshEnv
│               ├── dependencies_test.go  # + shared local-bare-repo test fixture (newTestRemote, runGit)
│               ├── git.go                # ensureCloned, fetchOrigin, remoteBranchSHA, checkoutBranch
│               ├── git_test.go
│               ├── provider.go           # Provider (ConfigProvider impl) + DependencyError
│               └── provider_test.go
└── cmd/
    └── agent/
        └── main.go                  # extended: registry + git factory + initial fetch + poll loop
```

---

### Task 1: Manifest Schema Types and Parser

**Files:**
- Modify: `internal/manifest/manifest.go` (replaces the Milestone 1 placeholder `type Manifest struct{}`)
- Test: `internal/manifest/manifest_test.go`

**Interfaces:**
- Produces: `Manifest`, `DatabaseCluster`, `Database`, `AccessTier`, `Backup`, `Stack`, `Service` structs; `AccessTierOwner`/`AccessTierReadWrite`/`AccessTierReadOnly` constants; `func Parse(data []byte) (*Manifest, error)`. Consumed by Task 2 (`Validate`), Task 3 (`ValidateComposeReferences`), and Task 6 (`git.Provider.Fetch`).

- [ ] **Step 1: Write the failing test**

```go
// internal/manifest/manifest_test.go
package manifest

import "testing"

const exampleManifest = `
version: "1"

database_clusters:
  - name: myapp-postgres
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
              - monitoring/grafana
    backup:
      schedule: "0 2 * * *"
      destination: /mnt/backup/myapp-postgres
      retention_days: 7

stacks:
  - name: myapp
    compose: stacks/myapp.yml
    services:
      api:
        type: application
        secret_project: myapp-prod
        secrets:
          - API_KEY

  - name: analytics
    compose: stacks/analytics.yml
    services:
      reporting:
        type: application
        secret_project: analytics-prod
        secrets: []

  - name: monitoring
    compose: stacks/monitoring.yml
    services:
      grafana:
        type: application
        secret_project: monitoring
        secrets:
          - GF_SECURITY_ADMIN_PASSWORD
`

func TestParse_FullExample(t *testing.T) {
	m, err := Parse([]byte(exampleManifest))
	if err != nil {
		t.Fatalf("Parse() returned unexpected error: %v", err)
	}

	if m.Version != "1" {
		t.Errorf("Version = %q, want %q", m.Version, "1")
	}

	if len(m.DatabaseClusters) != 1 {
		t.Fatalf("len(DatabaseClusters) = %d, want 1", len(m.DatabaseClusters))
	}
	cluster := m.DatabaseClusters[0]
	if cluster.Name != "myapp-postgres" {
		t.Errorf("cluster.Name = %q, want %q", cluster.Name, "myapp-postgres")
	}
	if cluster.Engine != "postgres" || cluster.Version != "16" {
		t.Errorf("cluster.Engine/Version = %q/%q, want postgres/16", cluster.Engine, cluster.Version)
	}
	if len(cluster.Databases) != 1 {
		t.Fatalf("len(cluster.Databases) = %d, want 1", len(cluster.Databases))
	}
	db := cluster.Databases[0]
	if db.Name != "myapp" {
		t.Errorf("db.Name = %q, want %q", db.Name, "myapp")
	}
	if len(db.Access) != 2 {
		t.Fatalf("len(db.Access) = %d, want 2", len(db.Access))
	}
	if db.Access[0].Tier != AccessTierOwner || len(db.Access[0].Grants) != 1 || db.Access[0].Grants[0] != "myapp/api" {
		t.Errorf("db.Access[0] = %+v, want owner tier with one grant myapp/api", db.Access[0])
	}
	if db.Access[1].Tier != AccessTierReadOnly || len(db.Access[1].Grants) != 2 {
		t.Errorf("db.Access[1] = %+v, want read_only tier with two grants", db.Access[1])
	}
	if cluster.Backup.Schedule != "0 2 * * *" {
		t.Errorf("cluster.Backup.Schedule = %q, want %q", cluster.Backup.Schedule, "0 2 * * *")
	}
	if cluster.Backup.Destination != "/mnt/backup/myapp-postgres" {
		t.Errorf("cluster.Backup.Destination = %q, want %q", cluster.Backup.Destination, "/mnt/backup/myapp-postgres")
	}
	if cluster.Backup.RetentionDays != 7 {
		t.Errorf("cluster.Backup.RetentionDays = %d, want 7", cluster.Backup.RetentionDays)
	}

	if len(m.Stacks) != 3 {
		t.Fatalf("len(Stacks) = %d, want 3", len(m.Stacks))
	}
	apiStack := m.Stacks[0]
	if apiStack.Name != "myapp" || apiStack.Compose != "stacks/myapp.yml" {
		t.Errorf("Stacks[0] = %+v, want name myapp, compose stacks/myapp.yml", apiStack)
	}
	svc, ok := apiStack.Services["api"]
	if !ok {
		t.Fatalf(`Stacks[0].Services missing "api"`)
	}
	if svc.Type != "application" || svc.SecretProject != "myapp-prod" || len(svc.Secrets) != 1 || svc.Secrets[0] != "API_KEY" {
		t.Errorf("Stacks[0].Services[api] = %+v, unexpected fields", svc)
	}
}

func TestParse_MalformedYAML(t *testing.T) {
	_, err := Parse([]byte("stacks: [this is not, valid: yaml"))
	if err == nil {
		t.Fatal("Parse() returned nil error, want a YAML parse error")
	}
}

func TestParse_EmptyManifest(t *testing.T) {
	m, err := Parse([]byte(""))
	if err != nil {
		t.Fatalf("Parse() returned unexpected error for empty input: %v", err)
	}
	if len(m.Stacks) != 0 || len(m.DatabaseClusters) != 0 {
		t.Errorf("Parse(\"\") = %+v, want zero-value Manifest", m)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/manifest/...`
Expected: FAIL, `Parse`, `AccessTierOwner`, etc. undefined (the package currently only has the Milestone 1 placeholder `type Manifest struct{}`).

- [ ] **Step 3: Replace the placeholder with the full schema and parser**

```go
// internal/manifest/manifest.go
package manifest

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Access tier values for AccessTier.Tier (technical-design.md Section 9.2).
const (
	AccessTierOwner     = "owner"
	AccessTierReadWrite = "read_write"
	AccessTierReadOnly  = "read_only"
)

// Manifest is the parsed representation of manifest.yml, the config repo's
// index file (technical-design.md Section 9.2). It covers both database_clusters
// and stacks; the full nested databases[].access[] structure is present now
// even though nothing acts on it until later milestones, so the schema
// doesn't need retrofitting.
type Manifest struct {
	Version          string            `yaml:"version"`
	DatabaseClusters []DatabaseCluster `yaml:"database_clusters"`
	Stacks           []Stack           `yaml:"stacks"`
}

// DatabaseCluster is a single agent-managed database engine instance that
// may hold more than one logical database. A cluster has no corresponding
// entry in any Compose file.
type DatabaseCluster struct {
	Name      string     `yaml:"name"`
	Engine    string     `yaml:"engine"`
	Version   string     `yaml:"version"`
	Databases []Database `yaml:"databases"`
	Backup    Backup     `yaml:"backup"`
}

// Database is a single logical database within a cluster, unique within
// that cluster (not across the whole manifest).
type Database struct {
	Name   string       `yaml:"name"`
	Access []AccessTier `yaml:"access"`
}

// AccessTier grants one permission tier (owner, read_write, or read_only)
// to a list of "<stack>/<service>" consumers. Access is declared entirely
// on the cluster side; app services never declare a database dependency on
// their own manifest entry.
type AccessTier struct {
	Tier   string   `yaml:"tier"`
	Grants []string `yaml:"grants"`
}

// Backup configures scheduled backups for a database cluster. Backups
// operate at cluster granularity: one backup captures every logical
// database in the cluster.
type Backup struct {
	Schedule      string `yaml:"schedule"`
	Destination   string `yaml:"destination"`
	RetentionDays int    `yaml:"retention_days"`
}

// Stack is a Docker Swarm stack deployed from a compose file. Name becomes
// the Swarm stack name and must be unique across the manifest.
type Stack struct {
	Name     string             `yaml:"name"`
	Compose  string             `yaml:"compose"`
	Services map[string]Service `yaml:"services"`
}

// Service is a single service within a stack. It has no database-related
// field at all: the agent determines what to inject by scanning
// database_clusters[].databases[].access[].grants for this stack/service
// at deploy time, not by anything declared here.
type Service struct {
	Type          string   `yaml:"type"`
	SecretProject string   `yaml:"secret_project"`
	Secrets       []string `yaml:"secrets"`
}

// Parse decodes manifest.yml content into a Manifest. It does not perform
// any of the Section 9.4 validation rules; call Validate and
// ValidateComposeReferences afterward.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing manifest: %w", err)
	}
	return &m, nil
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/manifest/... -v`
Expected: PASS (all three tests).

- [ ] **Step 5: Commit**

```bash
git add internal/manifest/manifest.go internal/manifest/manifest_test.go
git commit -m "feat: add full manifest schema and YAML parser"
```

---

### Task 2: Structural Manifest Validation (Section 9.4, No Filesystem Access)

**Files:**
- Create: `internal/manifest/validate.go`
- Test: `internal/manifest/validate_test.go`

**Interfaces:**
- Consumes: `Manifest`, `DatabaseCluster`, `Database`, `AccessTier`, `Backup`, `Stack`, `AccessTierOwner`/`AccessTierReadWrite`/`AccessTierReadOnly` (Task 1).
- Produces: `func Validate(m *Manifest) error`. Consumed by Task 6 (`git.Provider.Fetch`).

- [ ] **Step 1: Add the cron dependency**

Run: `go get github.com/robfig/cron/v3`

- [ ] **Step 2: Write the failing tests**

```go
// internal/manifest/validate_test.go
package manifest

import "testing"

func validDatabaseCluster() DatabaseCluster {
	return DatabaseCluster{
		Name:    "myapp-postgres",
		Engine:  "postgres",
		Version: "16",
		Databases: []Database{
			{
				Name: "myapp",
				Access: []AccessTier{
					{Tier: AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: AccessTierReadOnly, Grants: []string{"analytics/reporting"}},
				},
			},
		},
		Backup: Backup{Schedule: "0 2 * * *"},
	}
}

func TestValidate_ValidManifest(t *testing.T) {
	m := &Manifest{
		DatabaseClusters: []DatabaseCluster{validDatabaseCluster()},
		Stacks:           []Stack{{Name: "myapp"}, {Name: "analytics"}},
	}
	if err := Validate(m); err != nil {
		t.Fatalf("Validate() returned unexpected error: %v", err)
	}
}

func TestValidate_DuplicateClusterName(t *testing.T) {
	c := validDatabaseCluster()
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c, c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate cluster name error")
	}
	if !contains(err.Error(), "duplicate cluster name") {
		t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), "duplicate cluster name")
	}
}

func TestValidate_DuplicateStackName(t *testing.T) {
	m := &Manifest{Stacks: []Stack{{Name: "myapp"}, {Name: "myapp"}}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate stack name error")
	}
	if !contains(err.Error(), "duplicate stack name") {
		t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), "duplicate stack name")
	}
}

func TestValidate_DuplicateDatabaseNameWithinCluster(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases = append(c.Databases, c.Databases[0])
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate database name error")
	}
	if !contains(err.Error(), "duplicate database name") {
		t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), "duplicate database name")
	}
}

func TestValidate_MissingOwnerTier(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access = []AccessTier{{Tier: AccessTierReadOnly, Grants: []string{"analytics/reporting"}}}
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a missing-owner error")
	}
	if !contains(err.Error(), `exactly one access entry with tier "owner"`) {
		t.Errorf("Validate() error = %q, want it to mention the owner-tier rule", err.Error())
	}
}

func TestValidate_MultipleOwnerTiers(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access = append(c.Databases[0].Access, AccessTier{Tier: AccessTierOwner, Grants: []string{"other/svc"}})
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	if err := Validate(m); err == nil {
		t.Fatal("Validate() returned nil error, want a multiple-owner error")
	}
}

func TestValidate_OwnerTierMultipleGrants(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access[0].Grants = []string{"myapp/api", "myapp/worker"}
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want an owner-must-have-one-grant error")
	}
	if !contains(err.Error(), "exactly one grant") {
		t.Errorf("Validate() error = %q, want it to mention the one-grant rule", err.Error())
	}
}

func TestValidate_DuplicateGrantAcrossTiers(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access = append(c.Databases[0].Access, AccessTier{Tier: AccessTierReadWrite, Grants: []string{"myapp/api"}})
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate-grant error")
	}
	if !contains(err.Error(), "appears more than once") {
		t.Errorf("Validate() error = %q, want it to mention the duplicate grant", err.Error())
	}
}

func TestValidate_InvalidCronExpression(t *testing.T) {
	c := validDatabaseCluster()
	c.Backup.Schedule = "not a cron expression"
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want an invalid cron expression error")
	}
	if !contains(err.Error(), "invalid cron expression") {
		t.Errorf("Validate() error = %q, want it to mention the invalid cron expression", err.Error())
	}
}

func TestValidate_EmptyBackupScheduleSkipped(t *testing.T) {
	c := validDatabaseCluster()
	c.Backup = Backup{}
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	if err := Validate(m); err != nil {
		t.Fatalf("Validate() returned unexpected error for an unconfigured backup: %v", err)
	}
}

// contains is a small substring helper, matching the pattern already used
// in internal/config's and internal/agent's test files.
func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/manifest/... -run TestValidate`
Expected: FAIL, `Validate` undefined.

- [ ] **Step 4: Implement structural validation**

```go
// internal/manifest/validate.go
package manifest

import (
	"fmt"

	"github.com/robfig/cron/v3"
)

// Validate checks the Section 9.4 rules that need only the manifest
// itself: uniqueness of cluster/database/stack names, the exactly-one-owner
// rule, grant uniqueness, and cron expression syntax. Cross-file rules
// (compose paths, service existence, grant-references-real-service) are
// checked separately by ValidateComposeReferences, since those require
// reading files elsewhere in the config repo.
func Validate(m *Manifest) error {
	if err := validateUniqueClusterNames(m); err != nil {
		return err
	}
	if err := validateUniqueStackNames(m); err != nil {
		return err
	}
	for _, cluster := range m.DatabaseClusters {
		if err := validateUniqueDatabaseNames(cluster); err != nil {
			return err
		}
		for _, db := range cluster.Databases {
			if err := validateDatabaseAccess(cluster.Name, db); err != nil {
				return err
			}
		}
		if cluster.Backup.Schedule != "" {
			if err := validateCronExpression(cluster.Name, cluster.Backup.Schedule); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateUniqueClusterNames(m *Manifest) error {
	seen := make(map[string]bool, len(m.DatabaseClusters))
	for _, c := range m.DatabaseClusters {
		if seen[c.Name] {
			return fmt.Errorf("database_clusters: duplicate cluster name %q", c.Name)
		}
		seen[c.Name] = true
	}
	return nil
}

func validateUniqueStackNames(m *Manifest) error {
	seen := make(map[string]bool, len(m.Stacks))
	for _, s := range m.Stacks {
		if seen[s.Name] {
			return fmt.Errorf("stacks: duplicate stack name %q", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

func validateUniqueDatabaseNames(cluster DatabaseCluster) error {
	seen := make(map[string]bool, len(cluster.Databases))
	for _, db := range cluster.Databases {
		if seen[db.Name] {
			return fmt.Errorf("database_clusters[%s]: duplicate database name %q", cluster.Name, db.Name)
		}
		seen[db.Name] = true
	}
	return nil
}

// validateDatabaseAccess enforces that a database has exactly one owner
// access entry with exactly one grant, and that no stack/service appears
// more than once across all access entries for the database.
func validateDatabaseAccess(clusterName string, db Database) error {
	var ownerCount int
	var ownerGrantCount int
	seenGrants := make(map[string]bool)
	for _, tier := range db.Access {
		if tier.Tier == AccessTierOwner {
			ownerCount++
			ownerGrantCount = len(tier.Grants)
		}
		for _, grant := range tier.Grants {
			if seenGrants[grant] {
				return fmt.Errorf("database_clusters[%s].databases[%s]: %q appears more than once across access grants", clusterName, db.Name, grant)
			}
			seenGrants[grant] = true
		}
	}
	if ownerCount != 1 {
		return fmt.Errorf(`database_clusters[%s].databases[%s]: must have exactly one access entry with tier "owner", found %d`, clusterName, db.Name, ownerCount)
	}
	if ownerGrantCount != 1 {
		return fmt.Errorf("database_clusters[%s].databases[%s]: owner access entry must have exactly one grant, found %d", clusterName, db.Name, ownerGrantCount)
	}
	return nil
}

// validateCronExpression checks that schedule is a valid standard 5-field
// cron expression (minute hour day-of-month month day-of-week).
func validateCronExpression(clusterName, schedule string) error {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	if _, err := parser.Parse(schedule); err != nil {
		return fmt.Errorf("database_clusters[%s].backup.schedule: invalid cron expression %q: %w", clusterName, schedule, err)
	}
	return nil
}
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/manifest/... -v`
Expected: PASS (all Task 1 and Task 2 tests).

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/manifest/validate.go internal/manifest/validate_test.go
git commit -m "feat: add structural manifest validation (Section 9.4)"
```

---

### Task 3: Compose File Cross-Validation (Section 9.4, Filesystem-Dependent)

**Files:**
- Create: `internal/manifest/compose.go`
- Test: `internal/manifest/compose_test.go`

**Interfaces:**
- Consumes: `Manifest`, `Stack`, `Service`, `DatabaseCluster`, `Database`, `AccessTier` (Task 1).
- Produces: `func ValidateComposeReferences(m *Manifest, repoRoot string) error`. Consumed by Task 6 (`git.Provider.Fetch`).

- [ ] **Step 1: Write the failing tests**

```go
// internal/manifest/compose_test.go
package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("creating directory for %s: %v", relPath, err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", relPath, err)
	}
}

const validCompose = `
services:
  api:
    image: myrepo/api:1.2.3
`

func TestValidateComposeReferences_Valid(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{
			{
				Name:     "myapp",
				Compose:  "stacks/myapp.yml",
				Services: map[string]Service{"api": {Type: "application"}},
			},
		},
	}

	if err := ValidateComposeReferences(m, repoRoot); err != nil {
		t.Fatalf("ValidateComposeReferences() returned unexpected error: %v", err)
	}
}

func TestValidateComposeReferences_MissingComposeFile(t *testing.T) {
	repoRoot := t.TempDir()

	m := &Manifest{
		Stacks: []Stack{{Name: "myapp", Compose: "stacks/missing.yml", Services: map[string]Service{"api": {}}}},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want a missing-compose-file error")
	}
	if !contains(err.Error(), "not found") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the file was not found", err.Error())
	}
}

func TestValidateComposeReferences_ServiceNotInComposeFile(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{
			{
				Name:     "myapp",
				Compose:  "stacks/myapp.yml",
				Services: map[string]Service{"worker": {}},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want a service-not-found error")
	}
	if !contains(err.Error(), `service "worker"`) {
		t.Errorf("ValidateComposeReferences() error = %q, want it to name the missing service", err.Error())
	}
}

func TestValidateComposeReferences_GrantReferencesUnknownStack(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]Service{"api": {}}}},
		DatabaseClusters: []DatabaseCluster{
			{
				Name: "myapp-postgres",
				Databases: []Database{
					{
						Name: "myapp",
						Access: []AccessTier{
							{Tier: AccessTierOwner, Grants: []string{"nonexistent/service"}},
						},
					},
				},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want an unknown-stack error")
	}
	if !contains(err.Error(), "unknown stack") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the unknown stack", err.Error())
	}
}

func TestValidateComposeReferences_GrantReferencesUnknownService(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]Service{"api": {}}}},
		DatabaseClusters: []DatabaseCluster{
			{
				Name: "myapp-postgres",
				Databases: []Database{
					{
						Name: "myapp",
						Access: []AccessTier{
							{Tier: AccessTierOwner, Grants: []string{"myapp/nonexistent"}},
						},
					},
				},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want an unknown-service error")
	}
	if !contains(err.Error(), "unknown service") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the unknown service", err.Error())
	}
}

func TestValidateComposeReferences_MalformedGrant(t *testing.T) {
	repoRoot := t.TempDir()

	m := &Manifest{
		DatabaseClusters: []DatabaseCluster{
			{
				Name: "myapp-postgres",
				Databases: []Database{
					{
						Name: "myapp",
						Access: []AccessTier{
							{Tier: AccessTierOwner, Grants: []string{"not-a-valid-grant"}},
						},
					},
				},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want a malformed-grant error")
	}
	if !contains(err.Error(), `not in "stack/service" form`) {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the expected form", err.Error())
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/manifest/... -run TestValidateComposeReferences`
Expected: FAIL, `ValidateComposeReferences` undefined.

- [ ] **Step 3: Implement compose cross-validation**

```go
// internal/manifest/compose.go
package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// composeFile is the minimal shape needed to read service names out of a
// Docker Compose file (technical-design.md Section 9.3). The agent does not
// otherwise interpret compose file content in this milestone.
type composeFile struct {
	Services map[string]interface{} `yaml:"services"`
}

// ValidateComposeReferences checks the Section 9.4 rules that require
// reading files elsewhere in the config repo: every stack's compose path
// exists, every declared service key matches a service in that compose
// file, and every database access grant references a stack/service that
// actually exists in stacks:. repoRoot is the local clone's root directory
// that compose paths are relative to.
func ValidateComposeReferences(m *Manifest, repoRoot string) error {
	stackServices := make(map[string]map[string]bool, len(m.Stacks))

	for _, stack := range m.Stacks {
		composePath := filepath.Join(repoRoot, stack.Compose)
		data, err := os.ReadFile(composePath)
		if err != nil {
			return fmt.Errorf("stacks[%s]: compose file %q not found: %w", stack.Name, stack.Compose, err)
		}

		var cf composeFile
		if err := yaml.Unmarshal(data, &cf); err != nil {
			return fmt.Errorf("stacks[%s]: parsing compose file %q: %w", stack.Name, stack.Compose, err)
		}

		services := make(map[string]bool, len(stack.Services))
		for serviceName := range stack.Services {
			if _, ok := cf.Services[serviceName]; !ok {
				return fmt.Errorf("stacks[%s]: service %q has no matching service in compose file %q", stack.Name, serviceName, stack.Compose)
			}
			services[serviceName] = true
		}
		stackServices[stack.Name] = services
	}

	for _, cluster := range m.DatabaseClusters {
		for _, db := range cluster.Databases {
			for _, tier := range db.Access {
				for _, grant := range tier.Grants {
					stackName, serviceName, ok := splitGrant(grant)
					if !ok {
						return fmt.Errorf(`database_clusters[%s].databases[%s]: grant %q is not in "stack/service" form`, cluster.Name, db.Name, grant)
					}
					services, ok := stackServices[stackName]
					if !ok {
						return fmt.Errorf("database_clusters[%s].databases[%s]: grant %q references unknown stack %q", cluster.Name, db.Name, grant, stackName)
					}
					if !services[serviceName] {
						return fmt.Errorf("database_clusters[%s].databases[%s]: grant %q references unknown service %q in stack %q", cluster.Name, db.Name, grant, serviceName, stackName)
					}
				}
			}
		}
	}

	return nil
}

// splitGrant splits a "<stack>/<service>" grant reference into its two
// parts, reporting ok=false if it isn't in that form.
func splitGrant(grant string) (stack, service string, ok bool) {
	idx := strings.IndexByte(grant, '/')
	if idx <= 0 || idx == len(grant)-1 {
		return "", "", false
	}
	return grant[:idx], grant[idx+1:], true
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/manifest/... -v`
Expected: PASS (all Task 1, 2, and 3 tests).

- [ ] **Step 5: Commit**

```bash
git add internal/manifest/compose.go internal/manifest/compose_test.go
git commit -m "feat: add compose file cross-validation (Section 9.4)"
```

---

### Task 4: Git Dependency Validation

**Files:**
- Create: `internal/providers/config/git/dependencies.go`
- Test: `internal/providers/config/git/dependencies_test.go` (also defines the shared local-git-remote test fixture reused by Tasks 5 and 6)

**Interfaces:**
- Produces: `func checkSSHKeyPermissions(path string) error`, `func checkLocalPathWritable(localPath string) error`, `func checkRemoteReachable(ctx context.Context, repoURL, sshKeyPath string) error`, `func sshEnv(sshKeyPath string) []string`. Consumed by Task 6 (`Provider.ensureValidated`). Also produces the test-only helpers `newTestRemote`, `runGit`, `runGitOutput`, reused by Task 5's and Task 6's test files (same package, no import needed).

- [ ] **Step 1: Write the failing tests**

```go
// internal/providers/config/git/dependencies_test.go
package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSSHKeyPermissions_CorrectMode(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("fake key"), 0o600); err != nil {
		t.Fatalf("writing test key: %v", err)
	}

	if err := checkSSHKeyPermissions(keyPath); err != nil {
		t.Fatalf("checkSSHKeyPermissions() returned unexpected error: %v", err)
	}
}

func TestCheckSSHKeyPermissions_TooPermissive(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("fake key"), 0o644); err != nil {
		t.Fatalf("writing test key: %v", err)
	}

	if err := checkSSHKeyPermissions(keyPath); err == nil {
		t.Fatal("checkSSHKeyPermissions() returned nil error, want a too-permissive-mode error")
	}
}

func TestCheckSSHKeyPermissions_Missing(t *testing.T) {
	dir := t.TempDir()
	if err := checkSSHKeyPermissions(filepath.Join(dir, "does-not-exist")); err == nil {
		t.Fatal("checkSSHKeyPermissions() returned nil error, want a file-not-found error")
	}
}

func TestCheckLocalPathWritable_CreatesAndWrites(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "clone")

	if err := checkLocalPathWritable(target); err != nil {
		t.Fatalf("checkLocalPathWritable() returned unexpected error: %v", err)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("checkLocalPathWritable() did not create directory %s", target)
	}
}

func TestCheckRemoteReachable_LocalRepo(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"README.md": "test"})

	if err := checkRemoteReachable(context.Background(), remoteDir, ""); err != nil {
		t.Fatalf("checkRemoteReachable() returned unexpected error: %v", err)
	}
}

func TestCheckRemoteReachable_Unreachable(t *testing.T) {
	dir := t.TempDir()
	if err := checkRemoteReachable(context.Background(), filepath.Join(dir, "does-not-exist"), ""); err == nil {
		t.Fatal("checkRemoteReachable() returned nil error, want an unreachable-remote error")
	}
}

// newTestRemote creates a local bare git repository seeded with the given
// files in one commit on the "main" branch, returning the repository's path
// and the commit SHA. Using a local path (rather than a real SSH remote)
// lets git operations be tested without any real network or SSH key, since
// git clone/fetch/ls-remote all work identically against a local path.
func newTestRemote(t *testing.T, files map[string]string) (remoteDir, headSHA string) {
	t.Helper()

	remoteDir = t.TempDir()
	runGit(t, "", "init", "--bare", "-b", "main", remoteDir)

	scratchDir := t.TempDir()
	runGit(t, "", "clone", remoteDir, scratchDir)
	runGit(t, scratchDir, "config", "user.email", "test@example.com")
	runGit(t, scratchDir, "config", "user.name", "Test")

	for relPath, content := range files {
		fullPath := filepath.Join(scratchDir, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("creating directory for %s: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", relPath, err)
		}
	}

	runGit(t, scratchDir, "add", "-A")
	runGit(t, scratchDir, "commit", "-m", "test commit")
	runGit(t, scratchDir, "push", "origin", "main")

	headSHA = strings.TrimSpace(runGitOutput(t, scratchDir, "rev-parse", "HEAD"))
	return remoteDir, headSHA
}

// runGit runs a git command in dir (or the current directory if dir is
// ""), failing the test immediately if it errors.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	runGitOutput(t, dir, args...)
}

// runGitOutput is runGit but returns the command's combined output.
func runGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmdArgs := args
	if dir != "" {
		cmdArgs = append([]string{"-C", dir}, args...)
	}
	cmd := exec.Command("git", cmdArgs...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return string(output)
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/config/git/...`
Expected: FAIL, `checkSSHKeyPermissions`, `checkLocalPathWritable`, `checkRemoteReachable` undefined (package doesn't exist yet).

- [ ] **Step 3: Implement dependency checks**

```go
// internal/providers/config/git/dependencies.go
package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// checkSSHKeyPermissions confirms the configured SSH private key file
// exists and is not readable by group or other (mode 0600 or stricter),
// per technical-design.md Section 6.2.
func checkSSHKeyPermissions(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("ssh key %s: %w", path, err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("ssh key %s has overly permissive mode %04o, expected 0600 or stricter", path, info.Mode().Perm())
	}
	return nil
}

// checkLocalPathWritable confirms localPath exists (creating it if absent)
// and is writable by the current process, per technical-design.md Section
// 6.3's "local clone path writable" check.
func checkLocalPathWritable(localPath string) error {
	if err := os.MkdirAll(localPath, 0o755); err != nil {
		return fmt.Errorf("local clone path %s: %w", localPath, err)
	}
	probe := localPath + "/.homestead-write-check"
	f, err := os.Create(probe)
	if err != nil {
		return fmt.Errorf("local clone path %s is not writable: %w", localPath, err)
	}
	f.Close()
	os.Remove(probe)
	return nil
}

// checkRemoteReachable runs "git ls-remote" against repoURL using the
// configured SSH key, confirming the remote is reachable before any clone
// or fetch is attempted (technical-design.md Section 6.3).
func checkRemoteReachable(ctx context.Context, repoURL, sshKeyPath string) error {
	cmd := exec.CommandContext(ctx, "git", "ls-remote", repoURL)
	cmd.Env = sshEnv(sshKeyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("remote %s not reachable: %w: %s", repoURL, err, output)
	}
	return nil
}

// sshEnv builds the subprocess environment for a git command, setting
// GIT_SSH_COMMAND to use the configured private key. StrictHostKeyChecking
// is set to accept-new (trust-on-first-use) since the agent runs
// unattended and cannot answer an interactive host key prompt. sshKeyPath
// is assumed not to contain shell-special characters, consistent with the
// plain filesystem paths shown in technical-design.md Section 5.3's
// example configuration.
func sshEnv(sshKeyPath string) []string {
	return append(os.Environ(),
		"GIT_SSH_COMMAND=ssh -i "+sshKeyPath+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new",
	)
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/config/git/... -v`
Expected: PASS (all six tests).

- [ ] **Step 5: Commit**

```bash
git add internal/providers/config/git/dependencies.go internal/providers/config/git/dependencies_test.go
git commit -m "feat: add git provider dependency validation"
```

---

### Task 5: Git Clone/Fetch/Checkout Operations

**Files:**
- Create: `internal/providers/config/git/git.go`
- Test: `internal/providers/config/git/git_test.go`

**Interfaces:**
- Consumes: `sshEnv` (Task 4), `newTestRemote`/`runGit`/`runGitOutput` test helpers (Task 4, same package).
- Produces: `func ensureCloned(ctx context.Context, repoURL, localPath, sshKeyPath string) error`, `func fetchOrigin(ctx context.Context, localPath, sshKeyPath string) error`, `func remoteBranchSHA(ctx context.Context, localPath, branch string) (string, error)`, `func checkoutBranch(ctx context.Context, localPath, branch string) error`. Consumed by Task 6 (`Provider.Fetch`/`Provider.ensureValidated`).

- [ ] **Step 1: Write the failing tests**

```go
// internal/providers/config/git/git_test.go
package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureCloned_ClonesWhenAbsent(t *testing.T) {
	remoteDir, headSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")

	if err := ensureCloned(context.Background(), remoteDir, localPath, ""); err != nil {
		t.Fatalf("ensureCloned() returned unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localPath, ".git")); err != nil {
		t.Fatalf("ensureCloned() did not create a .git directory: %v", err)
	}

	sha, err := remoteBranchSHA(context.Background(), localPath, "main")
	if err != nil {
		t.Fatalf("remoteBranchSHA() returned unexpected error: %v", err)
	}
	if sha != headSHA {
		t.Errorf("remoteBranchSHA() = %q, want %q", sha, headSHA)
	}
}

func TestEnsureCloned_NoOpWhenAlreadyCloned(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")

	if err := ensureCloned(context.Background(), remoteDir, localPath, ""); err != nil {
		t.Fatalf("first ensureCloned() returned unexpected error: %v", err)
	}
	if err := ensureCloned(context.Background(), remoteDir, localPath, ""); err != nil {
		t.Fatalf("second ensureCloned() returned unexpected error: %v", err)
	}
}

func TestFetchOrigin_PicksUpNewCommit(t *testing.T) {
	remoteDir, firstSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")
	ctx := context.Background()

	if err := ensureCloned(ctx, remoteDir, localPath, ""); err != nil {
		t.Fatalf("ensureCloned() returned unexpected error: %v", err)
	}

	secondSHA := pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "version: \"2\"\n"})
	if secondSHA == firstSHA {
		t.Fatal("test setup error: second commit has the same SHA as the first")
	}

	if err := fetchOrigin(ctx, localPath, ""); err != nil {
		t.Fatalf("fetchOrigin() returned unexpected error: %v", err)
	}

	sha, err := remoteBranchSHA(ctx, localPath, "main")
	if err != nil {
		t.Fatalf("remoteBranchSHA() returned unexpected error: %v", err)
	}
	if sha != secondSHA {
		t.Errorf("remoteBranchSHA() after fetch = %q, want %q", sha, secondSHA)
	}
}

func TestCheckoutBranch_UpdatesWorkingTree(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")
	ctx := context.Background()

	if err := ensureCloned(ctx, remoteDir, localPath, ""); err != nil {
		t.Fatalf("ensureCloned() returned unexpected error: %v", err)
	}

	pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "version: \"2\"\n"})
	if err := fetchOrigin(ctx, localPath, ""); err != nil {
		t.Fatalf("fetchOrigin() returned unexpected error: %v", err)
	}
	if err := checkoutBranch(ctx, localPath, "main"); err != nil {
		t.Fatalf("checkoutBranch() returned unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(localPath, "manifest.yml"))
	if err != nil {
		t.Fatalf("reading checked-out manifest.yml: %v", err)
	}
	if string(data) != "version: \"2\"\n" {
		t.Errorf("manifest.yml content = %q, want %q", string(data), "version: \"2\"\n")
	}
}

// pushAdditionalCommit clones remoteDir into a fresh scratch directory,
// writes the given files, commits, and pushes, simulating a second push to
// the same remote after the agent's own clone already exists. It returns
// the new commit's SHA.
func pushAdditionalCommit(t *testing.T, remoteDir string, files map[string]string) string {
	t.Helper()
	scratchDir := t.TempDir()
	runGit(t, "", "clone", remoteDir, scratchDir)
	runGit(t, scratchDir, "config", "user.email", "test@example.com")
	runGit(t, scratchDir, "config", "user.name", "Test")

	for relPath, content := range files {
		fullPath := filepath.Join(scratchDir, relPath)
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", relPath, err)
		}
	}

	runGit(t, scratchDir, "add", "-A")
	runGit(t, scratchDir, "commit", "-m", "second commit")
	runGit(t, scratchDir, "push", "origin", "main")

	return strings.TrimSpace(runGitOutput(t, scratchDir, "rev-parse", "HEAD"))
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/config/git/... -run 'TestEnsureCloned|TestFetchOrigin|TestCheckoutBranch'`
Expected: FAIL, `ensureCloned`, `fetchOrigin`, `remoteBranchSHA`, `checkoutBranch` undefined.

- [ ] **Step 3: Implement the git operations**

```go
// internal/providers/config/git/git.go
package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ensureCloned clones repoURL into localPath if it isn't already a git
// clone (technical-design.md Section 6.3's "if the local clone does not
// exist, performs an initial git clone"). It is a no-op if localPath
// already contains a .git directory.
func ensureCloned(ctx context.Context, repoURL, localPath, sshKeyPath string) error {
	if _, err := os.Stat(filepath.Join(localPath, ".git")); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking local clone path %s: %w", localPath, err)
	}

	cmd := exec.CommandContext(ctx, "git", "clone", repoURL, localPath)
	cmd.Env = sshEnv(sshKeyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cloning %s: %w: %s", repoURL, err, output)
	}
	return nil
}

// fetchOrigin runs "git fetch origin" in localPath (technical-design.md
// Section 6.1 step 1).
func fetchOrigin(ctx context.Context, localPath, sshKeyPath string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", localPath, "fetch", "origin")
	cmd.Env = sshEnv(sshKeyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("fetching origin: %w: %s", err, output)
	}
	return nil
}

// remoteBranchSHA returns the commit SHA that origin/branch currently
// points to in the local clone at localPath. Call after fetchOrigin so the
// remote-tracking ref is up to date.
func remoteBranchSHA(ctx context.Context, localPath, branch string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", localPath, "rev-parse", "origin/"+branch)
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolving origin/%s: %w", branch, err)
	}
	return strings.TrimSpace(string(output)), nil
}

// checkoutBranch updates the working tree at localPath to match
// origin/branch (technical-design.md Section 6.1 step 4).
func checkoutBranch(ctx context.Context, localPath, branch string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", localPath, "checkout", "origin/"+branch)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("checking out origin/%s: %w: %s", branch, err, output)
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/config/git/... -v`
Expected: PASS (all Task 4 and Task 5 tests).

- [ ] **Step 5: Commit**

```bash
git add internal/providers/config/git/git.go internal/providers/config/git/git_test.go
git commit -m "feat: add git clone/fetch/checkout operations"
```

---

### Task 6: GitProvider (ConfigProvider Implementation)

**Files:**
- Create: `internal/providers/config/git/provider.go`
- Test: `internal/providers/config/git/provider_test.go`

**Interfaces:**
- Consumes: `checkSSHKeyPermissions`/`checkLocalPathWritable`/`checkRemoteReachable` (Task 4), `ensureCloned`/`fetchOrigin`/`remoteBranchSHA`/`checkoutBranch` (Task 5), `manifest.Parse`/`manifest.Validate`/`manifest.ValidateComposeReferences` (Tasks 1-3), `config.GitConfig` (Milestone 1, `internal/config`), `configprovider.ConfigProvider` interface (Milestone 1, `internal/providers/config`).
- Produces: `type Provider struct{...}`, `func NewProvider(cfg config.GitConfig) *Provider`, `func (p *Provider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error)`, `type DependencyError struct{...}` with `Error() string` and `Unwrap() error`. Consumed by Task 7 (`main.go`).

- [ ] **Step 1: Write the failing tests**

```go
// internal/providers/config/git/provider_test.go
package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
)

var _ configprovider.ConfigProvider = (*Provider)(nil)

func testSSHKey(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path, []byte("fake key"), 0o600); err != nil {
		t.Fatalf("writing test ssh key: %v", err)
	}
	return path
}

func TestProvider_Fetch_FirstCallReturnsManifest(t *testing.T) {
	remoteDir, headSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})

	m, hash, err := p.Fetch(context.Background(), "")
	if err != nil {
		t.Fatalf("Fetch() returned unexpected error: %v", err)
	}
	if m == nil {
		t.Fatal("Fetch() returned nil manifest on first call, want the parsed manifest.yml")
	}
	if hash != headSHA {
		t.Errorf("Fetch() hash = %q, want %q", hash, headSHA)
	}
}

func TestProvider_Fetch_UnchangedReturnsNilManifest(t *testing.T) {
	remoteDir, headSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})
	ctx := context.Background()

	if _, _, err := p.Fetch(ctx, ""); err != nil {
		t.Fatalf("first Fetch() returned unexpected error: %v", err)
	}

	m, hash, err := p.Fetch(ctx, headSHA)
	if err != nil {
		t.Fatalf("second Fetch() returned unexpected error: %v", err)
	}
	if m != nil {
		t.Errorf("Fetch() with unchanged hash returned a non-nil manifest, want nil")
	}
	if hash != headSHA {
		t.Errorf("Fetch() hash = %q, want unchanged %q", hash, headSHA)
	}
}

func TestProvider_Fetch_DetectsNewCommit(t *testing.T) {
	remoteDir, firstSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})
	ctx := context.Background()

	if _, _, err := p.Fetch(ctx, ""); err != nil {
		t.Fatalf("first Fetch() returned unexpected error: %v", err)
	}

	secondSHA := pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "version: \"1\"\n"})

	m, hash, err := p.Fetch(ctx, firstSHA)
	if err != nil {
		t.Fatalf("second Fetch() returned unexpected error: %v", err)
	}
	if m == nil {
		t.Fatal("Fetch() with a changed remote returned a nil manifest, want the parsed manifest.yml")
	}
	if hash != secondSHA {
		t.Errorf("Fetch() hash = %q, want %q", hash, secondSHA)
	}
}

func TestProvider_Fetch_InvalidManifestDoesNotAdvanceHash(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "stacks: [this is not, valid: yaml"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})

	m, hash, err := p.Fetch(context.Background(), "")
	if err == nil {
		t.Fatal("Fetch() returned nil error for a malformed manifest, want a parse error")
	}
	if m != nil {
		t.Errorf("Fetch() returned a non-nil manifest alongside an error, want nil")
	}
	if hash != "" {
		t.Errorf(`Fetch() hash = %q on a failed fetch, want lastHash ("") unchanged`, hash)
	}
	var depErr *DependencyError
	if errors.As(err, &depErr) {
		t.Errorf("Fetch() returned a *DependencyError for a manifest parse failure, want a plain recoverable error")
	}
}

func TestProvider_Fetch_MissingSSHKeyIsDependencyError(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: filepath.Join(t.TempDir(), "does-not-exist"),
	})

	_, _, err := p.Fetch(context.Background(), "")
	if err == nil {
		t.Fatal("Fetch() returned nil error for a missing SSH key, want a dependency error")
	}
	var depErr *DependencyError
	if !errors.As(err, &depErr) {
		t.Errorf("Fetch() error = %v (%T), want a *DependencyError", err, err)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/config/git/... -run TestProvider`
Expected: FAIL, `Provider`, `NewProvider`, `DependencyError` undefined.

- [ ] **Step 3: Implement the provider**

```go
// internal/providers/config/git/provider.go
package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/manifest"
)

// DependencyError indicates that a Provider's one-time startup dependency
// check failed (SSH key permissions, local clone path writability, or
// remote reachability, technical-design.md Section 6.3). The caller should
// treat this as fatal and stop the agent, unlike a manifest parse or
// validation error returned from a later Fetch call, which is recoverable.
type DependencyError struct {
	Err error
}

// Error returns the wrapped error's message.
func (e *DependencyError) Error() string { return e.Err.Error() }

// Unwrap returns the wrapped error, so errors.As/errors.Is see through it.
func (e *DependencyError) Unwrap() error { return e.Err }

// Provider implements configprovider.ConfigProvider (internal/providers/config)
// against a Git repository, per technical-design.md Section 6.
type Provider struct {
	repoURL    string
	branch     string
	localPath  string
	sshKeyPath string

	mu        sync.Mutex
	validated bool
}

// NewProvider constructs a Provider from the git section of agent.yml.
func NewProvider(cfg config.GitConfig) *Provider {
	return &Provider{
		repoURL:    cfg.RepoURL,
		branch:     cfg.Branch,
		localPath:  cfg.LocalPath,
		sshKeyPath: cfg.SSHKeyPath,
	}
}

// Fetch implements configprovider.ConfigProvider.Fetch (technical-design.md
// Section 6.1). On the first call it validates dependencies and clones the
// repository if absent (Section 6.3), returning a *DependencyError on
// failure. On every call it fetches origin and compares the current
// origin/branch SHA to lastHash: if unchanged, it returns (nil, lastHash,
// nil); if changed, it checks out the new commit, parses manifest.yml, and
// validates it. A git operation, manifest parse, or validation failure
// after the dependency check is returned as a plain error without
// advancing past lastHash, so the caller keeps operating on the last valid
// manifest and retries on the next poll.
func (p *Provider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error) {
	if err := p.ensureValidated(ctx); err != nil {
		return nil, lastHash, &DependencyError{Err: err}
	}

	if err := fetchOrigin(ctx, p.localPath, p.sshKeyPath); err != nil {
		return nil, lastHash, err
	}

	sha, err := remoteBranchSHA(ctx, p.localPath, p.branch)
	if err != nil {
		return nil, lastHash, err
	}

	if sha == lastHash {
		return nil, lastHash, nil
	}

	if err := checkoutBranch(ctx, p.localPath, p.branch); err != nil {
		return nil, lastHash, err
	}

	data, err := os.ReadFile(filepath.Join(p.localPath, "manifest.yml"))
	if err != nil {
		return nil, lastHash, fmt.Errorf("reading manifest.yml: %w", err)
	}

	m, err := manifest.Parse(data)
	if err != nil {
		return nil, lastHash, err
	}

	if err := manifest.Validate(m); err != nil {
		return nil, lastHash, err
	}

	if err := manifest.ValidateComposeReferences(m, p.localPath); err != nil {
		return nil, lastHash, err
	}

	return m, sha, nil
}

// ensureValidated runs the Section 6.3 startup dependency checks and the
// initial clone exactly once, regardless of how many times Fetch is called.
func (p *Provider) ensureValidated(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.validated {
		return nil
	}
	if err := checkSSHKeyPermissions(p.sshKeyPath); err != nil {
		return err
	}
	if err := checkLocalPathWritable(p.localPath); err != nil {
		return err
	}
	if err := checkRemoteReachable(ctx, p.repoURL, p.sshKeyPath); err != nil {
		return err
	}
	if err := ensureCloned(ctx, p.repoURL, p.localPath, p.sshKeyPath); err != nil {
		return err
	}
	p.validated = true
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/config/git/... -v`
Expected: PASS (all tests across Tasks 4, 5, and 6).

- [ ] **Step 5: Commit**

```bash
git add internal/providers/config/git/provider.go internal/providers/config/git/provider_test.go
git commit -m "feat: implement git ConfigProvider"
```

---

### Task 7: Wire main.go (Registry, Initial Fetch, Poll Loop)

**Files:**
- Modify: `cmd/agent/main.go`

**Interfaces:**
- Consumes: `providers.NewRegistry`/`Registry.RegisterConfigProvider`/`Registry.NewConfigProvider` (Milestone 1, `internal/providers`), `config.GitConfig` (Milestone 1, `internal/config`), `git.NewProvider`/`git.DependencyError` (Task 6), `configprovider.ConfigProvider` (Milestone 1, `internal/providers/config`).
- Produces: the running agent's polling behavior the acceptance criteria are checked against.

- [ ] **Step 1: Replace main.go with the extended startup sequence**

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

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/providers"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/config/git"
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

	registry := providers.NewRegistry()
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

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lastHash := pollManifest(ctx, configProvider, "")

	log.Println("homestead: agent running")

	ticker := time.NewTicker(time.Duration(cfg.ConfigProvider.Git.PollInterval))
	defer ticker.Stop()

pollLoop:
	for {
		select {
		case <-ctx.Done():
			break pollLoop
		case <-ticker.C:
			lastHash = pollManifest(ctx, configProvider, lastHash)
		}
	}

	log.Println("homestead: shutdown signal received, exiting")
}

// pollManifest calls Fetch once, logs the outcome, and returns the hash to
// use as lastHash on the next call. A *git.DependencyError is fatal
// (technical-design.md Section 6.3); any other error is a manifest parse or
// validation failure and is logged as a recoverable event, leaving lastHash
// unchanged so the agent keeps operating on the last valid manifest
// (Milestone 2 acceptance criteria).
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, lastHash string) string {
	m, hash, err := configProvider.Fetch(ctx, lastHash)
	if err != nil {
		var depErr *git.DependencyError
		if errors.As(err, &depErr) {
			log.Fatalf("homestead: %v", err)
		}
		log.Printf("homestead: manifest_validation_failed: %v", err)
		return lastHash
	}
	if m == nil {
		log.Println("homestead: manifest unchanged")
		return lastHash
	}
	log.Printf("homestead: manifest changed: %s, %d stacks, %d clusters", hash, len(m.Stacks), len(m.DatabaseClusters))
	return hash
}
```

- [ ] **Step 2: Verify it builds and the full test suite passes**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./...`
Expected: builds cleanly, `go vet` reports nothing, `gofmt -l .` prints no filenames, all tests pass.

- [ ] **Step 3: Manual smoke test: end-to-end against a local test repository**

This exercises the whole poll loop without needing a real GitHub remote or SSH key, using the same local-bare-repo technique as the automated tests.

```bash
# Set up a local bare "remote" and seed it with a valid manifest + compose file.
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

# Build a real (but unused, no permissions checked beyond mode 0600) ssh key file.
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
EOF

INFISICAL_CLIENT_ID=x INFISICAL_CLIENT_SECRET=y POSTGRES_DSN=postgres://x \
  go run ./cmd/agent -config /tmp/homestead-test/agent.yml &
AGENT_PID=$!
sleep 1
```

Expected in the agent's output so far: `homestead: agent starting ...`, then `homestead: manifest changed: <sha>, 1 stacks, 0 clusters`, then `homestead: agent running`.

```bash
# Wait past one poll interval with no change, confirm "unchanged" logging.
sleep 4
```

Expected: at least one `homestead: manifest unchanged` line.

```bash
# Push a new commit with an intentionally invalid manifest (nonexistent compose path).
sed -i '' 's#stacks/myapp.yml#stacks/does-not-exist.yml#' "$SCRATCH/manifest.yml" 2>/dev/null || \
  sed -i 's#stacks/myapp.yml#stacks/does-not-exist.yml#' "$SCRATCH/manifest.yml"
git -C "$SCRATCH" add -A
git -C "$SCRATCH" commit -m "break the manifest"
git -C "$SCRATCH" push origin main
sleep 4
```

Expected: a `homestead: manifest_validation_failed: ... compose file "stacks/does-not-exist.yml" not found ...` line, and the agent process is still running (`kill -0 $AGENT_PID` succeeds), not crashed.

```bash
# Clean up.
kill -TERM $AGENT_PID
wait $AGENT_PID 2>/dev/null
rm -rf "$REMOTE" "$SCRATCH" /tmp/homestead-test
```

Expected: clean shutdown (`homestead: shutdown signal received, exiting`, exit 0).

- [ ] **Step 4: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat: wire git config provider into the polling loop"
```

---

### Task 8: Full-Suite Verification and Documentation Pass

**Files:**
- Modify: none, unless gaps are found.

- [ ] **Step 1: Run the full test suite and linters**

Run: `go build ./... && go vet ./... && gofmt -l . && go mod tidy && go test ./... -v`
Expected: clean build, no vet issues, no unformatted files, `go mod tidy` makes no unexpected changes (only adding `github.com/robfig/cron/v3` as a direct dependency if it isn't already correctly recorded), all tests pass.

- [ ] **Step 2: Confirm every exported identifier has a doc comment**

Review every file created or modified in this plan (`internal/manifest/*.go`, `internal/providers/config/git/*.go`, `cmd/agent/main.go`) and confirm every exported identifier (`Manifest`, `DatabaseCluster`, `Database`, `AccessTier`, `Backup`, `Stack`, `Service`, the `AccessTier*` constants, `Parse`, `Validate`, `ValidateComposeReferences`, `Provider`, `NewProvider`, `DependencyError` and its methods) has a doc comment starting with its own name. Also grep for any remaining em-dash character or bare `// path/to/file.go` comment immediately preceding a `package` declaration, both recurring Milestone 1 defects. Fix any gaps found.

- [ ] **Step 3: Re-run Task 7's manual smoke test**

Only if Step 2 required any code changes (not just comment/doc changes to files outside `cmd/agent/main.go`, in which case this isn't necessary). Repeat Task 7 Step 3 in full.

- [ ] **Step 4: Commit any fixes**

```bash
git add -A
git commit -m "docs: add missing doc comments across Milestone 2 packages"
```

(Skip this commit if Step 2 found nothing to fix.)

---

## Milestone 2 Acceptance Criteria (from implementation-plan.md, verify manually against the real Milestone 0 repo)

- Point the agent at the real `config-applications` repo (`git@github.com:outoforbitdev/config-applications.git`) with a real deploy key. Push a commit changing `manifest.yml`. Within one poll interval, confirm the agent's logs show the new commit SHA detected and the manifest successfully parsed.
- **Note:** the current `manifest.yml` in `config-applications` has two `read_only` grants (`analytics/reporting`, `monitoring/grafana`) referencing stacks that don't exist in its `stacks:` list, which `ValidateComposeReferences` will now reject as unknown-stack errors. Either remove those two grants or add matching stack/service entries before testing the "valid manifest" half of this criterion. This is a change to the `config-applications` repo, not to `homestead`, so it's an operator action, not part of this plan's tasks.
- Push a commit with an intentionally invalid manifest (e.g., a `compose:` path that doesn't exist) and confirm the agent logs a validation failure and continues operating on the last valid manifest rather than crashing.
