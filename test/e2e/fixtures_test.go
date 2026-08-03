//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// newGitFixture creates a local bare git repository seeded with the given
// files in one commit on the "main" branch, returning the repository's
// path and the commit SHA. Using a local filesystem path (rather than a
// real SSH remote) lets the agent's git operations run without any real
// network or SSH key, since git clone/fetch/ls-remote all work identically
// against a local path.
func newGitFixture(t *testing.T, files map[string]string) (remoteDir, headSHA string) {
	t.Helper()

	remoteDir = t.TempDir()
	runGit(t, "", "init", "--bare", "-b", "main", remoteDir)

	scratchDir := t.TempDir()
	runGit(t, "", "clone", remoteDir, scratchDir)
	runGit(t, scratchDir, "checkout", "-b", "main")
	runGit(t, scratchDir, "config", "user.email", "e2e@example.com")
	runGit(t, scratchDir, "config", "user.name", "E2E Test")

	writeFiles(t, scratchDir, files)

	runGit(t, scratchDir, "add", "-A")
	runGit(t, scratchDir, "commit", "-m", "initial commit")
	runGit(t, scratchDir, "push", "origin", "main")

	headSHA = strings.TrimSpace(runGitOutput(t, scratchDir, "rev-parse", "HEAD"))
	return remoteDir, headSHA
}

// pushGitUpdate clones remoteDir into a fresh scratch directory, writes
// the given files, commits with message, and pushes, simulating a new
// commit landing on the config repo. It returns the new commit's SHA.
func pushGitUpdate(t *testing.T, remoteDir string, files map[string]string, message string) string {
	t.Helper()

	scratchDir := t.TempDir()
	runGit(t, "", "clone", remoteDir, scratchDir)
	runGit(t, scratchDir, "config", "user.email", "e2e@example.com")
	runGit(t, scratchDir, "config", "user.name", "E2E Test")

	writeFiles(t, scratchDir, files)

	runGit(t, scratchDir, "add", "-A")
	runGit(t, scratchDir, "commit", "-m", message)
	runGit(t, scratchDir, "push", "origin", "main")

	return strings.TrimSpace(runGitOutput(t, scratchDir, "rev-parse", "HEAD"))
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for relPath, content := range files {
		fullPath := filepath.Join(dir, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("creating directory for %s: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", relPath, err)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	runGitOutput(t, dir, args...)
}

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

// newSSHKey writes a placeholder private key file with correct
// permissions. Its contents are never actually used as a real key, since
// every fixture in this package uses a local filesystem path as the git
// remote, which never invokes ssh.
func newSSHKey(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("placeholder key, unused for local path remotes"), 0o600); err != nil {
		t.Fatalf("writing placeholder ssh key: %v", err)
	}
	return keyPath
}

// fakeSecretStore is an in-memory, thread-safe secrets store backing
// fakeInfisicalHandler. It is shared between newFakeInfisicalServer (for
// tests that need to read back a value the agent under test wrote via
// SetSecret) and TestMain's package-wide shared server, which only ever
// needs to seed and serve secrets, never read them back.
type fakeSecretStore struct {
	mu      sync.Mutex
	secrets map[string]string
}

// newFakeSecretStore returns a fakeSecretStore seeded with a copy of seed,
// so mutating the caller's map afterward can never affect the store.
func newFakeSecretStore(seed map[string]string) *fakeSecretStore {
	secrets := make(map[string]string, len(seed))
	for k, v := range seed {
		secrets[k] = v
	}
	return &fakeSecretStore{secrets: secrets}
}

// get returns the current value stored under key and whether it exists.
func (s *fakeSecretStore) get(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.secrets[key]
	return v, ok
}

// set stores value under key, overwriting any existing value, mirroring
// Infisical's create-or-update semantics from this fake's point of view.
func (s *fakeSecretStore) set(key, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[key] = value
}

// list returns a snapshot copy of every stored secret, safe to range over
// without holding the store's lock.
func (s *fakeSecretStore) list() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.secrets))
	for k, v := range s.secrets {
		out[k] = v
	}
	return out
}

// fakeInfisicalHandler returns an http.Handler implementing just enough of
// Infisical's real REST API (Universal Auth login, list secrets, and
// create/update a single secret) for the real agent binary's Infisical
// client code to exercise against, without needing a real Infisical
// instance. It accepts any client ID/secret, and reads/writes store for
// every secrets operation.
func fakeInfisicalHandler(store *fakeSecretStore) http.Handler {
	type rawSecret struct {
		SecretKey   string `json:"secretKey"`
		SecretValue string `json:"secretValue"`
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/auth/universal-auth/login", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"accessToken": "fake-e2e-token",
			"expiresIn":   3600,
		})
	})
	// Exact match: GET (list) all secrets, used by the client's listSecrets.
	mux.HandleFunc("/api/v4/secrets", func(w http.ResponseWriter, r *http.Request) {
		all := store.list()
		list := make([]rawSecret, 0, len(all))
		for k, v := range all {
			list = append(list, rawSecret{SecretKey: k, SecretValue: v})
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"secrets": list})
	})
	// Subtree match: POST (create) or PATCH (update) one secret by key,
	// used by the client's createSecret/updateSecret (writeSecret).
	mux.HandleFunc("/api/v4/secrets/", func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/api/v4/secrets/")
		if key == "" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			SecretValue string `json:"secretValue"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		store.set(key, body.SecretValue)
		json.NewEncoder(w).Encode(map[string]interface{}{"secretKey": key})
	})
	return mux
}

// fakeInfisicalServer wraps a fake Infisical REST API test server together
// with the fakeSecretStore backing it, so a test can both seed initial
// secrets at construction and later read back any secret the agent under
// test wrote via SetSecret. It embeds *httptest.Server so existing usages
// like server.URL and server.Close continue to work unchanged.
type fakeInfisicalServer struct {
	*httptest.Server
	store *fakeSecretStore
}

// newFakeInfisicalServer starts a fake Infisical server seeded with the
// given secrets, closed automatically at test cleanup. Use this when a
// test needs specific seeded secrets, its own independent server instance,
// or to read back a secret written to it later; tests that just need a
// working default should rely on sharedInfisicalURL instead.
func newFakeInfisicalServer(t *testing.T, secrets map[string]string) *fakeInfisicalServer {
	t.Helper()
	store := newFakeSecretStore(secrets)
	server := httptest.NewServer(fakeInfisicalHandler(store))
	t.Cleanup(server.Close)
	return &fakeInfisicalServer{Server: server, store: store}
}

// fakeInfisicalStoredSecret returns the current value stored under key on
// the fake Infisical server, or "" if no secret with that key was ever
// written to it. Used by tests that need to read back a credential the
// agent under test generated and wrote via SetSecret, without knowing the
// value out of band.
func fakeInfisicalStoredSecret(t *testing.T, server *fakeInfisicalServer, key string) string {
	t.Helper()
	v, _ := server.store.get(key)
	return v
}

// agentConfigOptions configures writeAgentConfig's generated agent.yml.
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

// writeAgentConfig writes an agent.yml reflecting opts, applying the same
// defaults the agent itself would for any zero-valued optional field, and
// returns its path.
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

// bootstrapEnv returns the bootstrap credential environment variables the
// agent requires at startup (technical-design.md Section 5.3).
// INFISICAL_CLIENT_ID/SECRET are unused until Milestone 5, so any
// non-empty placeholder satisfies the presence check.
func bootstrapEnv(postgresDSN string) map[string]string {
	return map[string]string{
		"INFISICAL_CLIENT_ID":     "e2e-placeholder",
		"INFISICAL_CLIENT_SECRET": "e2e-placeholder",
		"POSTGRES_DSN":            postgresDSN,
	}
}

// removeEnvKey returns env with any entry for key removed.
func removeEnvKey(env []string, key string) []string {
	prefix := key + "="
	result := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		result = append(result, kv)
	}
	return result
}

// freePort returns a TCP port that was free at the time of the call, for
// binding the agent's health server to without colliding with other tests
// or services.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("finding a free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// cleanupDeployedStack registers cleanup to remove a Docker stack the
// agent may have deployed for real during the test (Milestone 7 onward,
// the polling loop actually calls "docker stack deploy" for any manifest
// containing stacks:, not just logs the change).
func cleanupDeployedStack(t *testing.T, stackName string) {
	t.Helper()
	t.Cleanup(func() { exec.Command("docker", "stack", "rm", stackName).Run() })
}

// validManifestYAML returns a minimal, valid manifest.yml declaring one
// application stack with no database dependency, matching
// technical-design.md Section 9.3's no-database example shape.
func validManifestYAML(stackName string) string {
	return fmt.Sprintf(`version: "1"
stacks:
  - name: %s
    compose: stacks/%s.yml
    services:
      api:
        type: application
        secret_project: e2e
        secrets: []
`, stackName, stackName)
}

// validComposeYAML returns a minimal, valid Docker Compose file for the
// "api" service referenced by validManifestYAML.
func validComposeYAML() string {
	return "services:\n  api:\n    image: nginx:latest\n"
}

// dependencyStatus mirrors internal/health.DependencyStatus's JSON shape.
type dependencyStatus struct {
	Reachable        bool       `json:"reachable"`
	LastPollAt       *time.Time `json:"last_poll_at,omitempty"`
	LastManifestHash string     `json:"last_manifest_hash,omitempty"`
}

// statusResponse mirrors GET /status's JSON body shape
// (technical-design.md Section 4.6, extended by Milestone 4 with
// state_store and Milestone 5 with secret_provider).
type statusResponse struct {
	Status         string           `json:"status"`
	ConfigProvider dependencyStatus `json:"config_provider"`
	StateStore     dependencyStatus `json:"state_store"`
	SecretProvider dependencyStatus `json:"secret_provider"`
}

// getStatus fetches GET /status from the agent's health server on port,
// returning the HTTP status code and decoded body.
func getStatus(t *testing.T, port int) (int, statusResponse) {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/status", port))
	if err != nil {
		t.Fatalf("GET /status: %v", err)
	}
	defer resp.Body.Close()

	var body statusResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decoding /status response: %v", err)
	}
	return resp.StatusCode, body
}

// waitForStatusCondition polls GET /status until cond(body) is true or
// timeout elapses, failing the test with the last observed body on
// timeout.
func waitForStatusCondition(t *testing.T, port int, timeout time.Duration, cond func(statusResponse) bool, description string) statusResponse {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last statusResponse
	for {
		_, body := getStatus(t, port)
		last = body
		if cond(body) {
			return body
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s; last observed status: %+v", timeout, description, last)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// postgresContainer is a dedicated, disposable postgres:16 container whose
// lifecycle (stop/start) a test controls directly, distinct from the
// package's shared container.
type postgresContainer struct {
	name string
	dsn  string
}

// startPostgresContainer starts a new postgres:16 container, waits for it
// to accept connections, and registers cleanup to remove it when the test
// completes.
func startPostgresContainer(t *testing.T) *postgresContainer {
	t.Helper()

	name := fmt.Sprintf("homestead-e2e-postgres-%d", time.Now().UnixNano())
	runArgs := []string{
		"run", "-d",
		"--name", name,
		"-e", "POSTGRES_PASSWORD=postgres",
		"-e", "POSTGRES_USER=postgres",
		"-e", "POSTGRES_DB=homestead_e2e",
		"-p", "127.0.0.1::5432",
		"postgres:16",
	}
	if out, err := exec.Command("docker", runArgs...).CombinedOutput(); err != nil {
		t.Fatalf("starting postgres container: %v: %s", err, out)
	}
	t.Cleanup(func() {
		exec.Command("docker", "rm", "-f", name).Run()
	})

	hostPort, err := containerHostPort(name, "5432/tcp")
	if err != nil {
		t.Fatalf("getting postgres container port: %v", err)
	}

	pc := &postgresContainer{
		name: name,
		dsn:  fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%s/homestead_e2e?sslmode=disable", hostPort),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := waitForPostgres(ctx, pc.dsn); err != nil {
		t.Fatalf("waiting for postgres container: %v", err)
	}

	return pc
}

// stop stops the container without removing it, simulating the database
// becoming unreachable.
func (pc *postgresContainer) stop(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("docker", "stop", pc.name).CombinedOutput(); err != nil {
		t.Fatalf("stopping postgres container: %v: %s", err, out)
	}
}

// start restarts a previously-stopped container and waits for it to
// accept connections again.
func (pc *postgresContainer) start(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("docker", "start", pc.name).CombinedOutput(); err != nil {
		t.Fatalf("starting postgres container: %v: %s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := waitForPostgres(ctx, pc.dsn); err != nil {
		t.Fatalf("waiting for postgres container to become ready: %v", err)
	}
}

// queryPipelineEventCount returns the number of pipeline_events rows
// matching eventType whose message contains messageSubstr, connecting
// directly to dsn.
func queryPipelineEventCount(t *testing.T, dsn, eventType, messageSubstr string) int {
	t.Helper()

	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connecting to state store: %v", err)
	}
	defer pool.Close()

	var count int
	err = pool.QueryRow(context.Background(),
		`SELECT count(*) FROM pipeline_events WHERE event_type = $1 AND message LIKE $2`,
		eventType, "%"+messageSubstr+"%",
	).Scan(&count)
	if err != nil {
		t.Fatalf("querying pipeline_events: %v", err)
	}
	return count
}
