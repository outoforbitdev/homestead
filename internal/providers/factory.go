package providers

import (
	"fmt"

	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// ConfigProviderFactory constructs a ConfigProvider from the provider-specific
// configuration value (e.g. config.GitConfig) decoded under config_provider.<type>
// in agent.yml.
type ConfigProviderFactory func(rawConfig interface{}) (configprovider.ConfigProvider, error)

// SecretProviderFactory constructs a SecretProvider from the provider-specific configuration value.
type SecretProviderFactory func(rawConfig interface{}) (secret.SecretProvider, error)

// StateStoreFactory constructs a StateStore from the provider-specific configuration value.
type StateStoreFactory func(rawConfig interface{}) (state.StateStore, error)

// Registry selects and constructs provider implementations by the "type"
// field in agent.yml (Section 5.2). Adding a new implementation requires
// only registering a factory here, no changes to agent core logic.
type Registry struct {
	configProviders map[string]ConfigProviderFactory
	secretProviders map[string]SecretProviderFactory
	stateStores     map[string]StateStoreFactory
}

// NewRegistry returns an empty Registry. Later milestones call Register* on
// it during startup before any New* constructor is used.
func NewRegistry() *Registry {
	return &Registry{
		configProviders: make(map[string]ConfigProviderFactory),
		secretProviders: make(map[string]SecretProviderFactory),
		stateStores:     make(map[string]StateStoreFactory),
	}
}

// RegisterConfigProvider registers a factory for the given config provider type.
func (r *Registry) RegisterConfigProvider(providerType string, factory ConfigProviderFactory) {
	r.configProviders[providerType] = factory
}

// RegisterSecretProvider registers a factory for the given secret provider type.
func (r *Registry) RegisterSecretProvider(providerType string, factory SecretProviderFactory) {
	r.secretProviders[providerType] = factory
}

// RegisterStateStore registers a factory for the given state store type.
func (r *Registry) RegisterStateStore(providerType string, factory StateStoreFactory) {
	r.stateStores[providerType] = factory
}

// NewConfigProvider constructs a config provider using the factory registered for that type, returning an error if none is registered.
// rawConfig is the provider-specific configuration value forwarded as-is to the registered factory.
func (r *Registry) NewConfigProvider(providerType string, rawConfig interface{}) (configprovider.ConfigProvider, error) {
	factory, ok := r.configProviders[providerType]
	if !ok {
		return nil, fmt.Errorf("no config provider registered for type %q", providerType)
	}
	return factory(rawConfig)
}

// NewSecretProvider constructs a secret provider using the factory registered for that type, returning an error if none is registered.
// rawConfig is the provider-specific configuration value forwarded as-is to the registered factory.
func (r *Registry) NewSecretProvider(providerType string, rawConfig interface{}) (secret.SecretProvider, error) {
	factory, ok := r.secretProviders[providerType]
	if !ok {
		return nil, fmt.Errorf("no secret provider registered for type %q", providerType)
	}
	return factory(rawConfig)
}

// NewStateStore constructs a state store using the factory registered for that type, returning an error if none is registered.
// rawConfig is the provider-specific configuration value forwarded as-is to the registered factory.
func (r *Registry) NewStateStore(providerType string, rawConfig interface{}) (state.StateStore, error) {
	factory, ok := r.stateStores[providerType]
	if !ok {
		return nil, fmt.Errorf("no state store registered for type %q", providerType)
	}
	return factory(rawConfig)
}
