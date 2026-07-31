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
