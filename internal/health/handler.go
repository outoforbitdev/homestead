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
