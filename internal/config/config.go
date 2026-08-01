package config

import (
	"fmt"
	"net"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration wraps time.Duration so it can be unmarshalled from YAML strings
// like "60s", matching the format used throughout agent.yml.
type Duration time.Duration

// UnmarshalYAML implements yaml.Unmarshaler, parsing a YAML string like "60s"
// into a Duration via time.ParseDuration.
func (d *Duration) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var raw string
	if err := unmarshal(&raw); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// AgentConfig is the schema for /etc/homestead/agent.yml (technical-design.md Section 4.3).
type AgentConfig struct {
	ConfigProvider ConfigProviderConfig `yaml:"config_provider"`
	SecretProvider SecretProviderConfig `yaml:"secret_provider"`
	StateStore     StateStoreConfig     `yaml:"state_store"`
	LogLevel       string               `yaml:"log_level"`
	Deployment     DeploymentConfig     `yaml:"deployment"`
	Health         HealthConfig         `yaml:"health"`
}

// ConfigProviderConfig is the config_provider section of agent.yml, selecting
// and configuring the ConfigProvider implementation to use (Section 5.2).
type ConfigProviderConfig struct {
	Type string    `yaml:"type"`
	Git  GitConfig `yaml:"git"`
}

// GitConfig is the config_provider.git section of agent.yml, used when
// config_provider.type is "git".
type GitConfig struct {
	RepoURL      string   `yaml:"repo_url"`
	Branch       string   `yaml:"branch"`
	LocalPath    string   `yaml:"local_path"`
	SSHKeyPath   string   `yaml:"ssh_key_path"`
	PollInterval Duration `yaml:"poll_interval"`
}

// SecretProviderConfig is the secret_provider section of agent.yml, selecting
// and configuring the SecretProvider implementation to use (Section 5.2).
type SecretProviderConfig struct {
	Type      string          `yaml:"type"`
	Infisical InfisicalConfig `yaml:"infisical"`
}

// InfisicalConfig is the secret_provider.infisical section of agent.yml, used
// when secret_provider.type is "infisical".
type InfisicalConfig struct {
	URL         string `yaml:"url"`
	Environment string `yaml:"environment"`
}

// StateStoreConfig is the state_store section of agent.yml, selecting and
// configuring the StateStore implementation to use (Section 5.2).
type StateStoreConfig struct {
	Type     string         `yaml:"type"`
	Postgres PostgresConfig `yaml:"postgres"`
}

// PostgresConfig currently has no fields of its own: the connection string
// (POSTGRES_DSN) is a bootstrap credential read from the environment
// (Section 5.3), never from agent.yml.
type PostgresConfig struct{}

// DeploymentConfig is the deployment section of agent.yml, controlling retry
// behavior for failed deployments.
type DeploymentConfig struct {
	MaxRetries        int      `yaml:"max_retries"`
	RetryBaseInterval Duration `yaml:"retry_base_interval"`
	HealthTimeout     Duration `yaml:"health_timeout"`
}

// HealthConfig is the health section of agent.yml, controlling where the
// agent's health check endpoint binds and listens.
type HealthConfig struct {
	BindAddress string `yaml:"bind_address"`
	Port        int    `yaml:"port"`
}

// Load reads, parses, defaults, and validates the agent config file at path.
func Load(path string) (*AgentConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading agent config %s: %w", path, err)
	}

	var cfg AgentConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing agent config %s: %w", path, err)
	}

	cfg.applyDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating agent config %s: %w", path, err)
	}

	return &cfg, nil
}

func (c *AgentConfig) applyDefaults() {
	if c.ConfigProvider.Git.Branch == "" {
		c.ConfigProvider.Git.Branch = "main"
	}
	if c.ConfigProvider.Git.PollInterval == 0 {
		c.ConfigProvider.Git.PollInterval = Duration(60 * time.Second)
	}
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if c.Deployment.MaxRetries == 0 {
		c.Deployment.MaxRetries = 3
	}
	if c.Deployment.RetryBaseInterval == 0 {
		c.Deployment.RetryBaseInterval = Duration(30 * time.Second)
	}
	if c.Deployment.HealthTimeout == 0 {
		c.Deployment.HealthTimeout = Duration(2 * time.Minute)
	}
	if c.Health.BindAddress == "" {
		c.Health.BindAddress = "127.0.0.1"
	}
	if c.Health.Port == 0 {
		c.Health.Port = 9090
	}
	if c.SecretProvider.Infisical.Environment == "" {
		c.SecretProvider.Infisical.Environment = "prod"
	}
}

// Validate returns a descriptive error naming the first invalid or missing
// field, so a misconfigured deployment fails loudly and actionably rather
// than with a stack trace (Milestone 1 acceptance criteria).
func (c *AgentConfig) Validate() error {
	if c.ConfigProvider.Type == "" {
		return fmt.Errorf("config_provider.type is required")
	}
	switch c.ConfigProvider.Type {
	case "git":
		if c.ConfigProvider.Git.RepoURL == "" {
			return fmt.Errorf("config_provider.git.repo_url is required")
		}
		if c.ConfigProvider.Git.LocalPath == "" {
			return fmt.Errorf("config_provider.git.local_path is required")
		}
		if c.ConfigProvider.Git.SSHKeyPath == "" {
			return fmt.Errorf("config_provider.git.ssh_key_path is required")
		}
	default:
		return fmt.Errorf("config_provider.type %q is not a supported config provider type", c.ConfigProvider.Type)
	}

	if c.SecretProvider.Type == "" {
		return fmt.Errorf("secret_provider.type is required")
	}
	switch c.SecretProvider.Type {
	case "infisical":
		if c.SecretProvider.Infisical.URL == "" {
			return fmt.Errorf("secret_provider.infisical.url is required")
		}
	default:
		return fmt.Errorf("secret_provider.type %q is not a supported secret provider type", c.SecretProvider.Type)
	}

	if c.StateStore.Type == "" {
		return fmt.Errorf("state_store.type is required")
	}
	if c.StateStore.Type != "postgres" {
		return fmt.Errorf("state_store.type %q is not a supported state store type", c.StateStore.Type)
	}

	if c.Health.Port < 1 || c.Health.Port > 65535 {
		return fmt.Errorf("health.port %d is out of range, must be between 1 and 65535", c.Health.Port)
	}
	ip := net.ParseIP(c.Health.BindAddress)
	if ip == nil {
		return fmt.Errorf("health.bind_address %q is not a valid IP address", c.Health.BindAddress)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("health.bind_address %q is not a loopback address; the health/status endpoints are unauthenticated and must only bind to loopback (127.0.0.1 or ::1)", c.Health.BindAddress)
	}

	return nil
}
