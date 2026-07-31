package infisical

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_Login_ReturnsAccessTokenAndExpiry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/universal-auth/login" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decoding request body: %v", err)
		}
		if body["clientId"] != "test-client-id" || body["clientSecret"] != "test-client-secret" {
			t.Fatalf("unexpected login body: %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"accessToken": "fake-token",
			"expiresIn":   3600,
		})
	}))
	defer server.Close()

	c := newClient(server.URL)
	resp, err := c.login(context.Background(), "test-client-id", "test-client-secret")
	if err != nil {
		t.Fatalf("login() returned unexpected error: %v", err)
	}
	if resp.AccessToken != "fake-token" {
		t.Errorf("AccessToken = %q, want %q", resp.AccessToken, "fake-token")
	}
	if resp.ExpiresIn != 3600 {
		t.Errorf("ExpiresIn = %d, want 3600", resp.ExpiresIn)
	}
}

func TestClient_Login_NonOKStatusReturnsDescriptiveError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"message":"invalid credentials"}`))
	}))
	defer server.Close()

	c := newClient(server.URL)
	_, err := c.login(context.Background(), "bad-id", "bad-secret")
	if err == nil {
		t.Fatal("login() returned nil error, want an error for a 401 response")
	}
}

func TestClient_ListSecrets_ReturnsDecodedEntries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v4/secrets" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer fake-token" {
			t.Errorf("Authorization header = %q, want %q", got, "Bearer fake-token")
		}
		if got := r.URL.Query().Get("projectId"); got != "proj-1" {
			t.Errorf("projectId query = %q, want %q", got, "proj-1")
		}
		if got := r.URL.Query().Get("environment"); got != "prod" {
			t.Errorf("environment query = %q, want %q", got, "prod")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"secrets": []map[string]string{
				{"secretKey": "API_KEY", "secretValue": "abc123"},
				{"secretKey": "DB_PASSWORD", "secretValue": "hunter2"},
			},
		})
	}))
	defer server.Close()

	c := newClient(server.URL)
	entries, err := c.listSecrets(context.Background(), "fake-token", "proj-1", "prod")
	if err != nil {
		t.Fatalf("listSecrets() returned unexpected error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("listSecrets() returned %d entries, want 2", len(entries))
	}
	if entries[0].Key != "API_KEY" || entries[0].Value != "abc123" {
		t.Errorf("entries[0] = %+v, want {API_KEY abc123}", entries[0])
	}
	if entries[1].Key != "DB_PASSWORD" || entries[1].Value != "hunter2" {
		t.Errorf("entries[1] = %+v, want {DB_PASSWORD hunter2}", entries[1])
	}
}

func TestClient_CreateSecret_SendsExpectedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v4/secrets/NEW_KEY" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["projectId"] != "proj-1" || body["environment"] != "prod" || body["secretValue"] != "value1" {
			t.Fatalf("unexpected create body: %+v", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	c := newClient(server.URL)
	if err := c.createSecret(context.Background(), "fake-token", "proj-1", "prod", "NEW_KEY", "value1"); err != nil {
		t.Fatalf("createSecret() returned unexpected error: %v", err)
	}
}

func TestClient_CreateSecret_NonOKStatusReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()

	c := newClient(server.URL)
	err := c.createSecret(context.Background(), "fake-token", "proj-1", "prod", "EXISTING_KEY", "value1")
	if err == nil {
		t.Fatal("createSecret() returned nil error, want an error for a 409 response")
	}
}

func TestClient_UpdateSecret_SendsExpectedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/api/v4/secrets/EXISTING_KEY" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["projectId"] != "proj-1" || body["environment"] != "prod" || body["secretValue"] != "value2" {
			t.Fatalf("unexpected update body: %+v", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	c := newClient(server.URL)
	if err := c.updateSecret(context.Background(), "fake-token", "proj-1", "prod", "EXISTING_KEY", "value2"); err != nil {
		t.Fatalf("updateSecret() returned unexpected error: %v", err)
	}
}
