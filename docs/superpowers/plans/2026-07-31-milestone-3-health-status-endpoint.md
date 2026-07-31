# Milestone 3: Local Health/Status Endpoint Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A loopback-only HTTP server exposing `GET /health` (liveness) and `GET /status` (config provider readiness detail), giving external observability into the agent before any deployment capability exists.

**Architecture:** A new `internal/health` package holds three small, focused pieces: a thread-safe `Status` type the polling loop updates after every fetch attempt, `net/http` handlers that read a `Status` snapshot to answer `/health` and `/status`, and a `Server` wrapper around `net/http.Server` bound to a real `net.Listener` (so tests can bind an ephemeral port and the server can fail loudly on a port conflict). `main.go` starts this server before the polling loop begins (per the Section 4.4 startup sequence) and records each poll's outcome into the shared `Status`.

**Tech Stack:** Go 1.23, standard library only (`net/http`, `net`, `encoding/json`). No new third-party dependencies.

## Global Constraints

- The server binds to `health.bind_address:health.port` from `agent.yml` (default `127.0.0.1:9090`, already implemented in Milestone 1's `config.HealthConfig`). It is never reachable off-host, consistent with the PRD requirement that the agent have no inbound network interface reachable from outside the host.
- Both endpoints are read-only and unauthenticated, consistent with binding to loopback only. Neither accepts input beyond HTTP method and path.
- `/health` never reflects dependency state; only `/status` does.
- The `/status` JSON shape grows across milestones (state_store, secret_provider, backup_container fields are added in Milestones 4/5/6). This milestone's shape carries only `status` and `config_provider`; that is expected, not a gap.
- Well-documented, well-modularized code; conventional commit messages; a test for every new behavior; `gofmt -l .`, `go vet ./...`, and `go test ./...` all clean after every task.
- No `// path/to/file.go` comment immediately preceding any `package` declaration (a recurring defect from earlier milestones).
- No em-dashes anywhere in code comments, per this project's writing style (AGENTS.md).
- Every exported identifier gets a doc comment starting with its own name.
- Design decision made in this plan, not explicit in technical-design.md: the top-level `status` field is `"ok"` when the config provider is reachable and `"degraded"` when it is not (the design doc's Section 4.6 example only shows the healthy case). This is a naming choice, not a behavior gap; flag it for confirmation if it should differ.

---

## File Structure

```
homestead/
├── internal/
│   └── health/
│       ├── status.go       # ConfigProviderStatus, Status, NewStatus, RecordConfigProviderPoll
│       ├── status_test.go
│       ├── handler.go      # Handler, GET /health and GET /status
│       ├── handler_test.go
│       ├── server.go       # Server, NewServer, Addr, Start, Shutdown
│       └── server_test.go
└── cmd/
    └── agent/
        └── main.go         # extended: health server startup, status recording in pollManifest
```

---

### Task 1: Status Type

**Files:**
- Create: `internal/health/status.go`
- Test: `internal/health/status_test.go`

**Interfaces:**
- Produces: `type ConfigProviderStatus struct{...}`, `type Status struct{...}`, `func NewStatus() *Status`, `func (s *Status) RecordConfigProviderPoll(reachable bool, manifestHash string)`, `func (s *Status) ConfigProvider() ConfigProviderStatus`. Consumed by Task 2 (handlers) and Task 4 (`main.go`'s `pollManifest`).

- [ ] **Step 1: Write the failing tests**

```go
// internal/health/status_test.go
package health

import (
	"sync"
	"testing"
	"time"
)

func TestStatus_InitialStateIsUnreachable(t *testing.T) {
	s := NewStatus()
	cp := s.ConfigProvider()
	if cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = true before any poll, want false")
	}
	if cp.LastPollAt != nil {
		t.Errorf("ConfigProvider().LastPollAt = %v before any poll, want nil", cp.LastPollAt)
	}
}

func TestStatus_RecordConfigProviderPoll_Reachable(t *testing.T) {
	s := NewStatus()
	before := time.Now().UTC()

	s.RecordConfigProviderPoll(true, "abc123")

	cp := s.ConfigProvider()
	if !cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = false, want true")
	}
	if cp.LastManifestHash != "abc123" {
		t.Errorf("ConfigProvider().LastManifestHash = %q, want %q", cp.LastManifestHash, "abc123")
	}
	if cp.LastPollAt == nil || cp.LastPollAt.Before(before) {
		t.Errorf("ConfigProvider().LastPollAt = %v, want a timestamp at or after %v", cp.LastPollAt, before)
	}
}

func TestStatus_RecordConfigProviderPoll_Unreachable(t *testing.T) {
	s := NewStatus()

	s.RecordConfigProviderPoll(false, "")

	cp := s.ConfigProvider()
	if cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = true, want false")
	}
}

func TestStatus_RecordConfigProviderPoll_LatestWins(t *testing.T) {
	s := NewStatus()

	s.RecordConfigProviderPoll(true, "first")
	s.RecordConfigProviderPoll(false, "first")

	cp := s.ConfigProvider()
	if cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = true after a later unreachable record, want false")
	}
}

func TestStatus_ConcurrentAccess(t *testing.T) {
	s := NewStatus()
	var wg sync.WaitGroup

	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			s.RecordConfigProviderPoll(n%2 == 0, "hash")
		}(i)
		go func() {
			defer wg.Done()
			_ = s.ConfigProvider()
		}()
	}

	wg.Wait()
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/health/...`
Expected: FAIL, package `internal/health` doesn't exist yet.

- [ ] **Step 3: Implement the Status type**

```go
// internal/health/status.go
package health

import (
	"sync"
	"time"
)

// ConfigProviderStatus is the config_provider section of the GET /status
// JSON body (technical-design.md Section 4.6).
type ConfigProviderStatus struct {
	Reachable        bool       `json:"reachable"`
	LastPollAt       *time.Time `json:"last_poll_at,omitempty"`
	LastManifestHash string     `json:"last_manifest_hash,omitempty"`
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
// this particular poll changed it).
func (s *Status) RecordConfigProviderPoll(reachable bool, manifestHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	s.configProvider = ConfigProviderStatus{
		Reachable:        reachable,
		LastPollAt:       &now,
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

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/health/... -race -v`
Expected: PASS (all five tests, including the concurrent-access test under the race detector).

- [ ] **Step 5: Commit**

```bash
git add internal/health/status.go internal/health/status_test.go
git commit -m "feat: add thread-safe health Status type"
```

---

### Task 2: HTTP Handlers

**Files:**
- Create: `internal/health/handler.go`
- Test: `internal/health/handler_test.go`

**Interfaces:**
- Consumes: `Status`, `ConfigProviderStatus`, `NewStatus`, `RecordConfigProviderPoll`, `ConfigProvider` (Task 1).
- Produces: `func Handler(status *Status) http.Handler`. Consumed by Task 3 (`Server`).

- [ ] **Step 1: Write the failing tests**

```go
// internal/health/handler_test.go
package health

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleHealth_ReturnsOK(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus()).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec.Body.String() != "ok" {
		t.Errorf("body = %q, want %q", rec.Body.String(), "ok")
	}
}

func TestHandleStatus_ReachableReturnsOK(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(true, "abc123")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status).ServeHTTP(rec, req)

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
}

func TestHandleStatus_UnreachableReturns503(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(false, "")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status).ServeHTTP(rec, req)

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
	if body.ConfigProvider.Reachable {
		t.Errorf("body.ConfigProvider.Reachable = true, want false")
	}
}

func TestHandleStatus_NoPollYetReturns503(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus()).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestHandleStatus_ContentTypeIsJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus()).ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/health/... -run TestHandle`
Expected: FAIL, `Handler` and `statusResponse` undefined.

- [ ] **Step 3: Implement the handlers**

```go
// internal/health/handler.go
package health

import (
	"encoding/json"
	"net/http"
)

// statusResponse is the JSON body returned by GET /status. Later
// milestones add state_store, secret_provider, and backup_container
// fields to this same struct as those providers land; this milestone's
// shape covers only config_provider.
type statusResponse struct {
	Status         string               `json:"status"`
	ConfigProvider ConfigProviderStatus `json:"config_provider"`
}

// Handler returns an http.Handler serving GET /health and GET /status
// against status (technical-design.md Section 4.6). Both endpoints are
// read-only and unauthenticated, consistent with the server being bound
// to loopback only.
func Handler(status *Status) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", handleHealth)
	mux.HandleFunc("/status", handleStatus(status))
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
// detail. It responds 200 OK if the config provider is reachable, or 503
// Service Unavailable with the same JSON body otherwise.
func handleStatus(status *Status) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cp := status.ConfigProvider()

		resp := statusResponse{
			Status:         "ok",
			ConfigProvider: cp,
		}

		code := http.StatusOK
		if !cp.Reachable {
			resp.Status = "degraded"
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(resp)
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/health/... -v`
Expected: PASS (all tests from Task 1 and Task 2).

- [ ] **Step 5: Commit**

```bash
git add internal/health/handler.go internal/health/handler_test.go
git commit -m "feat: add /health and /status HTTP handlers"
```

---

### Task 3: Server Wrapper

**Files:**
- Create: `internal/health/server.go`
- Test: `internal/health/server_test.go`

**Interfaces:**
- Consumes: `Handler`, `Status`, `NewStatus` (Tasks 1-2).
- Produces: `type Server struct{...}`, `func NewServer(bindAddress string, port int, status *Status) (*Server, error)`, `func (s *Server) Addr() string`, `func (s *Server) Start(errCh chan<- error)`, `func (s *Server) Shutdown(ctx context.Context) error`. Consumed by Task 4 (`main.go`).

- [ ] **Step 1: Write the failing tests**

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
	server, err := NewServer("127.0.0.1", 0, NewStatus())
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
	first, err := NewServer("127.0.0.1", 0, NewStatus())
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

	if _, err := NewServer("127.0.0.1", port, NewStatus()); err == nil {
		t.Fatal("second NewServer() on an already-bound port returned nil error, want a bind error")
	}
}

func TestServer_ShutdownStopsServing(t *testing.T) {
	server, err := NewServer("127.0.0.1", 0, NewStatus())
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

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/health/... -run TestServer`
Expected: FAIL, `Server`/`NewServer` undefined.

- [ ] **Step 3: Implement the server**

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
// serving Handler(status) on it. It returns a descriptive error if
// binding fails, for example if the port is already in use, consistent
// with this project's fail-loudly-on-startup convention.
func NewServer(bindAddress string, port int, status *Status) (*Server, error) {
	addr := net.JoinHostPort(bindAddress, fmt.Sprintf("%d", port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("binding health server to %s: %w", addr, err)
	}

	return &Server{
		listener: listener,
		httpServer: &http.Server{
			Handler:      Handler(status),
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

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/health/... -v`
Expected: PASS (all tests from Tasks 1, 2, and 3).

- [ ] **Step 5: Commit**

```bash
git add internal/health/server.go internal/health/server_test.go
git commit -m "feat: add health server wrapper with graceful shutdown"
```

---

### Task 4: Wire main.go

**Files:**
- Modify: `cmd/agent/main.go`

**Interfaces:**
- Consumes: `health.NewStatus`, `health.NewServer`, `(*health.Server).Start`, `(*health.Server).Shutdown`, `(*health.Status).RecordConfigProviderPoll` (Tasks 1-3).
- Produces: the running agent's `/health` and `/status` behavior the acceptance criteria are checked against.

- [ ] **Step 1: Replace main.go with the health-server-integrated startup sequence**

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
	"github.com/outoforbitdev/homestead/internal/health"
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

	status := health.NewStatus()
	healthServer, err := health.NewServer(cfg.Health.BindAddress, cfg.Health.Port, status)
	if err != nil {
		log.Fatalf("homestead: %v", err)
	}
	healthErrCh := make(chan error, 1)
	healthServer.Start(healthErrCh)

	log.Printf("homestead: agent starting (log_level=%s, config_provider=%s, secret_provider=%s, state_store=%s)",
		cfg.LogLevel, cfg.ConfigProvider.Type, cfg.SecretProvider.Type, cfg.StateStore.Type)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	lastHash := pollManifest(ctx, configProvider, status, "")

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
			lastHash = pollManifest(ctx, configProvider, status, lastHash)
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
// validation failure, which leaves the config provider marked reachable
// (the remote itself was fine) and is logged as a recoverable event,
// leaving lastHash unchanged so the agent keeps operating on the last
// valid manifest.
func pollManifest(ctx context.Context, configProvider configprovider.ConfigProvider, status *health.Status, lastHash string) string {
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
		log.Printf("homestead: manifest_validation_failed: %v", err)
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
```

- [ ] **Step 2: Verify it builds and the full test suite passes**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./...`
Expected: builds cleanly, `go vet` reports nothing, `gofmt -l .` prints no filenames, all tests pass.

- [ ] **Step 3: Manual smoke test against a local test repository**

Reuses the same local-bare-repo technique as Milestone 2's smoke test, now also exercising `/health` and `/status`.

```bash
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

INFISICAL_CLIENT_ID=x INFISICAL_CLIENT_SECRET=y POSTGRES_DSN=postgres://x \
  go run ./cmd/agent -config /tmp/homestead-test/agent.yml &
sleep 4
```

```bash
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:19090/health
```

Expected: `200`.

```bash
curl -s http://127.0.0.1:19090/status
```

Expected: `200`-shaped JSON with `"status":"ok"`, `"config_provider":{"reachable":true,"last_poll_at":"...","last_manifest_hash":"<sha>"}`.

```bash
# Simulate the remote becoming unreachable by removing it.
rm -rf "$REMOTE"
sleep 4
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:19090/status
curl -s http://127.0.0.1:19090/status
```

Expected: `503`, with `"status":"degraded"` and `"config_provider":{"reachable":false,...}`. Confirm via `ps` or `kill -0` that the agent process is still alive (it should keep polling and keep failing, not crash, since a fetch failure after the remote was already validated once is a `GitOperationError`, not a `DependencyError`).

```bash
# Clean up.
kill %1 2>/dev/null
wait 2>/dev/null
rm -rf "$SCRATCH" /tmp/homestead-test
```

- [ ] **Step 4: Commit**

```bash
git add cmd/agent/main.go
git commit -m "feat: wire health/status endpoint into the agent startup sequence"
```

---

### Task 5: Full-Suite Verification and Documentation Pass

**Files:**
- Modify: none, unless gaps are found.

- [ ] **Step 1: Run the full test suite and linters**

Run: `go build ./... && go vet ./... && gofmt -l . && go test ./... -v`
Expected: clean build, no vet issues, no unformatted files, all tests pass.

- [ ] **Step 2: Confirm every exported identifier has a doc comment**

Review every file created or modified in this plan (`internal/health/*.go`, `cmd/agent/main.go`) and confirm every exported identifier (`ConfigProviderStatus`, `Status`, `NewStatus`, `RecordConfigProviderPoll`, `ConfigProvider`, `Handler`, `Server`, `NewServer`, `Addr`, `Start`, `Shutdown`) has a doc comment starting with its own name. Also grep for any remaining em-dash character or bare `// path/to/file.go` comment immediately preceding a `package` declaration. Fix any gaps found.

- [ ] **Step 3: Re-run Task 4's manual smoke test**

Only if Step 2 required changes to `cmd/agent/main.go` itself (not just comment changes elsewhere). Repeat Task 4 Step 3 in full.

- [ ] **Step 4: Commit any fixes**

```bash
git add -A
git commit -m "docs: add missing doc comments across Milestone 3 packages"
```

(Skip this commit if Step 2 found nothing to fix.)

---

## Milestone 3 Acceptance Criteria (from implementation-plan.md, verify manually on the real host)

- `curl http://127.0.0.1:9090/health` returns `200 ok` while the agent is running.
- `curl http://127.0.0.1:9090/status` returns JSON showing the config provider as reachable and the last successful poll timestamp.
- `curl http://127.0.0.1:9090/status` returns `503` with the same shape if the git remote becomes unreachable (test by revoking the deploy key temporarily on the real host, or by breaking network/DNS resolution to the remote).
