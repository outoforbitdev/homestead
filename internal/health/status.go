package health

import (
	"sync"
	"time"
)

// DependencyStatus is the reachability information common to every
// dependency reported by GET /status: whether it is currently reachable,
// and when that was last determined.
type DependencyStatus struct {
	Reachable  bool       `json:"reachable"`
	LastPollAt *time.Time `json:"last_poll_at,omitempty"`
}

// ConfigProviderStatus is the config_provider section of the GET /status
// JSON body (technical-design.md Section 4.6).
type ConfigProviderStatus struct {
	DependencyStatus
	LastManifestHash string `json:"last_manifest_hash,omitempty"`
}

// StateStoreStatus is the state_store section of the GET /status JSON
// body. Unlike the config provider, which is polled periodically, state
// store reachability is checked live on every /status request (a database
// ping is cheap and gives the freshest possible answer), so nothing in
// this package records it in advance; see internal/health's Handler.
type StateStoreStatus struct {
	DependencyStatus
}

// SecretProviderStatus is the secret_provider entry in GET /status's JSON
// body.
type SecretProviderStatus struct {
	DependencyStatus
}

// Status is a thread-safe holder of the dependency status the /status
// endpoint reports on. The polling loop calls RecordConfigProviderPoll
// after every fetch attempt; the HTTP handler reads a snapshot via
// ConfigProvider.
type Status struct {
	mu             sync.RWMutex
	configProvider ConfigProviderStatus
	secretProvider SecretProviderStatus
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
// this particular poll changed it). LastPollAt only advances when
// reachable is true, since it reflects the last successful poll, not
// merely the last attempt; on an unreachable poll it is left unchanged
// (nil if there has never been a successful poll yet).
func (s *Status) RecordConfigProviderPoll(reachable bool, manifestHash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lastPollAt := s.configProvider.LastPollAt
	if reachable {
		now := time.Now().UTC()
		lastPollAt = &now
	}
	s.configProvider = ConfigProviderStatus{
		DependencyStatus: DependencyStatus{
			Reachable:  reachable,
			LastPollAt: lastPollAt,
		},
		LastManifestHash: manifestHash,
	}
}

// ConfigProvider returns a snapshot of the current config provider status.
func (s *Status) ConfigProvider() ConfigProviderStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configProvider
}

// RecordSecretProviderPoll updates the secret provider's reachability and
// last-poll timestamp.
func (s *Status) RecordSecretProviderPoll(reachable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.secretProvider.Reachable = reachable
	s.secretProvider.LastPollAt = &now
}

// SecretProvider returns a snapshot of the secret provider's current status.
func (s *Status) SecretProvider() SecretProviderStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.secretProvider
}
