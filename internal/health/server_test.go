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
	server, err := NewServer("127.0.0.1", 0, NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{})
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
	first, err := NewServer("127.0.0.1", 0, NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{})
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

	if _, err := NewServer("127.0.0.1", port, NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{}); err == nil {
		t.Fatal("second NewServer() on an already-bound port returned nil error, want a bind error")
	}
}

func TestServer_ShutdownStopsServing(t *testing.T) {
	server, err := NewServer("127.0.0.1", 0, NewStatus(), fakeStateStoreChecker{}, &fakeSecretProviderChecker{})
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
