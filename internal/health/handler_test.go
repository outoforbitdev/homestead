package health

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// fakeStateStoreChecker is a test double for StateStoreChecker. If block
// is non-zero, Ping waits for that long or until ctx is cancelled,
// whichever comes first, so tests can simulate a hung database without
// waiting out the full block duration once a timeout fires.
type fakeStateStoreChecker struct {
	err   error
	block time.Duration
}

func (f fakeStateStoreChecker) Ping(ctx context.Context) error {
	if f.block > 0 {
		select {
		case <-time.After(f.block):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.err
}

// fakeSecretProviderChecker is a test double for SecretProviderChecker. If
// block is non-zero, Ping waits for that long or until ctx is cancelled,
// whichever comes first, so tests can simulate a hung secret provider
// without waiting out the full block duration once a timeout fires.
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

func TestHandleHealth_ReturnsOK(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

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

	Handler(status, fakeStateStoreChecker{err: errors.New("db down")}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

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
	status.RecordSecretProviderPoll(true)

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status, fakeStateStoreChecker{}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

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
	if !body.SecretProvider.Reachable {
		t.Errorf("body.SecretProvider.Reachable = false, want true")
	}
}

func TestHandleStatus_ConfigProviderUnreachableReturns503(t *testing.T) {
	status := NewStatus()
	status.RecordConfigProviderPoll(false, "")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(status, fakeStateStoreChecker{}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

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

	Handler(status, fakeStateStoreChecker{err: errors.New("connection refused")}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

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

// TestHandleStatus_HungStateStorePingTimesOutPromptly confirms that a
// state store whose Ping hangs does not block the /status response for
// the full hang duration: handleStatus bounds the ping with its own
// timeout (Finding 2 of the Milestone 4 final review), independent of the
// request context, so a hung database is reported as unreachable quickly
// rather than exhausting the connection pool by holding a slot open.
func TestHandleStatus_HungStateStorePingTimesOutPromptly(t *testing.T) {
	original := pingTimeout
	pingTimeout = 50 * time.Millisecond
	defer func() { pingTimeout = original }()

	status := NewStatus()
	status.RecordConfigProviderPoll(true, "abc123")

	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	start := time.Now()
	Handler(status, fakeStateStoreChecker{block: 500 * time.Millisecond}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)
	elapsed := time.Since(start)

	if elapsed > 300*time.Millisecond {
		t.Errorf("handleStatus took %v, want well under the fake's 500ms block duration since the ping should have timed out at ~50ms", elapsed)
	}

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}

	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshaling response body: %v", err)
	}
	if body.StateStore.Reachable {
		t.Error("body.StateStore.Reachable = true, want false for a hung ping that exceeded pingTimeout")
	}
}

func TestHandleStatus_NoPollYetReturns503(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestHandleStatus_ContentTypeIsJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	rec := httptest.NewRecorder()

	Handler(NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{}).ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json")
	}
}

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
