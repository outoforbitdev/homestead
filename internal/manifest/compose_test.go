package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("creating directory for %s: %v", relPath, err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", relPath, err)
	}
}

const validCompose = `
services:
  api:
    image: myrepo/api:1.2.3
`

func TestValidateComposeReferences_Valid(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{
			{
				Name:     "myapp",
				Compose:  "stacks/myapp.yml",
				Services: map[string]Service{"api": {Type: "application"}},
			},
		},
	}

	if err := ValidateComposeReferences(m, repoRoot); err != nil {
		t.Fatalf("ValidateComposeReferences() returned unexpected error: %v", err)
	}
}

func TestValidateComposeReferences_MissingComposeFile(t *testing.T) {
	repoRoot := t.TempDir()

	m := &Manifest{
		Stacks: []Stack{{Name: "myapp", Compose: "stacks/missing.yml", Services: map[string]Service{"api": {}}}},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want a missing-compose-file error")
	}
	if !contains(err.Error(), "not found") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the file was not found", err.Error())
	}
}

func TestValidateComposeReferences_ServiceNotInComposeFile(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{
			{
				Name:     "myapp",
				Compose:  "stacks/myapp.yml",
				Services: map[string]Service{"worker": {}},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want a service-not-found error")
	}
	if !contains(err.Error(), `service "worker"`) {
		t.Errorf("ValidateComposeReferences() error = %q, want it to name the missing service", err.Error())
	}
}

func TestValidateComposeReferences_GrantReferencesUnknownStack(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]Service{"api": {}}}},
		DatabaseClusters: []DatabaseCluster{
			{
				Name: "myapp-postgres",
				Databases: []Database{
					{
						Name: "myapp",
						Access: []AccessTier{
							{Tier: AccessTierOwner, Grants: []string{"nonexistent/service"}},
						},
					},
				},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want an unknown-stack error")
	}
	if !contains(err.Error(), "unknown stack") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the unknown stack", err.Error())
	}
}

func TestValidateComposeReferences_GrantReferencesUnknownService(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "stacks/myapp.yml", validCompose)

	m := &Manifest{
		Stacks: []Stack{{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]Service{"api": {}}}},
		DatabaseClusters: []DatabaseCluster{
			{
				Name: "myapp-postgres",
				Databases: []Database{
					{
						Name: "myapp",
						Access: []AccessTier{
							{Tier: AccessTierOwner, Grants: []string{"myapp/nonexistent"}},
						},
					},
				},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want an unknown-service error")
	}
	if !contains(err.Error(), "unknown service") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the unknown service", err.Error())
	}
}

func TestValidateComposeReferences_ComposePathEscapesRepoRoot(t *testing.T) {
	repoRoot := t.TempDir()

	m := &Manifest{
		Stacks: []Stack{
			{
				Name:     "myapp",
				Compose:  "../../etc/passwd",
				Services: map[string]Service{"api": {}},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want an outside-repo error")
	}
	if !contains(err.Error(), "resolves outside the config repo") {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention resolving outside the config repo", err.Error())
	}
}

func TestValidateComposeReferences_MalformedGrant(t *testing.T) {
	repoRoot := t.TempDir()

	m := &Manifest{
		DatabaseClusters: []DatabaseCluster{
			{
				Name: "myapp-postgres",
				Databases: []Database{
					{
						Name: "myapp",
						Access: []AccessTier{
							{Tier: AccessTierOwner, Grants: []string{"not-a-valid-grant"}},
						},
					},
				},
			},
		},
	}

	err := ValidateComposeReferences(m, repoRoot)
	if err == nil {
		t.Fatal("ValidateComposeReferences() returned nil error, want a malformed-grant error")
	}
	if !contains(err.Error(), `not in "stack/service" form`) {
		t.Errorf("ValidateComposeReferences() error = %q, want it to mention the expected form", err.Error())
	}
}
