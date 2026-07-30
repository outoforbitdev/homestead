// internal/providers/config/provider.go
package config

import (
	"context"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// ConfigProvider reads the deployment manifest from the configured source.
type ConfigProvider interface {
	// Fetch returns the current manifest and its content hash.
	// If hash equals lastHash, the manifest is unchanged: returns (nil, lastHash, nil).
	// Implementations must validate git and any other required dependencies on first call.
	Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error)
}
