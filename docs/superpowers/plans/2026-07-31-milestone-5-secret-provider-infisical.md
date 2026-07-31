# Milestone 5: Secret Provider (Infisical) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The agent authenticates to Infisical via Machine Identity (Universal Auth), fetches secrets for a project/environment in a single batched request, can write a secret (for later use by Milestone 9), and reports Infisical reachability on `/status`.

**Architecture:** A hand-rolled, dependency-free `net/http`/`encoding/json` REST client (`internal/providers/secret/infisical/client.go`) implements the four raw Infisical API calls (login, list secrets, create secret, update secret). A provider layer on top (`provider.go`) implements the project's `secret.SecretProvider` interface, owning token caching/refresh and exposing `Ping` for reachability checks. `internal/health` gains a third dependency (`secret_provider`) in its `/status` aggregation, mirroring the existing `state_store` pattern exactly. `cmd/agent/main.go` wires the new provider in via the existing `Registry`, and adds a temporary, env-var-gated debug hook that fetches secrets each poll tick and logs metadata only (never values), satisfying this milestone's acceptance criteria without adding a permanent field to `agent.yml`.

**Tech Stack:** Go stdlib only (`net/http`, `encoding/json`, `net/url`, `context`, `sync`, `time`) — no new third-party dependencies. Existing project libraries (`gopkg.in/yaml.v3`) untouched.

## Global Constraints

- No new third-party dependencies. The official `github.com/infisical/go-sdk` is explicitly rejected (pulls in AWS/GCP/OCI/gRPC/OpenTelemetry for unused auth methods) — user-confirmed decision.
- `InfisicalConfig` gains `Environment string` (yaml key `environment`), defaulting to `"prod"` when unset — user-confirmed decision.
- `SetSecret` must be implemented now (per implementation-plan.md line 143) even though nothing calls it until Milestone 9. Semantics: try create (`POST`), fall back to update (`PATCH`) on any create failure — Infisical's documented API has no native upsert endpoint.
- The agent never writes to a service's own declared `secret_project` (technical-design.md Section 7.3) — not applicable to any code in this milestone (no caller exists yet), but must not be violated by any example/debug code added here.
- Secrets are held in memory only for the duration they're needed, never logged, never written to disk (technical-design.md Section 7.2, 7.4).
- The debug secret-fetch hook required by this milestone's acceptance criteria must be temporary/removable and gated behind ad hoc environment variables, not a permanent `agent.yml` field (matches the pattern already used for bootstrap credentials).
- `/status` aggregation: `status` is `"degraded"` (503) if config_provider, state_store, OR secret_provider is unreachable — extends the existing two-dependency rule from Milestone 4.
- Follow existing patterns exactly: `DependencyStatus` embedding for new status structs, `Ping(ctx) error` structural interface satisfaction (no explicit type dependency from `internal/health` to `internal/providers/secret/infisical`), `Registry.RegisterSecretProvider`/`NewSecretProvider` for wiring.
- Go module floor stays at `1.24.0` (no new dependency should move it).

---

## File Structure

- `internal/config/config.go` — modify: add `Environment` field + default.
- `internal/config/config_test.go` — modify: cover the new field/default.
- `internal/providers/secret/infisical/client.go` — create: raw HTTP client (login/listSecrets/createSecret/updateSecret).
- `internal/providers/secret/infisical/client_test.go` — create: `httptest.Server`-backed tests.
- `internal/providers/secret/infisical/provider.go` — create: token cache/refresh, `GetSecrets`, `SetSecret`, `Ping`.
- `internal/providers/secret/infisical/provider_test.go` — create: `httptest.Server`-backed tests, including token-refresh-past-expiry.
- `internal/health/status.go` — modify: add `SecretProviderStatus`, `RecordSecretProviderPoll`.
- `internal/health/handler.go` — modify: add `SecretProviderChecker`, extend `statusResponse`/`Handler`/`handleStatus`.
- `internal/health/server.go` — modify: extend `NewServer` to take and pass through a `SecretProviderChecker`.
- `internal/health/handler_test.go` — modify: add `fakeSecretProviderChecker`, update all `Handler(...)` call sites, add new tests.
- `internal/health/server_test.go` — modify: update all `NewServer(...)` call sites.
- `cmd/agent/main.go` — modify: register/construct the Infisical provider, wire into `health.NewServer`, add the debug secret-fetch hook.
- `test/e2e/main_test.go` — modify: start a shared fake Infisical server in `TestMain`.
- `test/e2e/fixtures_test.go` — modify: add fake-Infisical-server helper, extend `agentConfigOptions`/`writeAgentConfig`, extend `statusResponse`.
- `test/e2e/health_test.go` — modify: assert `secret_provider` in the healthy-status test.
- `test/e2e/secretprovider_test.go` — create: two new e2e tests (status degradation, debug hook).

---

### Task 1: Config Schema — `Environment` Field

**Files:**
- Modify: `internal/config/config.go:67-69` (the `InfisicalConfig` struct), `internal/config/config.go:118-140` (`applyDefaults`)
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces: `InfisicalConfig.Environment string` (yaml key `environment`), defaulted to `"prod"` in `applyDefaults()` when empty. Later tasks (Task 3's provider) read `cfg.SecretProvider.Infisical.Environment`.

- [ ] **Step 1: Write the failing tests**

Add to `internal/config/config_test.go`, near `TestLoad_DefaultsApplied` (the existing `minimalConfig` fixture already has a bare `secret_provider.infisical.url` with no `environment:` key, so no fixture changes are needed for this first test):

```go
func TestLoad_DefaultsApplied_InfisicalEnvironment(t *testing.T) {
	path := writeTempConfig(t, minimalConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.SecretProvider.Infisical.Environment != "prod" {
		t.Errorf("default SecretProvider.Infisical.Environment = %q, want %q", cfg.SecretProvider.Infisical.Environment, "prod")
	}
}

func TestLoad_InfisicalEnvironmentExplicitValuePreserved(t *testing.T) {
	const withEnvironment = `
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
    environment: staging

state_store:
  type: postgres
`
	path := writeTempConfig(t, withEnvironment)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.SecretProvider.Infisical.Environment != "staging" {
		t.Errorf("SecretProvider.Infisical.Environment = %q, want %q (explicit value must not be overwritten by the default)", cfg.SecretProvider.Infisical.Environment, "staging")
	}
}
```

Note: `minimalConfig` is the existing fixture used by `TestLoad_DefaultsApplied` in this file (read it if you need to confirm its exact contents — it already declares `secret_provider.type: infisical` with only `url:` set, no `environment:` key, which is exactly the "unset" case this task needs).

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/config/... -run TestLoad_DefaultsApplied_InfisicalEnvironment -v` and `go test ./internal/config/... -run TestLoad_InfisicalEnvironmentExplicitValuePreserved -v`
Expected: first FAILs with `default SecretProvider.Infisical.Environment = "", want "prod"`; second PASSes already (YAML unmarshal already round-trips unknown-to-Go-struct fields correctly once the field exists — actually this will FAIL to compile/behave until the field exists on the struct, since `environment: staging` in YAML is silently ignored by `yaml.v3` without an error when there's no matching field, so `cfg.SecretProvider.Infisical.Environment` will be `""` before Step 3, giving a clear FAIL either way).

- [ ] **Step 3: Add the field and default**

In `internal/config/config.go`, change the `InfisicalConfig` struct (lines 67-69):

```go
// InfisicalConfig is the secret_provider.infisical section of agent.yml, used
// when secret_provider.type is "infisical".
type InfisicalConfig struct {
	URL         string `yaml:"url"`
	Environment string `yaml:"environment"`
}
```

In `applyDefaults()` (inside the existing function body, after the `Health.Port` default block, i.e. after line 139's closing `}`):

```go
	if c.SecretProvider.Infisical.Environment == "" {
		c.SecretProvider.Infisical.Environment = "prod"
	}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/config/... -v`
Expected: PASS, including both new tests and every pre-existing test in the package (`TestLoad_ValidConfig`, `TestLoad_DefaultsApplied`, `TestLoad_MissingRequiredField`, `TestLoad_UnsupportedProviderType`, `TestLoad_MalformedYAML`, `TestLoad_HealthPortOutOfRange`, `TestLoad_HealthBindAddressNotLoopback`, `TestLoad_HealthBindAddressLoopbackAccepted`, `TestLoad_FileNotFound`).

- [ ] **Step 5: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go
git commit -m "feat(config): add secret_provider.infisical.environment, default prod"
```

---

### Task 2: Infisical Low-Level HTTP Client

**Files:**
- Create: `internal/providers/secret/infisical/client.go`
- Test: `internal/providers/secret/infisical/client_test.go`

**Interfaces:**
- Consumes: nothing from earlier tasks except `context`, stdlib `net/http`.
- Produces (used by Task 3's provider):
  ```go
  package infisical

  // client is a minimal, dependency-free REST client for the subset of
  // Infisical's API the agent needs: Universal Auth login, listing secrets,
  // creating a secret, and updating a secret.
  type client struct {
      baseURL    string
      httpClient *http.Client
  }

  func newClient(baseURL string) *client

  // loginResponse is the decoded body of a successful Universal Auth login.
  type loginResponse struct {
      AccessToken string
      ExpiresIn   int // seconds
  }

  func (c *client) login(ctx context.Context, clientID, clientSecret string) (loginResponse, error)

  // secretEntry is one decoded entry from a list-secrets response.
  type secretEntry struct {
      Key   string
      Value string
  }

  func (c *client) listSecrets(ctx context.Context, accessToken, projectID, environment string) ([]secretEntry, error)

  func (c *client) createSecret(ctx context.Context, accessToken, projectID, environment, key, value string) error

  func (c *client) updateSecret(ctx context.Context, accessToken, projectID, environment, key, value string) error
  ```

- [ ] **Step 1: Write the failing tests**

Create `internal/providers/secret/infisical/client_test.go`:

```go
package infisical

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_Login_ReturnsAccessTokenAndExpiry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/universal-auth/login" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decoding request body: %v", err)
		}
		if body["clientId"] != "test-client-id" || body["clientSecret"] != "test-client-secret" {
			t.Fatalf("unexpected login body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"accessToken": "fake-token",
			"expiresIn":   3600,
		})
	}))
	defer server.Close()

	c := newClient(server.URL)
	resp, err := c.login(context.Background(), "test-client-id", "test-client-secret")
	if err != nil {
		t.Fatalf("login() returned unexpected error: %v", err)
	}
	if resp.AccessToken != "fake-token" {
		t.Errorf("AccessToken = %q, want %q", resp.AccessToken, "fake-token")
	}
	if resp.ExpiresIn != 3600 {
		t.Errorf("ExpiresIn = %d, want 3600", resp.ExpiresIn)
	}
}

func TestClient_Login_NonOKStatusReturnsDescriptiveError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"invalid credentials"}`))
	}))
	defer server.Close()

	c := newClient(server.URL)
	_, err := c.login(context.Background(), "bad-id", "bad-secret")
	if err == nil {
		t.Fatal("login() returned nil error, want an error for a 401 response")
	}
}

func TestClient_ListSecrets_ReturnsDecodedEntries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v4/secrets" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer fake-token" {
			t.Errorf("Authorization header = %q, want %q", got, "Bearer fake-token")
		}
		if got := r.URL.Query().Get("projectId"); got != "proj-1" {
			t.Errorf("projectId query = %q, want %q", got, "proj-1")
		}
		if got := r.URL.Query().Get("environment"); got != "prod" {
			t.Errorf("environment query = %q, want %q", got, "prod")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"secrets": []map[string]string{
				{"secretKey": "API_KEY", "secretValue": "abc123"},
				{"secretKey": "DB_PASSWORD", "secretValue": "hunter2"},
			},
		})
	}))
	defer server.Close()

	c := newClient(server.URL)
	entries, err := c.listSecrets(context.Background(), "fake-token", "proj-1", "prod")
	if err != nil {
		t.Fatalf("listSecrets() returned unexpected error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("listSecrets() returned %d entries, want 2", len(entries))
	}
	if entries[0].Key != "API_KEY" || entries[0].Value != "abc123" {
		t.Errorf("entries[0] = %+v, want {API_KEY abc123}", entries[0])
	}
	if entries[1].Key != "DB_PASSWORD" || entries[1].Value != "hunter2" {
		t.Errorf("entries[1] = %+v, want {DB_PASSWORD hunter2}", entries[1])
	}
}

func TestClient_CreateSecret_SendsExpectedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v4/secrets/NEW_KEY" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["projectId"] != "proj-1" || body["environment"] != "prod" || body["secretValue"] != "value1" {
			t.Fatalf("unexpected create body: %+v", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	c := newClient(server.URL)
	if err := c.createSecret(context.Background(), "fake-token", "proj-1", "prod", "NEW_KEY", "value1"); err != nil {
		t.Fatalf("createSecret() returned unexpected error: %v", err)
	}
}

func TestClient_CreateSecret_NonOKStatusReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()

	c := newClient(server.URL)
	err := c.createSecret(context.Background(), "fake-token", "proj-1", "prod", "EXISTING_KEY", "value1")
	if err == nil {
		t.Fatal("createSecret() returned nil error, want an error for a 409 response")
	}
}

func TestClient_UpdateSecret_SendsExpectedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/api/v4/secrets/EXISTING_KEY" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["projectId"] != "proj-1" || body["environment"] != "prod" || body["secretValue"] != "value2" {
			t.Fatalf("unexpected update body: %+v", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	c := newClient(server.URL)
	if err := c.updateSecret(context.Background(), "fake-token", "proj-1", "prod", "EXISTING_KEY", "value2"); err != nil {
		t.Fatalf("updateSecret() returned unexpected error: %v", err)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/secret/infisical/... -v`
Expected: build FAILs (package/types don't exist yet).

- [ ] **Step 3: Write the client implementation**

Create `internal/providers/secret/infisical/client.go`:

```go
// Package infisical implements the SecretProvider interface (Section 7)
// against Infisical's REST API using only the Go standard library, since
// the official SDK pulls in AWS/GCP/OCI/gRPC/OpenTelemetry dependencies
// solely to support unused authentication methods.
package infisical

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// client is a minimal REST client for the subset of Infisical's API the
// agent needs: Universal Auth login, listing secrets, creating a secret,
// and updating a secret.
type client struct {
	baseURL    string
	httpClient *http.Client
}

// newClient returns a client targeting baseURL (e.g.
// "https://app.infisical.com" or a self-hosted instance's URL).
func newClient(baseURL string) *client {
	return &client{
		baseURL:    baseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// loginResponse is the decoded body of a successful Universal Auth login.
type loginResponse struct {
	AccessToken string `json:"accessToken"`
	ExpiresIn   int    `json:"expiresIn"`
}

// login authenticates via Universal Auth (Machine Identity client
// credentials), returning an access token and its lifetime in seconds.
func (c *client) login(ctx context.Context, clientID, clientSecret string) (loginResponse, error) {
	reqBody, err := json.Marshal(map[string]string{
		"clientId":     clientID,
		"clientSecret": clientSecret,
	})
	if err != nil {
		return loginResponse{}, fmt.Errorf("infisical: encoding login request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/auth/universal-auth/login", bytes.NewReader(reqBody))
	if err != nil {
		return loginResponse{}, fmt.Errorf("infisical: building login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return loginResponse{}, fmt.Errorf("infisical: login request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return loginResponse{}, fmt.Errorf("infisical: login failed: %s", describeErrorResponse(resp))
	}

	var out loginResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return loginResponse{}, fmt.Errorf("infisical: decoding login response: %w", err)
	}
	return out, nil
}

// secretEntry is one decoded entry from a list-secrets response.
type secretEntry struct {
	Key   string
	Value string
}

// listSecrets fetches every secret in the given project and environment in
// a single request.
func (c *client) listSecrets(ctx context.Context, accessToken, projectID, environment string) ([]secretEntry, error) {
	reqURL := fmt.Sprintf("%s/api/v4/secrets?projectId=%s&environment=%s",
		c.baseURL, url.QueryEscape(projectID), url.QueryEscape(environment))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("infisical: building list secrets request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("infisical: list secrets request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("infisical: list secrets failed: %s", describeErrorResponse(resp))
	}

	var decoded struct {
		Secrets []struct {
			SecretKey   string `json:"secretKey"`
			SecretValue string `json:"secretValue"`
		} `json:"secrets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("infisical: decoding list secrets response: %w", err)
	}

	entries := make([]secretEntry, 0, len(decoded.Secrets))
	for _, s := range decoded.Secrets {
		entries = append(entries, secretEntry{Key: s.SecretKey, Value: s.SecretValue})
	}
	return entries, nil
}

// createSecret creates a new secret. Returns an error if one already
// exists with this key (callers wanting create-or-overwrite should fall
// back to updateSecret on error, since Infisical's API has no upsert
// endpoint).
func (c *client) createSecret(ctx context.Context, accessToken, projectID, environment, key, value string) error {
	return c.writeSecret(ctx, http.MethodPost, accessToken, projectID, environment, key, value)
}

// updateSecret overwrites an existing secret's value.
func (c *client) updateSecret(ctx context.Context, accessToken, projectID, environment, key, value string) error {
	return c.writeSecret(ctx, http.MethodPatch, accessToken, projectID, environment, key, value)
}

func (c *client) writeSecret(ctx context.Context, method, accessToken, projectID, environment, key, value string) error {
	reqBody, err := json.Marshal(map[string]string{
		"projectId":   projectID,
		"environment": environment,
		"secretValue": value,
	})
	if err != nil {
		return fmt.Errorf("infisical: encoding secret write request: %w", err)
	}

	reqURL := fmt.Sprintf("%s/api/v4/secrets/%s", c.baseURL, url.PathEscape(key))
	req, err := http.NewRequestWithContext(ctx, method, reqURL, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("infisical: building secret write request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("infisical: secret write request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("infisical: secret write failed: %s", describeErrorResponse(resp))
	}
	return nil
}

// describeErrorResponse reads and summarizes a non-success response body
// for inclusion in an error message, capped to avoid logging an
// unreasonably large body.
func describeErrorResponse(resp *http.Response) string {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Sprintf("status %d: %s", resp.StatusCode, string(body))
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/secret/infisical/... -v`
Expected: PASS for all client tests.

- [ ] **Step 5: Commit**

```bash
git add internal/providers/secret/infisical/client.go internal/providers/secret/infisical/client_test.go
git commit -m "feat(infisical): add dependency-free REST client for login/secrets"
```

---

### Task 3: Infisical Provider (Token Cache/Refresh, GetSecrets, SetSecret, Ping)

**Files:**
- Create: `internal/providers/secret/infisical/provider.go`
- Test: `internal/providers/secret/infisical/provider_test.go`

**Interfaces:**
- Consumes: Task 2's `client`, `newClient`, `loginResponse`, `secretEntry`; `github.com/outoforbitdev/homestead/internal/providers/secret.SecretProvider` (the interface: `GetSecrets(ctx, projectRef string, keys []string) (map[string]string, error)`, `SetSecret(ctx, projectRef, key, value string) error`).
- Produces (used by Task 5's wiring):
  ```go
  package infisical

  // Config holds the values needed to construct a Provider: the Infisical
  // instance URL, environment slug, and Machine Identity credentials.
  type Config struct {
      URL          string
      Environment  string
      ClientID     string
      ClientSecret string
  }

  // NewProvider constructs a Provider from cfg. Does not perform any
  // network call itself — authentication happens lazily on first use.
  func NewProvider(cfg Config) *Provider

  func (p *Provider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error)
  func (p *Provider) SetSecret(ctx context.Context, projectRef string, key string, value string) error
  func (p *Provider) Ping(ctx context.Context) error
  ```
  `*Provider` structurally satisfies `secret.SecretProvider` (via `GetSecrets`/`SetSecret`) and, separately, a `Ping(ctx context.Context) error` method usable by `internal/health`'s `SecretProviderChecker` interface (Task 4) — no explicit type dependency needed either direction, matching the existing `pgxpool.Pool`/`StateStoreChecker` pattern.

- [ ] **Step 1: Write the failing tests**

Create `internal/providers/secret/infisical/provider_test.go`:

```go
package infisical

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// newTestServer returns a fake Infisical server: every login succeeds
// (incrementing loginCount), and listSecrets returns the given secrets.
// Callers needing custom behavior build their own httptest.Server instead.
func newTestServer(t *testing.T, secrets map[string]string, expiresIn int, loginCount *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/universal-auth/login":
			atomic.AddInt32(loginCount, 1)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"accessToken": "token-from-login",
				"expiresIn":   expiresIn,
			})
		case r.URL.Path == "/api/v4/secrets":
			list := make([]map[string]string, 0, len(secrets))
			for k, v := range secrets {
				list = append(list, map[string]string{"secretKey": k, "secretValue": v})
			}
			json.NewEncoder(w).Encode(map[string]interface{}{"secrets": list})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
}

func TestProvider_GetSecrets_ReturnsRequestedKeysOnly(t *testing.T) {
	var loginCount int32
	server := newTestServer(t, map[string]string{
		"API_KEY":     "abc123",
		"DB_PASSWORD": "hunter2",
		"UNUSED":      "ignored",
	}, 3600, &loginCount)
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	got, err := p.GetSecrets(context.Background(), "proj-1", []string{"API_KEY", "DB_PASSWORD"})
	if err != nil {
		t.Fatalf("GetSecrets() returned unexpected error: %v", err)
	}
	want := map[string]string{"API_KEY": "abc123", "DB_PASSWORD": "hunter2"}
	if len(got) != len(want) {
		t.Fatalf("GetSecrets() returned %d entries, want %d: %+v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("GetSecrets()[%q] = %q, want %q", k, got[k], v)
		}
	}
	if _, ok := got["UNUSED"]; ok {
		t.Error("GetSecrets() returned a key that was not requested, want only the requested keys")
	}
}

func TestProvider_GetSecrets_MissingRequestedKeyReturnsError(t *testing.T) {
	var loginCount int32
	server := newTestServer(t, map[string]string{"API_KEY": "abc123"}, 3600, &loginCount)
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	_, err := p.GetSecrets(context.Background(), "proj-1", []string{"API_KEY", "MISSING_KEY"})
	if err == nil {
		t.Fatal("GetSecrets() returned nil error, want an error naming the missing key")
	}
}

func TestProvider_GetSecrets_ReusesTokenAcrossCalls(t *testing.T) {
	var loginCount int32
	server := newTestServer(t, map[string]string{"API_KEY": "abc123"}, 3600, &loginCount)
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	for i := 0; i < 3; i++ {
		if _, err := p.GetSecrets(context.Background(), "proj-1", []string{"API_KEY"}); err != nil {
			t.Fatalf("GetSecrets() call %d returned unexpected error: %v", i, err)
		}
	}
	if got := atomic.LoadInt32(&loginCount); got != 1 {
		t.Errorf("login was called %d times across 3 GetSecrets calls, want exactly 1 (token reuse)", got)
	}
}

func TestProvider_GetSecrets_RefreshesTokenPastExpiry(t *testing.T) {
	var loginCount int32
	server := newTestServer(t, map[string]string{"API_KEY": "abc123"}, 1, &loginCount) // expiresIn = 1 second
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	if _, err := p.GetSecrets(context.Background(), "proj-1", []string{"API_KEY"}); err != nil {
		t.Fatalf("first GetSecrets() returned unexpected error: %v", err)
	}

	time.Sleep(1200 * time.Millisecond) // past the 1-second expiry

	if _, err := p.GetSecrets(context.Background(), "proj-1", []string{"API_KEY"}); err != nil {
		t.Fatalf("second GetSecrets() returned unexpected error: %v", err)
	}
	if got := atomic.LoadInt32(&loginCount); got != 2 {
		t.Errorf("login was called %d times, want exactly 2 (one initial, one refresh past expiry)", got)
	}
}

func TestProvider_SetSecret_CreatesWhenNotExists(t *testing.T) {
	var loginCount int32
	var createCalled, updateCalled bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/universal-auth/login":
			atomic.AddInt32(&loginCount, 1)
			json.NewEncoder(w).Encode(map[string]interface{}{"accessToken": "tok", "expiresIn": 3600})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/secrets/NEW_KEY":
			createCalled = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPatch:
			updateCalled = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	if err := p.SetSecret(context.Background(), "proj-1", "NEW_KEY", "value1"); err != nil {
		t.Fatalf("SetSecret() returned unexpected error: %v", err)
	}
	if !createCalled {
		t.Error("SetSecret() did not call create, want a POST for a new key")
	}
	if updateCalled {
		t.Error("SetSecret() called update, want only create when the key doesn't already exist")
	}
}

func TestProvider_SetSecret_FallsBackToUpdateWhenCreateFails(t *testing.T) {
	var loginCount int32
	var createCalled, updateCalled bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/auth/universal-auth/login":
			atomic.AddInt32(&loginCount, 1)
			json.NewEncoder(w).Encode(map[string]interface{}{"accessToken": "tok", "expiresIn": 3600})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/secrets/EXISTING_KEY":
			createCalled = true
			w.WriteHeader(http.StatusConflict)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v4/secrets/EXISTING_KEY":
			updateCalled = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	if err := p.SetSecret(context.Background(), "proj-1", "EXISTING_KEY", "value2"); err != nil {
		t.Fatalf("SetSecret() returned unexpected error: %v", err)
	}
	if !createCalled {
		t.Error("SetSecret() did not attempt create first")
	}
	if !updateCalled {
		t.Error("SetSecret() did not fall back to update after create failed")
	}
}

func TestProvider_Ping_SucceedsWhenLoginSucceeds(t *testing.T) {
	var loginCount int32
	server := newTestServer(t, map[string]string{}, 3600, &loginCount)
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	if err := p.Ping(context.Background()); err != nil {
		t.Errorf("Ping() returned unexpected error: %v", err)
	}
}

func TestProvider_Ping_FailsWhenServerUnreachable(t *testing.T) {
	p := NewProvider(Config{URL: "http://127.0.0.1:1", Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Ping(ctx); err == nil {
		t.Error("Ping() returned nil error for an unreachable server, want an error")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/providers/secret/infisical/... -run TestProvider -v`
Expected: build FAILs (`Config`, `NewProvider`, `Provider` don't exist yet).

- [ ] **Step 3: Write the provider implementation**

Create `internal/providers/secret/infisical/provider.go`:

```go
package infisical

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Config holds the values needed to construct a Provider: the Infisical
// instance URL, environment slug, and Machine Identity credentials
// (technical-design.md Section 7.1).
type Config struct {
	URL          string
	Environment  string
	ClientID     string
	ClientSecret string
}

// Provider implements github.com/outoforbitdev/homestead/internal/providers/secret.SecretProvider
// against a real Infisical instance, authenticating via Universal Auth and
// caching the resulting access token until shortly before it expires.
type Provider struct {
	cfg    Config
	client *client

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
}

// NewProvider constructs a Provider from cfg. It performs no network call
// itself; authentication happens lazily on first use.
func NewProvider(cfg Config) *Provider {
	return &Provider{
		cfg:    cfg,
		client: newClient(cfg.URL),
	}
}

// tokenRefreshMargin is how long before the token's reported expiry a
// cached token is treated as expired, so a request in flight doesn't race
// the token expiring mid-call.
const tokenRefreshMargin = 10 * time.Second

// accessTokenLocked returns a valid access token, logging in again if the
// cached one is missing or within tokenRefreshMargin of expiring. Caller
// must hold p.mu.
func (p *Provider) accessTokenLocked(ctx context.Context) (string, error) {
	if p.accessToken != "" && time.Now().Before(p.expiresAt) {
		return p.accessToken, nil
	}

	resp, err := p.client.login(ctx, p.cfg.ClientID, p.cfg.ClientSecret)
	if err != nil {
		return "", fmt.Errorf("infisical: authenticating: %w", err)
	}
	p.accessToken = resp.AccessToken
	p.expiresAt = time.Now().Add(time.Duration(resp.ExpiresIn)*time.Second - tokenRefreshMargin)
	return p.accessToken, nil
}

// GetSecrets retrieves all requested keys from the given project in a
// single call, returning an error naming any requested key that Infisical
// did not return (technical-design.md Section 7.2).
func (p *Provider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	p.mu.Lock()
	token, err := p.accessTokenLocked(ctx)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}

	entries, err := p.client.listSecrets(ctx, token, projectRef, p.cfg.Environment)
	if err != nil {
		return nil, fmt.Errorf("infisical: fetching secrets for project %s: %w", projectRef, err)
	}

	byKey := make(map[string]string, len(entries))
	for _, e := range entries {
		byKey[e.Key] = e.Value
	}

	result := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok := byKey[k]
		if !ok {
			return nil, fmt.Errorf("infisical: project %s has no secret named %q", projectRef, k)
		}
		result[k] = v
	}
	return result, nil
}

// SetSecret writes a single key/value pair to the given project, creating
// it if absent or overwriting it if present. Infisical's API has no native
// upsert endpoint, so this tries create first and falls back to update on
// any create failure (technical-design.md Section 7.3).
func (p *Provider) SetSecret(ctx context.Context, projectRef string, key string, value string) error {
	p.mu.Lock()
	token, err := p.accessTokenLocked(ctx)
	p.mu.Unlock()
	if err != nil {
		return err
	}

	if createErr := p.client.createSecret(ctx, token, projectRef, p.cfg.Environment, key, value); createErr == nil {
		return nil
	}
	if updateErr := p.client.updateSecret(ctx, token, projectRef, p.cfg.Environment, key, value); updateErr != nil {
		return fmt.Errorf("infisical: writing secret %q to project %s: create and update both failed: %w", key, projectRef, updateErr)
	}
	return nil
}

// Ping reports whether Infisical is reachable and the configured Machine
// Identity credentials are valid, by performing (or reusing) a login. Used
// by internal/health's /status aggregation.
func (p *Provider) Ping(ctx context.Context) error {
	p.mu.Lock()
	_, err := p.accessTokenLocked(ctx)
	p.mu.Unlock()
	return err
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/providers/secret/infisical/... -v -race`
Expected: PASS for all tests in the package (client + provider).

- [ ] **Step 5: Commit**

```bash
git add internal/providers/secret/infisical/provider.go internal/providers/secret/infisical/provider_test.go
git commit -m "feat(infisical): add provider with token caching/refresh, GetSecrets, SetSecret, Ping"
```

---

### Task 4: Extend `/status` With `secret_provider`

**Files:**
- Modify: `internal/health/status.go` (currently 78 lines)
- Modify: `internal/health/handler.go` (currently 94 lines)
- Modify: `internal/health/server.go` (currently 62 lines)
- Modify: `internal/health/handler_test.go` (currently 204 lines)
- Modify: `internal/health/server_test.go` (currently 89 lines)

**Interfaces:**
- Consumes: nothing new from other packages — this task only touches `internal/health`, following the exact `DependencyStatus`/`StateStoreChecker` pattern already used for `state_store`.
- Produces (used by Task 5):
  ```go
  // status.go
  type SecretProviderStatus struct {
      DependencyStatus
  }
  func (s *Status) RecordSecretProviderPoll(reachable bool)
  func (s *Status) SecretProvider() SecretProviderStatus

  // handler.go
  type SecretProviderChecker interface {
      Ping(ctx context.Context) error
  }
  func Handler(status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) http.Handler

  // server.go
  func NewServer(bindAddress string, port int, status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) (*Server, error)
  ```

- [ ] **Step 1: Write/extend the failing tests**

In `internal/health/handler_test.go`, add a `fakeSecretProviderChecker` alongside the existing `fakeStateStoreChecker` (same shape, copy its pattern):

```go
type fakeSecretProviderChecker struct {
	err   error
	block time.Duration
}

func (f *fakeSecretProviderChecker) Ping(ctx context.Context) error {
	if f.block > 0 {
		select {
		case <-time.After(f.block):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.err
}
```

Update every existing call to `Handler(status, stateStore)` in this file to the new 3-arg form `Handler(status, stateStore, secretProvider)`, passing `&fakeSecretProviderChecker{}` (healthy) as the third argument in every test except the new ones below, which exercise it directly.

Add these new tests:

```go
func TestHandleStatus_SecretProviderUnreachableReturns503(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(true, "abc123")
	status.RecordSecretProviderPoll(true)

	handler := Handler(status, &fakeStateStoreChecker{}, &fakeSecretProviderChecker{err: errors.New("auth failed")})

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status code = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}

	var body statusResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decoding response body: %v", err)
	}
	if body.Status != "degraded" {
		t.Errorf("status field = %q, want %q", body.Status, "degraded")
	}
	if body.SecretProvider.Reachable {
		t.Error("secret_provider.reachable = true, want false")
	}
}

func TestHandleStatus_HungSecretProviderPingTimesOutPromptly(t *testing.T) {
	original := pingTimeout
	pingTimeout = 100 * time.Millisecond
	defer func() { pingTimeout = original }()

	status := NewStatus()
	status.RecordConfigProviderPoll(true, "abc123")

	handler := Handler(status, &fakeStateStoreChecker{}, &fakeSecretProviderChecker{block: 10 * time.Second})

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	start := time.Now()
	handler.ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Errorf("handleStatus took %s with a hung secret provider ping, want it bounded by pingTimeout", elapsed)
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status code = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}
```

Also extend `TestHandleStatus_AllReachableReturnsOK` (locate it in the existing file) to additionally assert `body.SecretProvider.Reachable` is `true`, and add `status.RecordSecretProviderPoll(true)` to its setup alongside the existing `RecordConfigProviderPoll` call.

In `internal/health/server_test.go`, update every `NewServer(bindAddress, port, status, stateStore)` call to the new 5-arg form, passing `&fakeSecretProviderChecker{}` as the 5th argument (the `fakeStateStoreChecker`/`fakeSecretProviderChecker` types live in `handler_test.go`, same package, so they're already visible here).

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/health/... -v`
Expected: build FAILs (wrong arg count for `Handler`/`NewServer`, `RecordSecretProviderPoll`/`SecretProviderStatus` undefined).

- [ ] **Step 3: Implement the extension**

In `internal/health/status.go`, add (near the existing `StateStoreStatus` type and its methods — read the file first to match placement/style exactly):

```go
// SecretProviderStatus is the secret_provider entry in GET /status's JSON
// body.
type SecretProviderStatus struct {
	DependencyStatus
}
```

Add a field to `Status` alongside the existing `configProvider`/`stateStore`-equivalent internal state (the struct currently holds only `configProvider ConfigProviderStatus` under its mutex — add `secretProvider SecretProviderStatus` the same way), and these methods:

```go
// RecordSecretProviderPoll updates the secret provider's reachability and
// last-poll timestamp.
func (s *Status) RecordSecretProviderPoll(reachable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.secretProvider.Reachable = reachable
	s.secretProvider.LastPollAt = &now
}

// SecretProvider returns a snapshot of the secret provider's current status.
func (s *Status) SecretProvider() SecretProviderStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.secretProvider
}
```

In `internal/health/handler.go`, add the checker interface (alongside `StateStoreChecker`):

```go
// SecretProviderChecker is satisfied by any secret provider that can be
// pinged for reachability, structurally satisfied by
// *infisical.Provider without an explicit import.
type SecretProviderChecker interface {
	Ping(ctx context.Context) error
}
```

Extend `statusResponse` to add `SecretProvider SecretProviderStatus `json:"secret_provider"`` as a field.

Change `Handler`'s signature to `func Handler(status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) http.Handler`, and inside it, change the call to `handleStatus(status, stateStore)` to `handleStatus(status, stateStore, secretProvider)`.

Change `handleStatus`'s signature to `func handleStatus(status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) http.HandlerFunc`. Inside its returned closure, alongside the existing bounded `stateStore.Ping` call, add an equivalent bounded ping for `secretProvider` reusing `pingTimeout`:

```go
	spCtx, spCancel := context.WithTimeout(r.Context(), pingTimeout)
	spErr := secretProvider.Ping(spCtx)
	spCancel()
	status.RecordSecretProviderPoll(spErr == nil)
```

(place this next to the existing analogous state-store block, following its exact structure). Extend the aggregate condition from `if !cp.Reachable || !ss.Reachable` to `if !cp.Reachable || !ss.Reachable || !sp.Reachable`, and populate `statusResponse.SecretProvider` from `status.SecretProvider()` alongside the existing `ConfigProvider`/`StateStore` population.

In `internal/health/server.go`, change `NewServer`'s signature to:

```go
func NewServer(bindAddress string, port int, status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) (*Server, error)
```

and change its internal `Handler(status, stateStore)` call to `Handler(status, stateStore, secretProvider)`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/health/... -v -race`
Expected: PASS for every test in the package, including the two new ones and the extended `TestHandleStatus_AllReachableReturnsOK`.

- [ ] **Step 5: Commit**

```bash
git add internal/health/status.go internal/health/handler.go internal/health/server.go internal/health/handler_test.go internal/health/server_test.go
git commit -m "feat(health): add secret_provider to /status aggregation"
```

---

### Task 5: Wire `cmd/agent/main.go`

**Files:**
- Modify: `cmd/agent/main.go` (currently 198 lines)

**Interfaces:**
- Consumes: Task 3's `infisical.Config`, `infisical.NewProvider`; Task 4's extended `health.NewServer` (5 args); existing `providers.Registry.RegisterSecretProvider`/`NewSecretProvider`; existing `cfg.SecretProvider.Type`, `cfg.SecretProvider.Infisical` (now including `.Environment`).
- Produces: no new exported interface — this task only wires existing pieces together in `main()`, plus two new unexported helpers for the debug hook.

- [ ] **Step 1: No new automated test for this task**

`main.go`'s wiring is exercised end-to-end by the e2e suite (Task 6), not by a Go unit test, matching the existing pattern for every prior milestone's `main.go` change (Milestones 1-4 also wired `main.go` without a dedicated `main_test.go`). Proceed directly to implementation; Task 6 is this task's test.

- [ ] **Step 2: Add the import and registration**

In `cmd/agent/main.go`, add to the import block:

```go
	"github.com/outoforbitdev/homestead/internal/providers/secret/infisical"
```

After the existing config provider registration block (after the line `configProvider, err := registry.NewConfigProvider(cfg.ConfigProvider.Type, cfg.ConfigProvider.Git)` and its error check), add:

```go
	registry.RegisterSecretProvider("infisical", func(rawConfig interface{}) (secret.SecretProvider, error) {
		infisicalCfg, ok := rawConfig.(agentconfig.InfisicalConfig)
		if !ok {
			return nil, fmt.Errorf("infisical secret provider: unexpected config type %T", rawConfig)
		}
		return infisical.NewProvider(infisical.Config{
			URL:          infisicalCfg.URL,
			Environment:  infisicalCfg.Environment,
			ClientID:     os.Getenv("INFISICAL_CLIENT_ID"),
			ClientSecret: os.Getenv("INFISICAL_CLIENT_SECRET"),
		}), nil
	})
	secretProvider, err := registry.NewSecretProvider(cfg.SecretProvider.Type, cfg.SecretProvider.Infisical)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}
```

This requires adding one more import: `"github.com/outoforbitdev/homestead/internal/providers/secret"` (for the `secret.SecretProvider` return type in the factory closure, matching the existing `configprovider.ConfigProvider` pattern already used for the git registration a few lines above).

- [ ] **Step 3: Wire `secretProvider` into `health.NewServer`**

Change the existing call:

```go
	healthServer, err := health.NewServer(cfg.Health.BindAddress, cfg.Health.Port, status, pool)
```

to:

```go
	healthServer, err := health.NewServer(cfg.Health.BindAddress, cfg.Health.Port, status, pool, secretProvider)
```

(`secretProvider` structurally satisfies `health.SecretProviderChecker` via its `Ping(ctx) error` method from Task 3, exactly as `pool` already structurally satisfies `health.StateStoreChecker`.)

- [ ] **Step 4: Add the temporary debug secret-fetch hook**

This satisfies the milestone's acceptance criterion (implementation-plan.md line 152: "temporary debug code path... or gated behind a flag") that the agent can fetch real secrets from a real Infisical project, without adding a permanent field to `agent.yml`'s schema. It is expected to be deleted once Milestone 7 (the deployment pipeline, which will call `GetSecrets` for real) lands.

Add two new unexported helper functions to `main.go`, right after `recordManifestValidationFailure`:

```go
// debugFetchSecretsIfConfigured is a TEMPORARY debug hook satisfying
// Milestone 5's acceptance criteria (a real fetch against a real Infisical
// project, and proof that token refresh works past expiry) without adding
// a permanent field to agent.yml's schema. Delete this function and its
// call sites once Milestone 7's deployment pipeline calls GetSecrets for
// real. Gated behind two ad hoc environment variables:
// HOMESTEAD_DEBUG_SECRET_PROJECT (the project ref to fetch from) and
// HOMESTEAD_DEBUG_SECRET_KEYS (a comma-separated list of keys to request).
// Logs only counts and key names, never secret values.
func debugFetchSecretsIfConfigured(ctx context.Context, secretProvider secret.SecretProvider) {
	project := os.Getenv("HOMESTEAD_DEBUG_SECRET_PROJECT")
	keysRaw := os.Getenv("HOMESTEAD_DEBUG_SECRET_KEYS")
	if project == "" || keysRaw == "" {
		return
	}
	keys := strings.Split(keysRaw, ",")
	for i := range keys {
		keys[i] = strings.TrimSpace(keys[i])
	}

	secrets, err := secretProvider.GetSecrets(ctx, project, keys)
	if err != nil {
		log.Printf("homestead: debug_secret_fetch_failed: project=%s: %v", project, err)
		return
	}
	log.Printf("homestead: debug_secret_fetch: retrieved %d/%d secret(s) for project %s", len(secrets), len(keys), project)
}
```

This requires adding `"strings"` to the import block (if not already present — check first; it is not currently imported by `main.go`).

Call this once right after the initial `pollManifest` call and once inside the ticker loop's `case <-ticker.C:` branch, alongside the existing `pollManifest` calls:

```go
	lastHash, lastValidationFailure := pollManifest(ctx, configProvider, stateStore, status, "", "")
	debugFetchSecretsIfConfigured(ctx, secretProvider)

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
			lastHash, lastValidationFailure = pollManifest(ctx, configProvider, stateStore, status, lastHash, lastValidationFailure)
			debugFetchSecretsIfConfigured(ctx, secretProvider)
		}
	}
```

- [ ] **Step 5: Build and run the full non-e2e suite**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./... -race`
Expected: builds cleanly, `gofmt -l .` prints nothing, all tests PASS (Task 6's e2e suite is not run yet — it doesn't compile against the new wiring until it's written).

- [ ] **Step 6: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat(agent): wire Infisical secret provider, add temporary debug fetch hook"
```

---

### Task 6: Extend the E2E Suite

**Files:**
- Modify: `test/e2e/main_test.go`
- Modify: `test/e2e/fixtures_test.go`
- Modify: `test/e2e/health_test.go`
- Create: `test/e2e/secretprovider_test.go`

**Interfaces:**
- Consumes: nothing from other Go packages (e2e tests only drive the built `homestead-agent` binary over its process boundary and HTTP endpoints, per the existing pattern in this directory).
- Produces: `sharedInfisicalURL` (package-level var, mirrors `sharedPostgresDSN`), `fakeInfisicalHandler(secrets map[string]string) http.Handler`, `newFakeInfisicalServer(t *testing.T, secrets map[string]string) *httptest.Server`, extended `agentConfigOptions` (`secretProviderURL`, `secretEnvironment` fields), extended `statusResponse` (`SecretProvider dependencyStatus` field).

This task changes what every existing e2e test's agent talks to for its secret provider: currently every test's `agent.yml` points `secret_provider.infisical.url` at `https://infisical.example.com` (an unreachable placeholder), which was harmless before this milestone since nothing checked secret-provider reachability. Now that Task 4 makes `/status` degrade on an unreachable secret provider, every existing test that asserts `status == "ok"` would start failing unless the default target becomes a real (fake) reachable server. This task fixes that by adding a shared fake Infisical server, mirroring the existing `sharedPostgresDSN` pattern exactly, and defaulting to it.

- [ ] **Step 1: Add the fake Infisical server helper**

In `test/e2e/fixtures_test.go`, add (near the other fixture helpers):

```go
// fakeInfisicalHandler returns an http.Handler implementing just enough of
// Infisical's real REST API (Universal Auth login, list secrets) for the
// real agent binary's Infisical client code to exercise against, without
// needing a real Infisical instance. It accepts any client ID/secret.
func fakeInfisicalHandler(secrets map[string]string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/auth/universal-auth/login", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"accessToken": "fake-e2e-token",
			"expiresIn":   3600,
		})
	})
	mux.HandleFunc("/api/v4/secrets", func(w http.ResponseWriter, r *http.Request) {
		type rawSecret struct {
			SecretKey   string `json:"secretKey"`
			SecretValue string `json:"secretValue"`
		}
		list := make([]rawSecret, 0, len(secrets))
		for k, v := range secrets {
			list = append(list, rawSecret{SecretKey: k, SecretValue: v})
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"secrets": list})
	})
	return mux
}

// newFakeInfisicalServer starts a fake Infisical server seeded with the
// given secrets, closed automatically at test cleanup. Use this when a
// test needs specific seeded secrets or its own independent server
// instance; tests that just need a working default should rely on
// sharedInfisicalURL instead.
func newFakeInfisicalServer(t *testing.T, secrets map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(fakeInfisicalHandler(secrets))
	t.Cleanup(server.Close)
	return server
}
```

This requires adding `"encoding/json"` and `"net/http/httptest"` to this file's import block (check first — `encoding/json` is already imported; `net/http/httptest` is not).

Extend `agentConfigOptions`:

```go
type agentConfigOptions struct {
	repoURL           string
	localPath         string
	sshKeyPath        string
	pollInterval      string
	healthBindAddress string
	healthPort        int
	secretProviderURL string
	secretEnvironment string
}
```

Update `writeAgentConfig` to default the two new fields and include them in the generated YAML:

```go
func writeAgentConfig(t *testing.T, opts agentConfigOptions) string {
	t.Helper()

	if opts.pollInterval == "" {
		opts.pollInterval = "1s"
	}
	if opts.healthBindAddress == "" {
		opts.healthBindAddress = "127.0.0.1"
	}
	if opts.secretProviderURL == "" {
		opts.secretProviderURL = sharedInfisicalURL
	}
	if opts.secretEnvironment == "" {
		opts.secretEnvironment = "prod"
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yml")
	content := fmt.Sprintf(`config_provider:
  type: git
  git:
    repo_url: %s
    branch: main
    local_path: %s
    ssh_key_path: %s
    poll_interval: %s

secret_provider:
  type: infisical
  infisical:
    url: %s
    environment: %s

state_store:
  type: postgres

log_level: info

health:
  bind_address: %s
  port: %d
`, opts.repoURL, opts.localPath, opts.sshKeyPath, opts.pollInterval, opts.secretProviderURL, opts.secretEnvironment, opts.healthBindAddress, opts.healthPort)

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing agent.yml: %v", err)
	}
	return path
}
```

Extend `statusResponse`:

```go
type statusResponse struct {
	Status         string           `json:"status"`
	ConfigProvider dependencyStatus `json:"config_provider"`
	StateStore     dependencyStatus `json:"state_store"`
	SecretProvider dependencyStatus `json:"secret_provider"`
}
```

- [ ] **Step 2: Start the shared fake Infisical server in `TestMain`**

In `test/e2e/main_test.go`, add a package-level var near `sharedPostgresDSN`:

```go
// sharedInfisicalURL points at a fake Infisical server (an in-process
// httptest.Server, not real Infisical) started once by TestMain, giving
// every test a working default secret provider without needing real
// Infisical credentials or network access. Tests that need specific
// seeded secrets or independent control start their own via
// newFakeInfisicalServer instead.
var sharedInfisicalURL string
```

In `runTestMain`, after the existing `waitForPostgres` block and before `return m.Run()`, add:

```go
	sharedInfisicalServer := httptest.NewServer(fakeInfisicalHandler(map[string]string{}))
	defer sharedInfisicalServer.Close()
	sharedInfisicalURL = sharedInfisicalServer.URL

	return m.Run()
```

This requires adding `"net/http/httptest"` to this file's import block.

- [ ] **Step 3: Extend the healthy-status assertion**

In `test/e2e/health_test.go`, in `TestE2E_StatusReportsHealthyWhenAllDependenciesReachable`, extend the `waitForStatusCondition` predicate to also require the secret provider:

```go
	body := waitForStatusCondition(t, healthPort, 5*time.Second, func(s statusResponse) bool {
		return s.Status == "ok" && s.ConfigProvider.Reachable && s.StateStore.Reachable && s.SecretProvider.Reachable
	}, `status "ok" with all three dependencies reachable`)
```

- [ ] **Step 4: Add the two new e2e tests**

Create `test/e2e/secretprovider_test.go`:

```go
//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// TestE2E_StatusDegradesWhenSecretProviderUnreachable exercises
// Milestone 5's acceptance criteria for /status: an unreachable secret
// provider degrades /status to 503 with secret_provider.reachable false,
// without crashing the agent, mirroring Milestone 4's equivalent test for
// state_store.
func TestE2E_StatusDegradesWhenSecretProviderUnreachable(t *testing.T) {
	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	healthPort := freePort(t)
	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           remoteDir,
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		pollInterval:      "1s",
		healthPort:        healthPort,
		secretProviderURL: "http://127.0.0.1:1", // deliberately unreachable
	})

	agent := startAgent(t, configPath, buildEnv(bootstrapEnv(sharedPostgresDSN)))
	defer agent.stop(t, 5*time.Second)

	agent.waitForLine(t, "manifest changed:", 10*time.Second)

	body := waitForStatusCondition(t, healthPort, 10*time.Second, func(s statusResponse) bool {
		return !s.SecretProvider.Reachable
	}, "secret_provider.reachable=false")

	if body.Status != "degraded" {
		t.Errorf("status = %q, want %q", body.Status, "degraded")
	}
	if !agent.isAlive(t) {
		t.Fatal("agent process died with an unreachable secret provider, want it to keep running")
	}
}

// TestE2E_DebugSecretFetchHookLogsMetadataOnly exercises Milestone 5's
// acceptance criteria for a real secret fetch: with
// HOMESTEAD_DEBUG_SECRET_PROJECT/KEYS set, the agent fetches the
// configured keys from its secret provider and logs only counts, never
// the actual secret values.
func TestE2E_DebugSecretFetchHookLogsMetadataOnly(t *testing.T) {
	secretsServer := newFakeInfisicalServer(t, map[string]string{
		"API_KEY": "super-secret-value",
	})

	remoteDir, _ := newGitFixture(t, map[string]string{
		"manifest.yml":     validManifestYAML("myapp"),
		"stacks/myapp.yml": validComposeYAML(),
	})

	configPath := writeAgentConfig(t, agentConfigOptions{
		repoURL:           remoteDir,
		localPath:         t.TempDir(),
		sshKeyPath:        newSSHKey(t),
		pollInterval:      "1s",
		healthPort:        freePort(t),
		secretProviderURL: secretsServer.URL,
	})

	overrides := bootstrapEnv(sharedPostgresDSN)
	overrides["HOMESTEAD_DEBUG_SECRET_PROJECT"] = "e2e-test-project"
	overrides["HOMESTEAD_DEBUG_SECRET_KEYS"] = "API_KEY"

	agent := startAgent(t, configPath, buildEnv(overrides))
	defer agent.stop(t, 5*time.Second)

	line := agent.waitForLine(t, "debug_secret_fetch: retrieved 1/1 secret(s) for project e2e-test-project", 10*time.Second)

	if strings.Contains(line, "super-secret-value") {
		t.Fatal("debug secret fetch log line contains the actual secret value, want metadata only")
	}
}
```

- [ ] **Step 5: Run the full e2e suite**

Run: `just test-e2e` (or `go test -tags=e2e ./test/e2e/... -v -timeout 5m -count=1`)
Expected: all tests PASS, including every pre-existing test (now implicitly exercising the shared fake Infisical server) and the two new ones. Confirm no leftover Docker containers afterward: `docker ps -a --filter "name=homestead-e2e"` should be empty.

- [ ] **Step 6: Commit**

```bash
git add test/e2e/main_test.go test/e2e/fixtures_test.go test/e2e/health_test.go test/e2e/secretprovider_test.go
git commit -m "test(e2e): add fake Infisical server, cover secret provider status and debug fetch"
```

---

### Task 7: Full-Suite Verification and Manual Acceptance Test Instructions

**Files:** none created or modified — this task is verification and a documentation note only (no code changes).

**Interfaces:** none.

- [ ] **Step 1: Run the full local check suite**

Run: `just check` (runs `lint`, `test`, and `test-e2e` in sequence per the existing `justfile`)
Expected: `gofmt -l .` prints nothing, `go vet ./...` is clean, `go test ./... -race` passes, and the e2e suite passes with no leftover containers.

- [ ] **Step 2: Sweep for stray placeholders or em dashes in new code**

Run: `grep -rn "TODO\|FIXME\|—" internal/providers/secret/infisical/ internal/health/ cmd/agent/main.go test/e2e/secretprovider_test.go`
Expected: no matches (the project's writing-style constraint prohibits em dashes; no placeholders should exist in committed code per this plan's "No Placeholders" requirement).

- [ ] **Step 3: Confirm `go.mod`'s floor is unaffected**

Run: `git diff HEAD~7 -- go.mod` (or compare against the commit before Task 1) — this milestone adds zero new dependencies, so `go.mod`'s `require` block should be byte-identical to before this milestone's first commit, and the `go` directive should remain `1.24.0`.
Expected: no diff in `go.mod`'s `require` block; `go` directive unchanged.

- [ ] **Step 4: Document the manual/real-Infisical acceptance test**

The milestone's stated acceptance criteria (implementation-plan.md line 152) require confirming, against a real Infisical project, that (a) a real fetch succeeds and (b) token refresh works past expiry. Neither is exercised by the automated suite above (which uses a fake server), by design — a full self-hosted Infisical instance is too complex to spin up automatically the way Postgres was. Perform this manually once, and report the outcome to your human partner (do not write it into any file unless asked):

1. Obtain a real Infisical instance: either Infisical Cloud (free tier) or a self-hosted instance (`docker run` the `infisical/infisical` image, or their docker-compose stack).
2. In that instance, create a project, an environment named `prod` (or set `secret_provider.infisical.environment` in `agent.yml` to match whatever environment slug you use), and a Machine Identity with Universal Auth enabled, noting its Client ID and Client Secret.
3. Under that project/environment, create at least one test secret (e.g. key `TEST_KEY`, any value).
4. Set `INFISICAL_CLIENT_ID` and `INFISICAL_CLIENT_SECRET` in the environment the agent runs in to the real Machine Identity credentials, set `POSTGRES_DSN` to a real reachable Postgres, and set `HOMESTEAD_DEBUG_SECRET_PROJECT`/`HOMESTEAD_DEBUG_SECRET_KEYS` to the real project ref and `TEST_KEY`.
5. Point `agent.yml`'s `secret_provider.infisical.url` at the real instance's URL.
6. Start the agent (`./bin/homestead-agent -config agent.yml`) and confirm a `debug_secret_fetch: retrieved 1/1 secret(s) for project ...` log line appears, with no secret value visible in the log.
7. To confirm token refresh: in the Machine Identity's Universal Auth settings, set the access token TTL to a short value (e.g. 60 seconds — Infisical's Universal Auth lets you configure this per identity). Leave the agent running with a short `poll_interval` (e.g. `10s`) and watch the logs for several minutes past that TTL, confirming `debug_secret_fetch` lines keep succeeding (rather than failing once the original token would have expired), proving the cached-token-refresh logic in `Provider.accessTokenLocked` actually re-authenticates rather than reusing a stale token.
8. Stop the agent, revert the Machine Identity's token TTL if changed for this test, and treat `HOMESTEAD_DEBUG_SECRET_PROJECT`/`HOMESTEAD_DEBUG_SECRET_KEYS` as removed from any real deployment's environment once this manual check is done (they exist only to satisfy this milestone's acceptance criteria).

- [ ] **Step 5: No commit for this task**

This task produces no file changes (Steps 1-3 are verification; Step 4 is manual, human-performed testing, not something to write into the repo). If your human partner asks afterward to update the installation guide with a Milestone 5 section, do that as a separate, explicitly requested step, matching every prior milestone's pattern in this project.
