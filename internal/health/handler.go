package health

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// pingTimeout bounds how long a single /status request will wait on the
// state store's Ping before treating it as unreachable. It is derived
// from the request context rather than relied on alone, so a client
// disconnect still cancels the ping promptly. Bounding it independently of
// http.Server.WriteTimeout prevents a hung (not just refused) database
// from holding a connection pool slot open for the full request timeout,
// which would otherwise starve the agent's own writes that share the pool.
//
// This is a var rather than a const so tests can shorten it to keep a
// simulated-timeout test fast, without waiting out the real production
// duration.
var pingTimeout = 2 * time.Second

// StateStoreChecker reports whether the state store is currently
// reachable. *pgxpool.Pool (github.com/jackc/pgx/v5/pgxpool) satisfies
// this interface via its own Ping method, so it can be passed directly
// without a wrapper.
type StateStoreChecker interface {
	Ping(ctx context.Context) error
}

// SecretProviderChecker is satisfied by any secret provider that can be
// pinged for reachability, structurally satisfied by
// *infisical.Provider without an explicit import.
type SecretProviderChecker interface {
	Ping(ctx context.Context) error
}

// statusResponse is the JSON body returned by GET /status. Later
// milestones add backup_container fields to this same struct as that
// provider lands.
type statusResponse struct {
	Status         string               `json:"status"`
	ConfigProvider ConfigProviderStatus `json:"config_provider"`
	StateStore     StateStoreStatus     `json:"state_store"`
	SecretProvider SecretProviderStatus `json:"secret_provider"`
}

// Handler returns an http.Handler serving GET /health and GET /status
// against status, stateStore, and secretProvider (technical-design.md
// Section 4.6). Both endpoints are read-only and unauthenticated,
// consistent with the server being bound to loopback only.
func Handler(status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", handleHealth)
	mux.HandleFunc("/status", handleStatus(status, stateStore, secretProvider))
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
// detail. It responds 200 OK only if every dependency is reachable, or
// 503 Service Unavailable with the same JSON body otherwise.
func handleStatus(status *Status, stateStore StateStoreChecker, secretProvider SecretProviderChecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cp := status.ConfigProvider()

		now := time.Now().UTC()
		pingCtx, cancel := context.WithTimeout(r.Context(), pingTimeout)
		ssReachable := stateStore.Ping(pingCtx) == nil
		cancel()
		ss := StateStoreStatus{
			DependencyStatus: DependencyStatus{
				Reachable:  ssReachable,
				LastPollAt: &now,
			},
		}

		spCtx, spCancel := context.WithTimeout(r.Context(), pingTimeout)
		spReachable := secretProvider.Ping(spCtx) == nil
		spCancel()
		sp := SecretProviderStatus{
			DependencyStatus: DependencyStatus{
				Reachable:  spReachable,
				LastPollAt: &now,
			},
		}

		resp := statusResponse{
			Status:         "ok",
			ConfigProvider: cp,
			StateStore:     ss,
			SecretProvider: sp,
		}

		code := http.StatusOK
		if !cp.Reachable || !ss.Reachable || !sp.Reachable {
			resp.Status = "degraded"
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(resp)
	}
}
