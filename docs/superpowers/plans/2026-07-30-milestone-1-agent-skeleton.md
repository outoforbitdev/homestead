# Milestone 1: Agent Skeleton, Configuration Loading, and Provider Interfaces — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go binary (`cmd/agent`) that loads and validates `agent.yml`, validates bootstrap credential env vars and required external tools, defines the four provider interfaces (`ConfigProvider`, `SecretProvider`, `StateStore`, `LogStore`) with their supporting types exactly as specified in the technical design, and installs as a systemd service that starts and stays running.

**Architecture:** Thin `cmd/agent/main.go` wires together small, independently-testable packages: `internal/config` (agent.yml schema/loader/validation + bootstrap env check), `internal/agent` (tool presence check), `internal/manifest` (placeholder `Manifest` type — full schema lands in Milestone 2), and `internal/providers/{config,secret,state,log}` (interfaces + supporting types only, no implementations yet — those come in Milestones 2/5/4). A `internal/providers.Registry` factory skeleton exists so later milestones can register real implementations without changing this package's shape.

**Tech Stack:** Go 1.23 (module `github.com/outoforbitdev/homestead`), `gopkg.in/yaml.v3` for config parsing. No other third-party dependencies in this milestone.

## Global Constraints

- No secret value is ever written to disk, the state store, or a log line, at any point (Section 15.4). Applies to this milestone even though nothing handles real secret values yet — do not log raw env var values, only names.
- Every subprocess invocation uses `exec.CommandContext` with explicit argument slices, never a shell string. (No subprocess calls exist yet in this milestone — this constraint governs Milestone 2's `git` calls, noted here so it isn't missed later.)
- Bootstrap credentials (`INFISICAL_CLIENT_ID`, `INFISICAL_CLIENT_SECRET`, `POSTGRES_DSN`) are the only credentials ever read directly from the OS environment.
- Provider interfaces are defined once in `internal/providers/*/[interface].go` and never modified to leak implementation details later.
- Well-documented, well-modularized code; conventional commit messages; a test for every new behavior; `gofmt -l .` and `go vet ./...` and `go test ./...` all clean after every task.
- Package structure follows `technical-design.md` Section 4.5 exactly.

---

## File Structure

```
homestead/
├── go.mod
├── cmd/
│   └── agent/
│       └── main.go                          # entry point: load config, validate env/tools, block until signal
├── internal/
│   ├── config/
│   │   ├── config.go                        # AgentConfig schema, Load(), Validate(), defaults, Duration type
│   │   ├── config_test.go
│   │   ├── bootstrap.go                      # ValidateBootstrapEnv()
│   │   └── bootstrap_test.go
│   ├── agent/
│   │   ├── tools.go                          # CheckToolsPresent()
│   │   └── tools_test.go
│   ├── manifest/
│   │   └── manifest.go                       # placeholder Manifest type
│   └── providers/
│       ├── factory.go                        # Registry: provider factory skeleton
│       ├── factory_test.go
│       ├── config/
│       │   ├── provider.go                   # ConfigProvider interface
│       │   └── provider_test.go              # compile-time fake satisfies interface
│       ├── secret/
│       │   ├── provider.go                   # SecretProvider interface
│       │   └── provider_test.go
│       ├── state/
│       │   ├── types.go                      # Deployment, PipelineEvent, ServiceState, BackupRecord, etc.
│       │   ├── store.go                      # StateStore interface
│       │   └── store_test.go
│       └── log/
│           ├── provider.go                   # LogStore interface, LogEntry type (Phase 3 stub)
│           └── provider_test.go
└── deploy/
    └── systemd/
        └── homestead.service                 # baseline unit (full hardening deferred to Milestone 12)
```

---

### Task 1: Go Module Scaffolding

**Files:**
- Create: `go.mod`
- Create: `cmd/agent/main.go`

**Interfaces:**
- Produces: a `main()` that compiles and runs, printing a startup line and exiting 0. Later tasks replace the body.

- [ ] **Step 1: Initialize the Go module**

Run:
```bash
cd /Users/jaymirecki/.muster/workspaces/3-create-prototype/homestead
go mod init github.com/outoforbitdev/homestead
```

- [ ] **Step 2: Create a minimal main.go**

```go
// cmd/agent/main.go
package main

import "log"

func main() {
	log.Println("homestead: agent starting")
}
```

- [ ] **Step 3: Verify it builds and runs**

Run: `go build ./... && go run ./cmd/agent`
Expected: prints `homestead: agent starting` and exits 0.

- [ ] **Step 4: Commit**

```bash
git add go.mod cmd/agent/main.go
git commit -m "chore: initialize Go module and agent entry point"
```

---

### Task 2: Agent Config Schema, Loader, and Validation

**Files:**
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces: `type AgentConfig struct{...}`, `type Duration time.Duration`, `func Load(path string) (*AgentConfig, error)`, `func (c *AgentConfig) Validate() error`. Later tasks (main.go wiring in Task 8) call `config.Load`.

- [ ] **Step 1: Add the YAML dependency**

Run: `go get gopkg.in/yaml.v3`

- [ ] **Step 2: Write the failing tests**

```go
// internal/config/config_test.go
package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTempConfig(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("writing temp config: %v", err)
	}
	return path
}

const validConfig = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    branch: main
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519
    poll_interval: 60s

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres

log_level: info

deployment:
  max_retries: 3
  retry_base_interval: 30s

health:
  bind_address: 127.0.0.1
  port: 9090
`

func TestLoad_ValidConfig(t *testing.T) {
	path := writeTempConfig(t, validConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.ConfigProvider.Type != "git" {
		t.Errorf("ConfigProvider.Type = %q, want %q", cfg.ConfigProvider.Type, "git")
	}
	if cfg.ConfigProvider.Git.RepoURL != "git@github.com:outoforbitdev/config-applications.git" {
		t.Errorf("ConfigProvider.Git.RepoURL = %q, want the configured repo URL", cfg.ConfigProvider.Git.RepoURL)
	}
	if time.Duration(cfg.ConfigProvider.Git.PollInterval) != 60*time.Second {
		t.Errorf("ConfigProvider.Git.PollInterval = %v, want 60s", time.Duration(cfg.ConfigProvider.Git.PollInterval))
	}
	if cfg.SecretProvider.Infisical.URL != "https://infisical.mylab.com" {
		t.Errorf("SecretProvider.Infisical.URL = %q, want the configured URL", cfg.SecretProvider.Infisical.URL)
	}
	if cfg.StateStore.Type != "postgres" {
		t.Errorf("StateStore.Type = %q, want %q", cfg.StateStore.Type, "postgres")
	}
	if cfg.Health.Port != 9090 {
		t.Errorf("Health.Port = %d, want 9090", cfg.Health.Port)
	}
}

func TestLoad_DefaultsApplied(t *testing.T) {
	const minimalConfig = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, minimalConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.ConfigProvider.Git.Branch != "main" {
		t.Errorf("default ConfigProvider.Git.Branch = %q, want %q", cfg.ConfigProvider.Git.Branch, "main")
	}
	if time.Duration(cfg.ConfigProvider.Git.PollInterval) != 60*time.Second {
		t.Errorf("default ConfigProvider.Git.PollInterval = %v, want 60s", time.Duration(cfg.ConfigProvider.Git.PollInterval))
	}
	if cfg.LogLevel != "info" {
		t.Errorf("default LogLevel = %q, want %q", cfg.LogLevel, "info")
	}
	if cfg.Deployment.MaxRetries != 3 {
		t.Errorf("default Deployment.MaxRetries = %d, want 3", cfg.Deployment.MaxRetries)
	}
	if time.Duration(cfg.Deployment.RetryBaseInterval) != 30*time.Second {
		t.Errorf("default Deployment.RetryBaseInterval = %v, want 30s", time.Duration(cfg.Deployment.RetryBaseInterval))
	}
	if cfg.Health.BindAddress != "127.0.0.1" {
		t.Errorf("default Health.BindAddress = %q, want %q", cfg.Health.BindAddress, "127.0.0.1")
	}
	if cfg.Health.Port != 9090 {
		t.Errorf("default Health.Port = %d, want 9090", cfg.Health.Port)
	}
}

func TestLoad_MissingRequiredField(t *testing.T) {
	const missingRepoURL = `
config_provider:
  type: git
  git:
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, missingRepoURL)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want an error naming the missing field")
	}
	const wantSubstring = "config_provider.git.repo_url is required"
	if got := err.Error(); !contains(got, wantSubstring) {
		t.Errorf("Load() error = %q, want it to contain %q", got, wantSubstring)
	}
}

func TestLoad_UnsupportedProviderType(t *testing.T) {
	const badType = `
config_provider:
  type: subversion
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, badType)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want an error naming the unsupported type")
	}
	const wantSubstring = `config_provider.type "subversion" is not a supported config provider type`
	if got := err.Error(); !contains(got, wantSubstring) {
		t.Errorf("Load() error = %q, want it to contain %q", got, wantSubstring)
	}
}

func TestLoad_MalformedYAML(t *testing.T) {
	path := writeTempConfig(t, "config_provider: [this is not, valid: yaml")

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want a YAML parse error")
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yml"))
	if err == nil {
		t.Fatal("Load() returned nil error, want a file-not-found error")
	}
}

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

Run: `go test ./internal/config/...`
Expected: FAIL — `config.Load` undefined (package doesn't exist yet).

- [ ] **Step 4: Implement the config package**

```go
// internal/config/config.go
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration wraps time.Duration so it can be unmarshalled from YAML strings
// like "60s", matching the format used throughout agent.yml.
type Duration time.Duration

func (d *Duration) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var raw string
	if err := unmarshal(&raw); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// AgentConfig is the schema for /etc/homestead/agent.yml (technical-design.md Section 4.3).
type AgentConfig struct {
	ConfigProvider ConfigProviderConfig `yaml:"config_provider"`
	SecretProvider SecretProviderConfig `yaml:"secret_provider"`
	StateStore     StateStoreConfig     `yaml:"state_store"`
	LogLevel       string               `yaml:"log_level"`
	Deployment     DeploymentConfig     `yaml:"deployment"`
	Health         HealthConfig         `yaml:"health"`
}

type ConfigProviderConfig struct {
	Type string    `yaml:"type"`
	Git  GitConfig `yaml:"git"`
}

type GitConfig struct {
	RepoURL      string   `yaml:"repo_url"`
	Branch       string   `yaml:"branch"`
	LocalPath    string   `yaml:"local_path"`
	SSHKeyPath   string   `yaml:"ssh_key_path"`
	PollInterval Duration `yaml:"poll_interval"`
}

type SecretProviderConfig struct {
	Type      string          `yaml:"type"`
	Infisical InfisicalConfig `yaml:"infisical"`
}

type InfisicalConfig struct {
	URL string `yaml:"url"`
}

type StateStoreConfig struct {
	Type     string         `yaml:"type"`
	Postgres PostgresConfig `yaml:"postgres"`
}

// PostgresConfig currently has no fields of its own: the connection string
// (POSTGRES_DSN) is a bootstrap credential read from the environment
// (Section 5.3), never from agent.yml.
type PostgresConfig struct{}

type DeploymentConfig struct {
	MaxRetries        int      `yaml:"max_retries"`
	RetryBaseInterval Duration `yaml:"retry_base_interval"`
}

type HealthConfig struct {
	BindAddress string `yaml:"bind_address"`
	Port        int    `yaml:"port"`
}

// Load reads, parses, defaults, and validates the agent config file at path.
func Load(path string) (*AgentConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading agent config %s: %w", path, err)
	}

	var cfg AgentConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing agent config %s: %w", path, err)
	}

	cfg.applyDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating agent config %s: %w", path, err)
	}

	return &cfg, nil
}

func (c *AgentConfig) applyDefaults() {
	if c.ConfigProvider.Git.Branch == "" {
		c.ConfigProvider.Git.Branch = "main"
	}
	if c.ConfigProvider.Git.PollInterval == 0 {
		c.ConfigProvider.Git.PollInterval = Duration(60 * time.Second)
	}
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if c.Deployment.MaxRetries == 0 {
		c.Deployment.MaxRetries = 3
	}
	if c.Deployment.RetryBaseInterval == 0 {
		c.Deployment.RetryBaseInterval = Duration(30 * time.Second)
	}
	if c.Health.BindAddress == "" {
		c.Health.BindAddress = "127.0.0.1"
	}
	if c.Health.Port == 0 {
		c.Health.Port = 9090
	}
}

// Validate returns a descriptive error naming the first invalid or missing
// field, so a misconfigured deployment fails loudly and actionably rather
// than with a stack trace (Milestone 1 acceptance criteria).
func (c *AgentConfig) Validate() error {
	if c.ConfigProvider.Type == "" {
		return fmt.Errorf("config_provider.type is required")
	}
	switch c.ConfigProvider.Type {
	case "git":
		if c.ConfigProvider.Git.RepoURL == "" {
			return fmt.Errorf("config_provider.git.repo_url is required")
		}
		if c.ConfigProvider.Git.LocalPath == "" {
			return fmt.Errorf("config_provider.git.local_path is required")
		}
		if c.ConfigProvider.Git.SSHKeyPath == "" {
			return fmt.Errorf("config_provider.git.ssh_key_path is required")
		}
	default:
		return fmt.Errorf("config_provider.type %q is not a supported config provider type", c.ConfigProvider.Type)
	}

	if c.SecretProvider.Type == "" {
		return fmt.Errorf("secret_provider.type is required")
	}
	switch c.SecretProvider.Type {
	case "infisical":
		if c.SecretProvider.Infisical.URL == "" {
			return fmt.Errorf("secret_provider.infisical.url is required")
		}
	default:
		return fmt.Errorf("secret_provider.type %q is not a supported secret provider type", c.SecretProvider.Type)
	}

	if c.StateStore.Type == "" {
		return fmt.Errorf("state_store.type is required")
	}
	if c.StateStore.Type != "postgres" {
		return fmt.Errorf("state_store.type %q is not a supported state store type", c.StateStore.Type)
	}

	return nil
}
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/config/...`
Expected: PASS (all six tests).

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/config/config.go internal/config/config_test.go
git commit -m "feat: add agent.yml schema, loader, and validation"
```

---

### Task 3: Bootstrap Credential Env Var Validation

**Files:**
- Create: `internal/config/bootstrap.go`
- Test: `internal/config/bootstrap_test.go`

**Interfaces:**
- Consumes: nothing from Task 2.
- Produces: `func ValidateBootstrapEnv(getenv func(string) string) error`. Consumed by `main.go` in Task 8.

- [ ] **Step 1: Write the failing tests**

```go
// internal/config/bootstrap_test.go
package config

import "testing"

func fakeEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestValidateBootstrapEnv_AllPresent(t *testing.T) {
	getenv := fakeEnv(map[string]string{
		"INFISICAL_CLIENT_ID":     "client-id",
		"INFISICAL_CLIENT_SECRET": "client-secret",
		"POSTGRES_DSN":            "postgres://homestead@localhost/homestead",
	})

	if err := ValidateBootstrapEnv(getenv); err != nil {
		t.Fatalf("ValidateBootstrapEnv() returned unexpected error: %v", err)
	}
}

func TestValidateBootstrapEnv_MissingOne(t *testing.T) {
	getenv := fakeEnv(map[string]string{
		"INFISICAL_CLIENT_ID": "client-id",
		"POSTGRES_DSN":        "postgres://homestead@localhost/homestead",
	})

	err := ValidateBootstrapEnv(getenv)
	if err == nil {
		t.Fatal("ValidateBootstrapEnv() returned nil error, want an error naming INFISICAL_CLIENT_SECRET")
	}
	const want = "INFISICAL_CLIENT_SECRET"
	if got := err.Error(); !contains(got, want) {
		t.Errorf("ValidateBootstrapEnv() error = %q, want it to contain %q", got, want)
	}
}

func TestValidateBootstrapEnv_MissingAll(t *testing.T) {
	getenv := fakeEnv(map[string]string{})

	err := ValidateBootstrapEnv(getenv)
	if err == nil {
		t.Fatal("ValidateBootstrapEnv() returned nil error, want an error naming all three variables")
	}
	for _, want := range []string{"INFISICAL_CLIENT_ID", "INFISICAL_CLIENT_SECRET", "POSTGRES_DSN"} {
		if got := err.Error(); !contains(got, want) {
			t.Errorf("ValidateBootstrapEnv() error = %q, want it to contain %q", got, want)
		}
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/config/... -run TestValidateBootstrapEnv`
Expected: FAIL — `ValidateBootstrapEnv` undefined.

- [ ] **Step 3: Implement**

```go
// internal/config/bootstrap.go
package config

import (
	"fmt"
	"strings"
)

// requiredBootstrapEnvVars are the only credentials the agent reads directly
// from the OS environment (Section 5.3) — every other credential flows
// through a SecretProvider.
var requiredBootstrapEnvVars = []string{
	"INFISICAL_CLIENT_ID",
	"INFISICAL_CLIENT_SECRET",
	"POSTGRES_DSN",
}

// ValidateBootstrapEnv confirms every bootstrap credential env var is set.
// getenv is injected (rather than calling os.Getenv directly) so tests don't
// depend on process-global environment state.
func ValidateBootstrapEnv(getenv func(string) string) error {
	var missing []string
	for _, name := range requiredBootstrapEnvVars {
		if getenv(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required bootstrap environment variable(s): %s", strings.Join(missing, ", "))
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/config/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/config/bootstrap.go internal/config/bootstrap_test.go
git commit -m "feat: validate bootstrap credential environment variables"
```

---

### Task 4: Manifest Placeholder Type

**Files:**
- Create: `internal/manifest/manifest.go`

**Interfaces:**
- Produces: `type Manifest struct{}` — consumed by `internal/providers/config.ConfigProvider` in Task 5. Replaced with the full schema in Milestone 2; this milestone only needs the type to exist so the interface compiles.

- [ ] **Step 1: Create the placeholder type**

```go
// internal/manifest/manifest.go
package manifest

// Manifest is a placeholder for the full Homestead manifest schema
// (stacks + database_clusters). It exists in Milestone 1 only so that
// ConfigProvider.Fetch has a concrete return type to compile against.
// The full schema — including the nested databases[].access[] structure —
// is defined in Milestone 2 (technical-design.md Section 9.2).
type Manifest struct{}
```

- [ ] **Step 2: Verify it builds**

Run: `go build ./internal/manifest/...`
Expected: builds with no errors.

- [ ] **Step 3: Commit**

```bash
git add internal/manifest/manifest.go
git commit -m "feat: add placeholder Manifest type"
```

---

### Task 5: ConfigProvider, SecretProvider, and LogStore Interfaces

**Files:**
- Create: `internal/providers/config/provider.go`
- Test: `internal/providers/config/provider_test.go`
- Create: `internal/providers/secret/provider.go`
- Test: `internal/providers/secret/provider_test.go`
- Create: `internal/providers/log/provider.go`
- Test: `internal/providers/log/provider_test.go`

**Interfaces:**
- Consumes: `manifest.Manifest` (Task 4).
- Produces: `configprovider.ConfigProvider`, `secret.SecretProvider`, `log.LogStore`, `log.LogEntry` — consumed by the factory in Task 7 and by later milestones' implementations.

- [ ] **Step 1: Write the interface + compile-time-fake test for ConfigProvider**

```go
// internal/providers/config/provider.go
package config

import (
	"context"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// ConfigProvider reads the deployment manifest from the configured source.
type ConfigProvider interface {
	// Fetch returns the current manifest and its content hash.
	// If hash equals lastHash, the manifest is unchanged: returns (nil, lastHash, nil).
	// Implementations must validate git and any other required dependencies on first call.
	Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error)
}
```

```go
// internal/providers/config/provider_test.go
package config

import (
	"context"
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// fakeConfigProvider exists only to confirm ConfigProvider's method set is
// satisfiable as declared; it is not used by any other test.
type fakeConfigProvider struct{}

func (fakeConfigProvider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error) {
	return nil, lastHash, nil
}

var _ ConfigProvider = fakeConfigProvider{}

func TestFakeConfigProvider_UnchangedReturnsLastHash(t *testing.T) {
	var p ConfigProvider = fakeConfigProvider{}
	m, hash, err := p.Fetch(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("Fetch() returned unexpected error: %v", err)
	}
	if m != nil {
		t.Errorf("Fetch() manifest = %v, want nil for an unchanged fetch", m)
	}
	if hash != "abc123" {
		t.Errorf("Fetch() hash = %q, want %q", hash, "abc123")
	}
}
```

- [ ] **Step 2: Write the interface + test for SecretProvider**

```go
// internal/providers/secret/provider.go
package secret

import "context"

// SecretProvider retrieves secret values by key at deploy time.
type SecretProvider interface {
	// GetSecrets retrieves all requested keys from the given project in a single call.
	// Returns a map of env var name to secret value.
	GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error)

	// SetSecret writes a single key/value pair to the given project, creating or
	// overwriting it. Used by the database cluster provisioning pipeline (Section 12)
	// to store generated per-consumer database credentials. Not used for any other
	// purpose — the agent does not otherwise write to the secret store.
	SetSecret(ctx context.Context, projectRef string, key string, value string) error
}
```

```go
// internal/providers/secret/provider_test.go
package secret

import (
	"context"
	"testing"
)

// fakeSecretProvider exists only to confirm SecretProvider's method set is
// satisfiable as declared.
type fakeSecretProvider struct {
	stored map[string]string
}

func (f *fakeSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, k := range keys {
		result[k] = f.stored[projectRef+"/"+k]
	}
	return result, nil
}

func (f *fakeSecretProvider) SetSecret(ctx context.Context, projectRef string, key string, value string) error {
	if f.stored == nil {
		f.stored = make(map[string]string)
	}
	f.stored[projectRef+"/"+key] = value
	return nil
}

var _ SecretProvider = (*fakeSecretProvider)(nil)

func TestFakeSecretProvider_SetThenGet(t *testing.T) {
	var p SecretProvider = &fakeSecretProvider{}
	ctx := context.Background()

	if err := p.SetSecret(ctx, "myproject", "API_KEY", "shh"); err != nil {
		t.Fatalf("SetSecret() returned unexpected error: %v", err)
	}

	got, err := p.GetSecrets(ctx, "myproject", []string{"API_KEY"})
	if err != nil {
		t.Fatalf("GetSecrets() returned unexpected error: %v", err)
	}
	if got["API_KEY"] != "shh" {
		t.Errorf("GetSecrets()[API_KEY] = %q, want %q", got["API_KEY"], "shh")
	}
}
```

- [ ] **Step 3: Write the interface + test for LogStore**

```go
// internal/providers/log/provider.go
package log

import (
	"context"
	"time"
)

// LogEntry is a single line of captured container log output.
type LogEntry struct {
	Timestamp time.Time
	Stream    string // "stdout" or "stderr"
	Message   string
}

// LogStore collects and stores container log output. Phase 3 — not
// implemented in Phase 1; this interface is defined now so the package
// layout (Section 4.5) is stable, but nothing calls it yet.
type LogStore interface {
	Write(ctx context.Context, serviceID string, entries []LogEntry) error
}
```

```go
// internal/providers/log/provider_test.go
package log

import (
	"context"
	"testing"
	"time"
)

// fakeLogStore exists only to confirm LogStore's method set is satisfiable
// as declared.
type fakeLogStore struct {
	written map[string][]LogEntry
}

func (f *fakeLogStore) Write(ctx context.Context, serviceID string, entries []LogEntry) error {
	if f.written == nil {
		f.written = make(map[string][]LogEntry)
	}
	f.written[serviceID] = append(f.written[serviceID], entries...)
	return nil
}

var _ LogStore = (*fakeLogStore)(nil)

func TestFakeLogStore_Write(t *testing.T) {
	var s LogStore = &fakeLogStore{}
	entry := LogEntry{Timestamp: time.Now(), Stream: "stdout", Message: "hello"}

	if err := s.Write(context.Background(), "api", []LogEntry{entry}); err != nil {
		t.Fatalf("Write() returned unexpected error: %v", err)
	}
}
```

- [ ] **Step 4: Run all three test packages to verify they pass**

Run: `go test ./internal/providers/config/... ./internal/providers/secret/... ./internal/providers/log/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/providers/config internal/providers/secret internal/providers/log
git commit -m "feat: define ConfigProvider, SecretProvider, and LogStore interfaces"
```

---

### Task 6: StateStore Types and Interface

**Files:**
- Create: `internal/providers/state/types.go`
- Create: `internal/providers/state/store.go`
- Test: `internal/providers/state/store_test.go`

**Interfaces:**
- Produces: `Deployment`, `DeploymentStatus` (+ constants), `DeploymentOutcome`, `PipelineEvent`, `ServiceState`, `ServiceStateStatus` (+ constants), `BackupRecord`, `BackupType`/`BackupStatus` (+ constants), `StateStore` interface. Consumed by the factory in Task 7 and by Milestone 4's Postgres implementation.

- [ ] **Step 1: Write the supporting types**

These mirror the Section 8.2 schema field-for-field, so Milestone 4's Postgres implementation maps directly onto them without redefining shapes.

```go
// internal/providers/state/types.go
package state

import "time"

// DeploymentStatus mirrors the deployments.status column (Section 8.2).
type DeploymentStatus string

const (
	DeploymentStatusPending   DeploymentStatus = "pending"
	DeploymentStatusRunning   DeploymentStatus = "running"
	DeploymentStatusSucceeded DeploymentStatus = "succeeded"
	DeploymentStatusFailed    DeploymentStatus = "failed"
)

// Deployment tracks a single deployment attempt for a service.
type Deployment struct {
	StackName    string
	ServiceName  string
	ManifestHash string
	Image        string
	Status       DeploymentStatus
	RetryCount   int
	StartedAt    time.Time
	CompletedAt  *time.Time
}

// DeploymentOutcome is passed to UpdateDeployment when a deployment finishes.
type DeploymentOutcome struct {
	RetryCount  int
	CompletedAt time.Time
	Error       string
}

// PipelineEvent is a single event within a deployment (e.g. "fetching secrets").
type PipelineEvent struct {
	EventType  string
	Message    string
	Metadata   map[string]interface{}
	OccurredAt time.Time
}

// ServiceStateStatus mirrors the service_state.status column (Section 8.2).
type ServiceStateStatus string

const (
	ServiceStateStatusRunning  ServiceStateStatus = "running"
	ServiceStateStatusDegraded ServiceStateStatus = "degraded"
	ServiceStateStatusStopped  ServiceStateStatus = "stopped"
)

// ServiceState records the current live state of a deployed service.
type ServiceState struct {
	StackName      string
	ServiceName    string
	CurrentImage   string
	Status         ServiceStateStatus
	LastDeployedAt *time.Time
}

// BackupType mirrors the backup_records.backup_type column (Section 8.2).
type BackupType string

const (
	BackupTypeScheduled BackupType = "scheduled"
	BackupTypePreDeploy BackupType = "pre-deploy"
)

// BackupStatus mirrors the backup_records.status column (Section 8.2).
type BackupStatus string

const (
	BackupStatusSucceeded BackupStatus = "succeeded"
	BackupStatusFailed    BackupStatus = "failed"
)

// BackupRecord records a backup job outcome. Always keyed by cluster name —
// backups operate at cluster granularity (Section 12.5), never per logical
// database or app-stack.
type BackupRecord struct {
	ClusterName  string
	BackupType   BackupType
	Status       BackupStatus
	Destination  string
	SizeBytes    *int64
	ErrorMessage string
	StartedAt    time.Time
	CompletedAt  *time.Time
}
```

- [ ] **Step 2: Write the interface**

```go
// internal/providers/state/store.go
package state

import "context"

// StateStore persists deployment events and pipeline state.
type StateStore interface {
	RecordDeployment(ctx context.Context, d Deployment) (id string, err error)
	UpdateDeployment(ctx context.Context, id string, status DeploymentStatus, outcome *DeploymentOutcome) error
	RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error
	RecordBackup(ctx context.Context, b BackupRecord) error
	UpdateServiceState(ctx context.Context, s ServiceState) error
}
```

- [ ] **Step 3: Write the compile-time-fake test**

```go
// internal/providers/state/store_test.go
package state

import (
	"context"
	"fmt"
	"testing"
)

// fakeStateStore exists only to confirm StateStore's method set is
// satisfiable as declared; it also doubles as a usable in-memory test double
// for later milestones.
type fakeStateStore struct {
	deployments   map[string]Deployment
	events        map[string][]PipelineEvent
	backups       []BackupRecord
	serviceStates map[string]ServiceState
	nextID        int
}

func newFakeStateStore() *fakeStateStore {
	return &fakeStateStore{
		deployments:   make(map[string]Deployment),
		events:        make(map[string][]PipelineEvent),
		serviceStates: make(map[string]ServiceState),
	}
}

func (f *fakeStateStore) RecordDeployment(ctx context.Context, d Deployment) (string, error) {
	f.nextID++
	id := fmt.Sprintf("deployment-%d", f.nextID)
	f.deployments[id] = d
	return id, nil
}

func (f *fakeStateStore) UpdateDeployment(ctx context.Context, id string, status DeploymentStatus, outcome *DeploymentOutcome) error {
	d, ok := f.deployments[id]
	if !ok {
		return fmt.Errorf("no deployment with id %q", id)
	}
	d.Status = status
	if outcome != nil {
		d.RetryCount = outcome.RetryCount
		d.CompletedAt = &outcome.CompletedAt
	}
	f.deployments[id] = d
	return nil
}

func (f *fakeStateStore) RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error {
	f.events[deploymentID] = append(f.events[deploymentID], event)
	return nil
}

func (f *fakeStateStore) RecordBackup(ctx context.Context, b BackupRecord) error {
	f.backups = append(f.backups, b)
	return nil
}

func (f *fakeStateStore) UpdateServiceState(ctx context.Context, s ServiceState) error {
	f.serviceStates[s.StackName+"/"+s.ServiceName] = s
	return nil
}

var _ StateStore = (*fakeStateStore)(nil)

func TestFakeStateStore_RecordAndUpdateDeployment(t *testing.T) {
	store := newFakeStateStore()
	ctx := context.Background()

	id, err := store.RecordDeployment(ctx, Deployment{
		StackName:   "api",
		ServiceName: "web",
		Status:      DeploymentStatusPending,
	})
	if err != nil {
		t.Fatalf("RecordDeployment() returned unexpected error: %v", err)
	}

	if err := store.UpdateDeployment(ctx, id, DeploymentStatusSucceeded, &DeploymentOutcome{RetryCount: 1}); err != nil {
		t.Fatalf("UpdateDeployment() returned unexpected error: %v", err)
	}

	if got := store.deployments[id].Status; got != DeploymentStatusSucceeded {
		t.Errorf("deployment status = %q, want %q", got, DeploymentStatusSucceeded)
	}

	if err := store.UpdateDeployment(ctx, "does-not-exist", DeploymentStatusFailed, nil); err == nil {
		t.Error("UpdateDeployment() with unknown id returned nil error, want an error")
	}
}

func TestFakeStateStore_RecordEventAndBackup(t *testing.T) {
	store := newFakeStateStore()
	ctx := context.Background()

	if err := store.RecordEvent(ctx, "deployment-1", PipelineEvent{EventType: "fetching_secrets", Message: "fetching secrets"}); err != nil {
		t.Fatalf("RecordEvent() returned unexpected error: %v", err)
	}
	if len(store.events["deployment-1"]) != 1 {
		t.Errorf("events[deployment-1] has %d entries, want 1", len(store.events["deployment-1"]))
	}

	if err := store.RecordBackup(ctx, BackupRecord{ClusterName: "myapp", BackupType: BackupTypeScheduled, Status: BackupStatusSucceeded}); err != nil {
		t.Fatalf("RecordBackup() returned unexpected error: %v", err)
	}
	if len(store.backups) != 1 {
		t.Errorf("backups has %d entries, want 1", len(store.backups))
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/state/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/providers/state
git commit -m "feat: define StateStore interface and Section 8.2 schema types"
```

---

### Task 7: Provider Factory Skeleton

**Files:**
- Create: `internal/providers/factory.go`
- Test: `internal/providers/factory_test.go`

**Interfaces:**
- Consumes: `configprovider.ConfigProvider` (Task 5), `secret.SecretProvider` (Task 5), `state.StateStore` (Task 6).
- Produces: `type Registry struct{...}`, `NewRegistry()`, `Register{ConfigProvider,SecretProvider,StateStore}()`, `New{ConfigProvider,SecretProvider,StateStore}()`. Milestones 2/5/4 register their real implementations against this `Registry`; nothing calls these constructors from `main.go` yet since no implementations exist (Task 8's `main.go` only constructs the `Registry`, empty).

- [ ] **Step 1: Write the failing tests**

```go
// internal/providers/factory_test.go
package providers

import (
	"context"
	"testing"

	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

type stubConfigProvider struct{}

func (stubConfigProvider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error) {
	return nil, lastHash, nil
}

func TestRegistry_NewConfigProvider_Unregistered(t *testing.T) {
	r := NewRegistry()
	_, err := r.NewConfigProvider("git", nil)
	if err == nil {
		t.Fatal("NewConfigProvider() returned nil error for an unregistered type, want an error")
	}
}

func TestRegistry_NewConfigProvider_Registered(t *testing.T) {
	r := NewRegistry()
	r.RegisterConfigProvider("git", func(rawConfig map[string]interface{}) (configprovider.ConfigProvider, error) {
		return stubConfigProvider{}, nil
	})

	p, err := r.NewConfigProvider("git", nil)
	if err != nil {
		t.Fatalf("NewConfigProvider() returned unexpected error: %v", err)
	}
	if p == nil {
		t.Fatal("NewConfigProvider() returned nil provider")
	}
}

func TestRegistry_NewSecretProvider_Unregistered(t *testing.T) {
	r := NewRegistry()
	_, err := r.NewSecretProvider("infisical", nil)
	if err == nil {
		t.Fatal("NewSecretProvider() returned nil error for an unregistered type, want an error")
	}
}

func TestRegistry_NewStateStore_Unregistered(t *testing.T) {
	r := NewRegistry()
	_, err := r.NewStateStore("postgres", nil)
	if err == nil {
		t.Fatal("NewStateStore() returned nil error for an unregistered type, want an error")
	}
}

var _ state.StateStore // referenced to keep the import used until Milestone 4 registers a real factory
var _ secret.SecretProvider
```

Note: the two `var _` lines above only exist to keep the `state` and `secret` imports used before `factory.go` exists. Step 4 below removes both the lines and their imports once the real tests (`TestRegistry_NewSecretProvider_Unregistered`, `TestRegistry_NewStateStore_Unregistered`) are the only things exercising those types — those tests call methods on `Registry` and don't reference `state.StateStore`/`secret.SecretProvider` by name, so the imports must go too, not just the `var _` lines.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/...`
Expected: FAIL — `providers` package/`Registry`/`NewRegistry` undefined.

- [ ] **Step 3: Implement the factory skeleton**

```go
// internal/providers/factory.go
package providers

import (
	"fmt"

	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// ConfigProviderFactory constructs a ConfigProvider from its provider-specific
// raw YAML config (the map under config_provider.<type> in agent.yml).
type ConfigProviderFactory func(rawConfig map[string]interface{}) (configprovider.ConfigProvider, error)

// SecretProviderFactory constructs a SecretProvider from its provider-specific raw config.
type SecretProviderFactory func(rawConfig map[string]interface{}) (secret.SecretProvider, error)

// StateStoreFactory constructs a StateStore from its provider-specific raw config.
type StateStoreFactory func(rawConfig map[string]interface{}) (state.StateStore, error)

// Registry selects and constructs provider implementations by the "type"
// field in agent.yml (Section 5.2). Adding a new implementation requires
// only registering a factory here — no changes to agent core logic.
type Registry struct {
	configProviders map[string]ConfigProviderFactory
	secretProviders map[string]SecretProviderFactory
	stateStores     map[string]StateStoreFactory
}

// NewRegistry returns an empty Registry. Later milestones call Register* on
// it during startup before any New* constructor is used.
func NewRegistry() *Registry {
	return &Registry{
		configProviders: make(map[string]ConfigProviderFactory),
		secretProviders: make(map[string]SecretProviderFactory),
		stateStores:     make(map[string]StateStoreFactory),
	}
}

func (r *Registry) RegisterConfigProvider(providerType string, factory ConfigProviderFactory) {
	r.configProviders[providerType] = factory
}

func (r *Registry) RegisterSecretProvider(providerType string, factory SecretProviderFactory) {
	r.secretProviders[providerType] = factory
}

func (r *Registry) RegisterStateStore(providerType string, factory StateStoreFactory) {
	r.stateStores[providerType] = factory
}

func (r *Registry) NewConfigProvider(providerType string, rawConfig map[string]interface{}) (configprovider.ConfigProvider, error) {
	factory, ok := r.configProviders[providerType]
	if !ok {
		return nil, fmt.Errorf("no config provider registered for type %q", providerType)
	}
	return factory(rawConfig)
}

func (r *Registry) NewSecretProvider(providerType string, rawConfig map[string]interface{}) (secret.SecretProvider, error) {
	factory, ok := r.secretProviders[providerType]
	if !ok {
		return nil, fmt.Errorf("no secret provider registered for type %q", providerType)
	}
	return factory(rawConfig)
}

func (r *Registry) NewStateStore(providerType string, rawConfig map[string]interface{}) (state.StateStore, error) {
	factory, ok := r.stateStores[providerType]
	if !ok {
		return nil, fmt.Errorf("no state store registered for type %q", providerType)
	}
	return factory(rawConfig)
}
```

- [ ] **Step 4: Remove the unused-import placeholders from the test file**

Delete the two `var _ state.StateStore` / `var _ secret.SecretProvider` lines added in Step 1, and delete the now-unused `"github.com/outoforbitdev/homestead/internal/providers/secret"` and `"github.com/outoforbitdev/homestead/internal/providers/state"` imports alongside them (Go fails the build on unused imports). Re-run:

Run: `go test ./internal/providers/...`
Expected: PASS (all four tests).

- [ ] **Step 5: Commit**

```bash
git add internal/providers/factory.go internal/providers/factory_test.go
git commit -m "feat: add provider factory registry skeleton"
```

---

### Task 8: Tool Presence Check

**Files:**
- Create: `internal/agent/tools.go`
- Test: `internal/agent/tools_test.go`

**Interfaces:**
- Produces: `func CheckToolsPresent(lookPath func(string) (string, error)) error`. Consumed by `main.go` in Task 9.

- [ ] **Step 1: Write the failing tests**

```go
// internal/agent/tools_test.go
package agent

import (
	"errors"
	"testing"
)

func fakeLookPath(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if path, ok := found[name]; ok {
			return path, nil
		}
		return "", errors.New("executable file not found in $PATH")
	}
}

func TestCheckToolsPresent_AllFound(t *testing.T) {
	lookPath := fakeLookPath(map[string]string{
		"git":    "/usr/bin/git",
		"docker": "/usr/local/bin/docker",
	})

	if err := CheckToolsPresent(lookPath); err != nil {
		t.Fatalf("CheckToolsPresent() returned unexpected error: %v", err)
	}
}

func TestCheckToolsPresent_MissingOne(t *testing.T) {
	lookPath := fakeLookPath(map[string]string{
		"git": "/usr/bin/git",
	})

	err := CheckToolsPresent(lookPath)
	if err == nil {
		t.Fatal("CheckToolsPresent() returned nil error, want an error naming docker")
	}
	if got := err.Error(); !contains(got, "docker") {
		t.Errorf("CheckToolsPresent() error = %q, want it to contain %q", got, "docker")
	}
}

func TestCheckToolsPresent_MissingAll(t *testing.T) {
	err := CheckToolsPresent(fakeLookPath(map[string]string{}))
	if err == nil {
		t.Fatal("CheckToolsPresent() returned nil error, want an error naming git and docker")
	}
	for _, want := range []string{"git", "docker"} {
		if got := err.Error(); !contains(got, want) {
			t.Errorf("CheckToolsPresent() error = %q, want it to contain %q", got, want)
		}
	}
}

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

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/agent/...`
Expected: FAIL — `CheckToolsPresent` undefined.

- [ ] **Step 3: Implement**

```go
// internal/agent/tools.go
package agent

import (
	"fmt"
	"strings"
)

// requiredTools are the external binaries the agent shells out to. Docker
// Swarm milestones (Milestone 6+) rely on "docker"; the Git config provider
// (Milestone 2) relies on "git". Both are checked together here per
// technical-design.md Section 4.4 step 3, which folds the docker check in
// alongside the git check already established at this point in the plan.
var requiredTools = []string{"git", "docker"}

// CheckToolsPresent confirms every required external tool is on PATH.
// lookPath is injected (rather than calling exec.LookPath directly) so
// tests don't depend on the real host's installed tools.
func CheckToolsPresent(lookPath func(string) (string, error)) error {
	var missing []string
	for _, tool := range requiredTools {
		if _, err := lookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("required tool(s) not found on PATH: %s", strings.Join(missing, ", "))
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/agent/...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools.go internal/agent/tools_test.go
git commit -m "feat: validate required external tools are on PATH"
```

---

### Task 9: Wire main.go

**Files:**
- Modify: `cmd/agent/main.go`

**Interfaces:**
- Consumes: `config.Load` (Task 2), `config.ValidateBootstrapEnv` (Task 3), `agent.CheckToolsPresent` (Task 8).
- Produces: the running agent process the acceptance criteria are checked against.

- [ ] **Step 1: Replace main.go with the full startup sequence**

```go
// cmd/agent/main.go
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/outoforbitdev/homestead/internal/agent"
	agentconfig "github.com/outoforbitdev/homestead/internal/config"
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

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Println("homestead: agent running")
	<-ctx.Done()
	log.Println("homestead: shutdown signal received, exiting")
}
```

Note: nothing in this milestone constructs a `providers.Registry` from `main.go` yet — there's nothing to register until Milestone 2 (config provider), Milestone 4 (state store), and Milestone 5 (secret provider) land. `providers.NewRegistry()` and its `Register*`/`New*` methods exist now (Task 7) so those milestones only add a registration call and a constructor call here, not new plumbing.

- [ ] **Step 2: Verify it builds and the full test suite passes**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./...`
Expected: builds cleanly, `go vet` reports nothing, `gofmt -l .` prints no filenames (nothing unformatted), all tests pass.

- [ ] **Step 3: Manual smoke test — missing config file**

Run: `go run ./cmd/agent -config /nonexistent/agent.yml`
Expected: exits non-zero, prints a message containing `reading agent config /nonexistent/agent.yml`.

- [ ] **Step 4: Manual smoke test — invalid config (missing required field)**

```bash
cat <<'EOF' > /tmp/bad-agent.yml
config_provider:
  type: git
  git:
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519
secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com
state_store:
  type: postgres
EOF
go run ./cmd/agent -config /tmp/bad-agent.yml
```
Expected: exits non-zero, message contains `config_provider.git.repo_url is required`.

- [ ] **Step 5: Manual smoke test — valid config, missing bootstrap env vars**

```bash
cat <<'EOF' > /tmp/good-agent.yml
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /tmp/homestead-config
    ssh_key_path: /etc/homestead/ssh/id_ed25519
secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com
state_store:
  type: postgres
EOF
go run ./cmd/agent -config /tmp/good-agent.yml
```
Expected: exits non-zero, message contains `missing required bootstrap environment variable(s): INFISICAL_CLIENT_ID, INFISICAL_CLIENT_SECRET, POSTGRES_DSN`.

- [ ] **Step 6: Manual smoke test — valid config and env vars, stays running**

```bash
INFISICAL_CLIENT_ID=x INFISICAL_CLIENT_SECRET=y POSTGRES_DSN=postgres://x go run ./cmd/agent -config /tmp/good-agent.yml &
sleep 2
kill -TERM %1
wait
```
Expected: prints `homestead: agent running`, keeps running until the `SIGTERM`, then prints `homestead: shutdown signal received, exiting` and exits 0.

- [ ] **Step 7: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat: wire agent startup sequence (config, bootstrap env, tool checks)"
```

---

### Task 10: Baseline Systemd Unit File

**Files:**
- Create: `deploy/systemd/homestead.service`

**Interfaces:**
- None — this is a deployment artifact, not Go code.

- [ ] **Step 1: Write the baseline unit file**

Full hardening directives (`NoNewPrivileges`, `ProtectSystem=strict`, `ReadWritePaths`, `CapabilityBoundingSet`) are deferred to Milestone 12, per the implementation plan — at this point in the plan, not every path the process touches is known yet (no config clone path or backup destination exists until Milestones 2/10).

```ini
# deploy/systemd/homestead.service
[Unit]
Description=Homestead Agent
After=docker.service
Requires=docker.service

[Service]
Type=simple
User=homestead
EnvironmentFile=/etc/homestead/secrets.env
ExecStart=/usr/local/bin/homestead-agent -config /etc/homestead/agent.yml
Restart=on-failure
RestartSec=10

[Install]
WantedBy=multi-user.target
```

- [ ] **Step 2: Validate the unit file syntax**

This repo's dev environment is macOS, which has no `systemd-analyze`. Run the syntax check on the actual target host (Linux) as part of the Milestone 1 acceptance criteria, not in this local dev loop:

```bash
sudo cp deploy/systemd/homestead.service /etc/systemd/system/homestead.service
systemd-analyze verify /etc/systemd/system/homestead.service
```
Expected (on the Linux host): no output (verification passes).

- [ ] **Step 3: Commit**

```bash
git add deploy/systemd/homestead.service
git commit -m "chore: add baseline systemd unit for the homestead agent"
```

---

### Task 11: Full-Suite Verification and Documentation Pass

**Files:**
- Modify: none (verification only), unless gaps are found.

- [ ] **Step 1: Run the full test suite and linters**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./... -v`
Expected: clean build, no vet issues, no unformatted files, all tests pass.

- [ ] **Step 2: Confirm every exported type/function has a doc comment**

Run: `go doc -all ./... | less` (or review each file created in this plan) and confirm every exported identifier (`AgentConfig`, `Load`, `Validate`, `ValidateBootstrapEnv`, `CheckToolsPresent`, `ConfigProvider`, `SecretProvider`, `StateStore`, `LogStore`, `Registry` and its methods, all `internal/providers/state` types) has a `//` doc comment starting with its name, per this project's "well-documented code" convention. Add any missing ones.

- [ ] **Step 3: Re-run the Task 9 manual smoke tests end to end**

Repeat Task 9 Steps 3–6 once more after any Step 2 doc-comment edits, to confirm nothing broke.

- [ ] **Step 4: Commit any doc-comment fixes**

```bash
git add -A
git commit -m "docs: add missing doc comments across Milestone 1 packages"
```

(Skip this commit if Step 2 found nothing to fix.)

---

## Milestone 1 Acceptance Criteria (from implementation-plan.md, verify manually on the real host)

- Installed as a systemd service with a deliberately broken `agent.yml` (missing required field), the service fails to start and `journalctl -u homestead` shows the specific missing-field error from `Validate()` — not a stack trace.
- With a valid `agent.yml` and valid bootstrap env vars present in `/etc/homestead/secrets.env`, the service starts and stays running, and `systemctl status homestead` shows it active.
