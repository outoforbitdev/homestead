// Package infisical implements the SecretProvider interface (Section 7)
// against Infisical's REST API using only the Go standard library, since
// the official SDK pulls in AWS/GCP/OCI/gRPC/OpenTelemetry dependencies
// solely to support unused authentication methods.
package infisical

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// client is a minimal REST client for the subset of Infisical's API the
// agent needs: Universal Auth login, listing secrets, creating a secret,
// and updating a secret.
type client struct {
	baseURL    string
	httpClient *http.Client
}

// newClient returns a client targeting baseURL (e.g.
// "https://app.infisical.com" or a self-hosted instance's URL).
func newClient(baseURL string) *client {
	return &client{
		baseURL:    baseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// loginResponse is the decoded body of a successful Universal Auth login.
type loginResponse struct {
	AccessToken string `json:"accessToken"`
	ExpiresIn   int    `json:"expiresIn"`
}

// login authenticates via Universal Auth (Machine Identity client
// credentials), returning an access token and its lifetime in seconds.
func (c *client) login(ctx context.Context, clientID, clientSecret string) (loginResponse, error) {
	reqBody, err := json.Marshal(map[string]string{
		"clientId":     clientID,
		"clientSecret": clientSecret,
	})
	if err != nil {
		return loginResponse{}, fmt.Errorf("infisical: encoding login request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/auth/universal-auth/login", bytes.NewReader(reqBody))
	if err != nil {
		return loginResponse{}, fmt.Errorf("infisical: building login request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return loginResponse{}, fmt.Errorf("infisical: login request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return loginResponse{}, fmt.Errorf("infisical: login failed: %s", describeErrorResponse(resp))
	}

	var out loginResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return loginResponse{}, fmt.Errorf("infisical: decoding login response: %w", err)
	}
	return out, nil
}

// secretEntry is one decoded entry from a list-secrets response.
type secretEntry struct {
	Key   string
	Value string
}

// listSecrets fetches every secret in the given project and environment in
// a single request.
func (c *client) listSecrets(ctx context.Context, accessToken, projectID, environment string) ([]secretEntry, error) {
	reqURL := fmt.Sprintf("%s/api/v4/secrets?projectId=%s&environment=%s",
		c.baseURL, url.QueryEscape(projectID), url.QueryEscape(environment))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("infisical: building list secrets request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("infisical: list secrets request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("infisical: list secrets failed: %s", describeErrorResponse(resp))
	}

	var decoded struct {
		Secrets []struct {
			SecretKey   string `json:"secretKey"`
			SecretValue string `json:"secretValue"`
		} `json:"secrets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("infisical: decoding list secrets response: %w", err)
	}

	entries := make([]secretEntry, 0, len(decoded.Secrets))
	for _, s := range decoded.Secrets {
		entries = append(entries, secretEntry{Key: s.SecretKey, Value: s.SecretValue})
	}
	return entries, nil
}

// createSecret creates a new secret. Returns an error if one already
// exists with this key (callers wanting create-or-overwrite should fall
// back to updateSecret on error, since Infisical's API has no upsert
// endpoint).
func (c *client) createSecret(ctx context.Context, accessToken, projectID, environment, key, value string) error {
	return c.writeSecret(ctx, http.MethodPost, accessToken, projectID, environment, key, value)
}

// updateSecret overwrites an existing secret's value.
func (c *client) updateSecret(ctx context.Context, accessToken, projectID, environment, key, value string) error {
	return c.writeSecret(ctx, http.MethodPatch, accessToken, projectID, environment, key, value)
}

func (c *client) writeSecret(ctx context.Context, method, accessToken, projectID, environment, key, value string) error {
	reqBody, err := json.Marshal(map[string]string{
		"projectId":   projectID,
		"environment": environment,
		"secretValue": value,
	})
	if err != nil {
		return fmt.Errorf("infisical: encoding secret write request: %w", err)
	}

	reqURL := fmt.Sprintf("%s/api/v4/secrets/%s", c.baseURL, url.PathEscape(key))
	req, err := http.NewRequestWithContext(ctx, method, reqURL, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("infisical: building secret write request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("infisical: secret write request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("infisical: secret write failed: %s", describeErrorResponse(resp))
	}
	return nil
}

// describeErrorResponse reads and summarizes a non-success response body
// for inclusion in an error message, capped to avoid logging an
// unreasonably large body.
func describeErrorResponse(resp *http.Response) string {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Sprintf("status %d: %s", resp.StatusCode, string(body))
}
