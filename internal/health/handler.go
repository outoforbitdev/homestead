package health

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// StateStoreChecker reports whether the state store is currently
// reachable. *pgxpool.Pool (github.com/jackc/pgx/v5/pgxpool) satisfies
// this interface via its own Ping method, so it can be passed directly
// without a wrapper.
type StateStoreChecker interface {
	Ping(ctx context.Context) error
}

// statusResponse is the JSON body returned by GET /status. Later
// milestones add secret_provider and backup_container fields to this same
// struct as those providers land.
type statusResponse struct {
	Status         string               `json:"status"`
	ConfigProvider ConfigProviderStatus `json:"config_provider"`
	StateStore     StateStoreStatus     `json:"state_store"`
}

// Handler returns an http.Handler serving GET /health and GET /status
// against status and stateStore (technical-design.md Section 4.6). Both
// endpoints are read-only and unauthenticated, consistent with the server
// being bound to loopback only.
func Handler(status *Status, stateStore StateStoreChecker) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", handleHealth)
	mux.HandleFunc("/status", handleStatus(status, stateStore))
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
func handleStatus(status *Status, stateStore StateStoreChecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cp := status.ConfigProvider()

		now := time.Now().UTC()
		ssReachable := stateStore.Ping(r.Context()) == nil
		ss := StateStoreStatus{
			DependencyStatus: DependencyStatus{
				Reachable:  ssReachable,
				LastPollAt: &now,
			},
		}

		resp := statusResponse{
			Status:         "ok",
			ConfigProvider: cp,
			StateStore:     ss,
		}

		code := http.StatusOK
		if !cp.Reachable || !ss.Reachable {
			resp.Status = "degraded"
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(resp)
	}
}
