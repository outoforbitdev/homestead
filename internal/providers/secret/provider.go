// internal/providers/secret/provider.go
package secret

import "context"

// SecretProvider retrieves secret values by key at deploy time.
type SecretProvider interface {
	// GetSecrets retrieves all requested keys from the given project in a single call.
	// Returns a map of env var name to secret value.
	GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error)

	// SetSecret writes a single key/value pair to the given project, creating or
	// overwriting it. Used by the database cluster provisioning pipeline (Section 12)
	// to store generated per-consumer database credentials. Not used for any other
	// purpose, the agent does not otherwise write to the secret store.
	SetSecret(ctx context.Context, projectRef string, key string, value string) error
}
