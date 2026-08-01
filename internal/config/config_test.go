package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTempConfig(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("writing temp config: %v", err)
	}
	return path
}

const validConfig = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    branch: main
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519
    poll_interval: 60s

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres

log_level: info

deployment:
  max_retries: 3
  retry_base_interval: 30s

health:
  bind_address: 127.0.0.1
  port: 9090
`

func TestLoad_ValidConfig(t *testing.T) {
	path := writeTempConfig(t, validConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.ConfigProvider.Type != "git" {
		t.Errorf("ConfigProvider.Type = %q, want %q", cfg.ConfigProvider.Type, "git")
	}
	if cfg.ConfigProvider.Git.RepoURL != "git@github.com:outoforbitdev/config-applications.git" {
		t.Errorf("ConfigProvider.Git.RepoURL = %q, want the configured repo URL", cfg.ConfigProvider.Git.RepoURL)
	}
	if time.Duration(cfg.ConfigProvider.Git.PollInterval) != 60*time.Second {
		t.Errorf("ConfigProvider.Git.PollInterval = %v, want 60s", time.Duration(cfg.ConfigProvider.Git.PollInterval))
	}
	if cfg.SecretProvider.Infisical.URL != "https://infisical.mylab.com" {
		t.Errorf("SecretProvider.Infisical.URL = %q, want the configured URL", cfg.SecretProvider.Infisical.URL)
	}
	if cfg.StateStore.Type != "postgres" {
		t.Errorf("StateStore.Type = %q, want %q", cfg.StateStore.Type, "postgres")
	}
	if cfg.Health.Port != 9090 {
		t.Errorf("Health.Port = %d, want 9090", cfg.Health.Port)
	}
}

func TestLoad_DeploymentHealthTimeoutExplicitValuePreserved(t *testing.T) {
	const withHealthTimeout = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres

deployment:
  max_retries: 1
  retry_base_interval: 1s
  health_timeout: 5s
`
	path := writeTempConfig(t, withHealthTimeout)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if time.Duration(cfg.Deployment.HealthTimeout) != 5*time.Second {
		t.Errorf("Deployment.HealthTimeout = %v, want 5s (explicit value must not be overwritten by the default)", time.Duration(cfg.Deployment.HealthTimeout))
	}
}

func TestLoad_DefaultsApplied(t *testing.T) {
	const minimalConfig = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, minimalConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.ConfigProvider.Git.Branch != "main" {
		t.Errorf("default ConfigProvider.Git.Branch = %q, want %q", cfg.ConfigProvider.Git.Branch, "main")
	}
	if time.Duration(cfg.ConfigProvider.Git.PollInterval) != 60*time.Second {
		t.Errorf("default ConfigProvider.Git.PollInterval = %v, want 60s", time.Duration(cfg.ConfigProvider.Git.PollInterval))
	}
	if cfg.LogLevel != "info" {
		t.Errorf("default LogLevel = %q, want %q", cfg.LogLevel, "info")
	}
	if cfg.Deployment.MaxRetries != 3 {
		t.Errorf("default Deployment.MaxRetries = %d, want 3", cfg.Deployment.MaxRetries)
	}
	if time.Duration(cfg.Deployment.RetryBaseInterval) != 30*time.Second {
		t.Errorf("default Deployment.RetryBaseInterval = %v, want 30s", time.Duration(cfg.Deployment.RetryBaseInterval))
	}
	if time.Duration(cfg.Deployment.HealthTimeout) != 2*time.Minute {
		t.Errorf("default Deployment.HealthTimeout = %v, want 2m", time.Duration(cfg.Deployment.HealthTimeout))
	}
	if cfg.Health.BindAddress != "127.0.0.1" {
		t.Errorf("default Health.BindAddress = %q, want %q", cfg.Health.BindAddress, "127.0.0.1")
	}
	if cfg.Health.Port != 9090 {
		t.Errorf("default Health.Port = %d, want 9090", cfg.Health.Port)
	}
}

func TestLoad_MissingRequiredField(t *testing.T) {
	const missingRepoURL = `
config_provider:
  type: git
  git:
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, missingRepoURL)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want an error naming the missing field")
	}
	const wantSubstring = "config_provider.git.repo_url is required"
	if got := err.Error(); !contains(got, wantSubstring) {
		t.Errorf("Load() error = %q, want it to contain %q", got, wantSubstring)
	}
}

func TestLoad_UnsupportedProviderType(t *testing.T) {
	const badType = `
config_provider:
  type: subversion
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, badType)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want an error naming the unsupported type")
	}
	const wantSubstring = `config_provider.type "subversion" is not a supported config provider type`
	if got := err.Error(); !contains(got, wantSubstring) {
		t.Errorf("Load() error = %q, want it to contain %q", got, wantSubstring)
	}
}

func TestLoad_MalformedYAML(t *testing.T) {
	path := writeTempConfig(t, "config_provider: [this is not, valid: yaml")

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want a YAML parse error")
	}
}

func TestLoad_HealthPortOutOfRange(t *testing.T) {
	const badPort = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres

health:
  bind_address: 127.0.0.1
  port: 70000
`
	path := writeTempConfig(t, badPort)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want an error naming health.port")
	}
	const wantSubstring = "health.port"
	if got := err.Error(); !contains(got, wantSubstring) {
		t.Errorf("Load() error = %q, want it to contain %q", got, wantSubstring)
	}
}

func TestLoad_HealthBindAddressNotLoopback(t *testing.T) {
	const nonLoopback = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres

health:
  bind_address: 0.0.0.0
  port: 9090
`
	path := writeTempConfig(t, nonLoopback)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load() returned nil error, want an error naming health.bind_address")
	}
	got := err.Error()
	if !contains(got, "health.bind_address") {
		t.Errorf("Load() error = %q, want it to contain %q", got, "health.bind_address")
	}
	if !contains(got, "loopback") {
		t.Errorf("Load() error = %q, want it to mention %q", got, "loopback")
	}
}

func TestLoad_HealthBindAddressLoopbackAccepted(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "::1"} {
		addr := addr
		t.Run(addr, func(t *testing.T) {
			loopbackConfig := `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres

health:
  bind_address: ` + addr + `
  port: 9090
`
			path := writeTempConfig(t, loopbackConfig)

			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load() returned unexpected error for loopback bind_address %q: %v", addr, err)
			}
			if cfg.Health.BindAddress != addr {
				t.Errorf("Health.BindAddress = %q, want %q", cfg.Health.BindAddress, addr)
			}
		})
	}
}

func TestLoad_FileNotFound(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yml"))
	if err == nil {
		t.Fatal("Load() returned nil error, want a file-not-found error")
	}
}

func TestLoad_DefaultsApplied_InfisicalEnvironment(t *testing.T) {
	const minimalConfig = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com

state_store:
  type: postgres
`
	path := writeTempConfig(t, minimalConfig)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.SecretProvider.Infisical.Environment != "prod" {
		t.Errorf("default SecretProvider.Infisical.Environment = %q, want %q", cfg.SecretProvider.Infisical.Environment, "prod")
	}
}

func TestLoad_InfisicalEnvironmentExplicitValuePreserved(t *testing.T) {
	const withEnvironment = `
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com
    environment: staging

state_store:
  type: postgres
`
	path := writeTempConfig(t, withEnvironment)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() returned unexpected error: %v", err)
	}

	if cfg.SecretProvider.Infisical.Environment != "staging" {
		t.Errorf("SecretProvider.Infisical.Environment = %q, want %q (explicit value must not be overwritten by the default)", cfg.SecretProvider.Infisical.Environment, "staging")
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
