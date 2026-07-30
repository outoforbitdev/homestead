package providers

import (
	"context"
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
)

type stubConfigProvider struct{}

func (stubConfigProvider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error) {
	return nil, lastHash, nil
}

func TestRegistry_NewConfigProvider_Unregistered(t *testing.T) {
	r := NewRegistry()
	_, err := r.NewConfigProvider("git", nil)
	if err == nil {
		t.Fatal("NewConfigProvider() returned nil error for an unregistered type, want an error")
	}
}

func TestRegistry_NewConfigProvider_Registered(t *testing.T) {
	r := NewRegistry()
	r.RegisterConfigProvider("git", func(rawConfig map[string]interface{}) (configprovider.ConfigProvider, error) {
		return stubConfigProvider{}, nil
	})

	p, err := r.NewConfigProvider("git", nil)
	if err != nil {
		t.Fatalf("NewConfigProvider() returned unexpected error: %v", err)
	}
	if p == nil {
		t.Fatal("NewConfigProvider() returned nil provider")
	}
}

func TestRegistry_NewSecretProvider_Unregistered(t *testing.T) {
	r := NewRegistry()
	_, err := r.NewSecretProvider("infisical", nil)
	if err == nil {
		t.Fatal("NewSecretProvider() returned nil error for an unregistered type, want an error")
	}
}

func TestRegistry_NewStateStore_Unregistered(t *testing.T) {
	r := NewRegistry()
	_, err := r.NewStateStore("postgres", nil)
	if err == nil {
		t.Fatal("NewStateStore() returned nil error for an unregistered type, want an error")
	}
}
