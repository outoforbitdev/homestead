package database

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestComposeYAML_IsValidYAMLWithExpectedShape(t *testing.T) {
	got := ComposeYAML("myapp-postgres")

	var parsed map[string]interface{}
	if err := yaml.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("ComposeYAML() did not produce valid YAML: %v\n%s", err, got)
	}

	if !strings.Contains(got, "image: postgres:16") {
		t.Errorf("ComposeYAML() = %q, want the postgres:16 image", got)
	}
	if !strings.Contains(got, "POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}") {
		t.Errorf("ComposeYAML() = %q, want POSTGRES_PASSWORD interpolated from the environment, not embedded literally", got)
	}
	if !strings.Contains(got, "homestead_cluster_myapp-postgres") {
		t.Errorf("ComposeYAML() = %q, want it to attach to the cluster's dedicated network", got)
	}
	if !strings.Contains(got, "external: true") {
		t.Errorf("ComposeYAML() = %q, want the network declared external (created separately by network.EnsureNetwork, not by this compose file)", got)
	}
	if !strings.Contains(got, "healthcheck") || !strings.Contains(got, "pg_isready") {
		t.Errorf("ComposeYAML() = %q, want a pg_isready healthcheck", got)
	}
}
