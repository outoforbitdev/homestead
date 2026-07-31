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

// TestProvider_Ping_DetectsOutageAfterPriorSuccessfulLogin confirms that
// Ping performs a live login on every call rather than reporting success
// from a cached token. A prior successful GetSecrets call caches a valid
// token; if Ping merely reused that cache, it would keep reporting healthy
// even after the server starts failing (Finding 1 of the Milestone 5 final
// review).
func TestProvider_Ping_DetectsOutageAfterPriorSuccessfulLogin(t *testing.T) {
	var loginCount int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/secrets" {
			json.NewEncoder(w).Encode(map[string]interface{}{"secrets": []map[string]string{}})
			return
		}
		n := atomic.AddInt32(&loginCount, 1)
		// The first two logins succeed: one for the initial Ping, one for
		// the GetSecrets call that follows (which needs its own fresh
		// login, since Ping deliberately does not populate the cache).
		// Every login after that fails, simulating an outage that starts
		// only once the provider has already proven it can reach
		// Infisical.
		if n <= 2 {
			json.NewEncoder(w).Encode(map[string]interface{}{"accessToken": "tok", "expiresIn": 3600})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	p := NewProvider(Config{URL: server.URL, Environment: "prod", ClientID: "id", ClientSecret: "secret"})
	if err := p.Ping(context.Background()); err != nil {
		t.Fatalf("first Ping() returned unexpected error: %v", err)
	}
	if _, err := p.GetSecrets(context.Background(), "proj-1", nil); err != nil {
		t.Fatalf("GetSecrets() returned unexpected error: %v", err)
	}
	if err := p.Ping(context.Background()); err == nil {
		t.Error("second Ping() returned nil error after the server started failing, want an error (Ping must not report success from a stale cached token)")
	}
}
