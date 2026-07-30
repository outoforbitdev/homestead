// internal/providers/config/provider_test.go
package config

import (
	"context"
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// fakeConfigProvider exists only to confirm ConfigProvider's method set is
// satisfiable as declared; it is not used by any other test.
type fakeConfigProvider struct{}

func (fakeConfigProvider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error) {
	return nil, lastHash, nil
}

var _ ConfigProvider = fakeConfigProvider{}

func TestFakeConfigProvider_UnchangedReturnsLastHash(t *testing.T) {
	var p ConfigProvider = fakeConfigProvider{}
	m, hash, err := p.Fetch(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("Fetch() returned unexpected error: %v", err)
	}
	if m != nil {
		t.Errorf("Fetch() manifest = %v, want nil for an unchanged fetch", m)
	}
	if hash != "abc123" {
		t.Errorf("Fetch() hash = %q, want %q", hash, "abc123")
	}
}
