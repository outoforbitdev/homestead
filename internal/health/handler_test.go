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
