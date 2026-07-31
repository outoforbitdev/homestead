package infisical

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Config holds the values needed to construct a Provider: the Infisical
// instance URL, environment slug, and Machine Identity credentials
// (technical-design.md Section 7.1).
type Config struct {
	URL          string
	Environment  string
	ClientID     string
	ClientSecret string
}

// Provider implements github.com/outoforbitdev/homestead/internal/providers/secret.SecretProvider
// against a real Infisical instance, authenticating via Universal Auth and
// caching the resulting access token until shortly before it expires.
type Provider struct {
	cfg    Config
	client *client

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
}

// NewProvider constructs a Provider from cfg. It performs no network call
// itself; authentication happens lazily on first use.
func NewProvider(cfg Config) *Provider {
	return &Provider{
		cfg:    cfg,
		client: newClient(cfg.URL),
	}
}

// tokenRefreshMargin is how long before the token's reported expiry a
// cached token is treated as expired, so a request in flight doesn't race
// the token expiring mid-call.
const tokenRefreshMargin = 10 * time.Second

// accessTokenLocked returns a valid access token, logging in again if the
// cached one is missing or within tokenRefreshMargin of expiring. Caller
// must hold p.mu.
func (p *Provider) accessTokenLocked(ctx context.Context) (string, error) {
	if p.accessToken != "" && time.Now().Before(p.expiresAt) {
		return p.accessToken, nil
	}

	resp, err := p.client.login(ctx, p.cfg.ClientID, p.cfg.ClientSecret)
	if err != nil {
		return "", fmt.Errorf("infisical: authenticating: %w", err)
	}
	p.accessToken = resp.AccessToken
	p.expiresAt = time.Now().Add(time.Duration(resp.ExpiresIn)*time.Second - tokenRefreshMargin)
	return p.accessToken, nil
}

// GetSecrets retrieves all requested keys from the given project in a
// single call, returning an error naming any requested key that Infisical
// did not return (technical-design.md Section 7.2).
func (p *Provider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	p.mu.Lock()
	token, err := p.accessTokenLocked(ctx)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}

	entries, err := p.client.listSecrets(ctx, token, projectRef, p.cfg.Environment)
	if err != nil {
		return nil, fmt.Errorf("infisical: fetching secrets for project %s: %w", projectRef, err)
	}

	byKey := make(map[string]string, len(entries))
	for _, e := range entries {
		byKey[e.Key] = e.Value
	}

	result := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok := byKey[k]
		if !ok {
			return nil, fmt.Errorf("infisical: project %s has no secret named %q", projectRef, k)
		}
		result[k] = v
	}
	return result, nil
}

// SetSecret writes a single key/value pair to the given project, creating
// it if absent or overwriting it if present. Infisical's API has no native
// upsert endpoint, so this tries create first and falls back to update on
// any create failure (technical-design.md Section 7.3).
func (p *Provider) SetSecret(ctx context.Context, projectRef string, key string, value string) error {
	p.mu.Lock()
	token, err := p.accessTokenLocked(ctx)
	p.mu.Unlock()
	if err != nil {
		return err
	}

	createErr := p.client.createSecret(ctx, token, projectRef, p.cfg.Environment, key, value)
	if createErr == nil {
		return nil
	}
	if updateErr := p.client.updateSecret(ctx, token, projectRef, p.cfg.Environment, key, value); updateErr != nil {
		return fmt.Errorf("infisical: writing secret %q to project %s: create failed: %v; update fallback also failed: %w", key, projectRef, createErr, updateErr)
	}
	return nil
}

// Ping reports whether Infisical is reachable and the configured Machine
// Identity credentials are valid, by performing a live login request on
// every call. This deliberately bypasses the cached token used by
// GetSecrets/SetSecret: a healthy /status reading must reflect whether
// Infisical is reachable right now, not merely whether it was reachable
// whenever the cached token was last obtained (which could be up to
// tokenRefreshMargin's TTL ago). Used by internal/health's /status
// aggregation.
func (p *Provider) Ping(ctx context.Context) error {
	_, err := p.client.login(ctx, p.cfg.ClientID, p.cfg.ClientSecret)
	return err
}
