package deployment

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

func writeTestCompose(t *testing.T, repoRoot, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(repoRoot, relPath)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("creating compose dir: %v", err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
}

func TestDetectChanges_NewStackIsFullyChanged(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{
				Name:    "myapp",
				Compose: "stacks/myapp.yml",
				Services: map[string]manifest.Service{
					"api": {Secrets: []string{"API_KEY"}},
				},
			},
		},
	}

	changed, newSnapshots, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"]", changed["myapp"])
	}
	snap, ok := newSnapshots["myapp"]
	if !ok {
		t.Fatal("newSnapshots has no entry for \"myapp\"")
	}
	if snap.Services["api"].Image != "nginx:1.25" {
		t.Errorf("newSnapshots[\"myapp\"].Services[\"api\"].Image = %q, want %q", snap.Services["api"].Image, "nginx:1.25")
	}
}

func TestDetectChanges_UnchangedStackReportsNoChanges(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{
				Name:    "myapp",
				Compose: "stacks/myapp.yml",
				Services: map[string]manifest.Service{
					"api": {Secrets: []string{"API_KEY"}},
				},
			},
		},
	}

	_, firstSnapshots, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("first DetectChanges() returned unexpected error: %v", err)
	}

	changed, _, err := DetectChanges(m, firstSnapshots, repoRoot)
	if err != nil {
		t.Fatalf("second DetectChanges() returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 0 {
		t.Errorf("changed[\"myapp\"] = %v, want empty (nothing changed since the snapshot was taken)", changed["myapp"])
	}
}

func TestDetectChanges_ImageTagChangeIsDetected(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"api": {}}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.27\n")
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() after image change returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"] after an image tag change", changed["myapp"])
	}
}

func TestDetectChanges_SecretListChangeIsDetected(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{
				"api": {Secrets: []string{"API_KEY"}},
			}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	m.Stacks[0].Services["api"] = manifest.Service{Secrets: []string{"API_KEY", "DB_PASSWORD"}}
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() after secret list change returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"] after a secret list change", changed["myapp"])
	}
}

func TestDetectChanges_ComposeFileContentChangeIsDetected(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n    ports:\n      - \"8080:8080\"\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{"api": {}}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	// Same image, same secrets, but the compose file's own content changed
	// (a new port mapping), this must still count as a change (Section
	// 11.2's compose file content hash), even though neither Image nor
	// Secrets differ.
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n    ports:\n      - \"9090:8080\"\n")
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() after compose content change returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want [\"api\"] after a compose-file-only content change", changed["myapp"])
	}
}

func TestDetectChanges_OnlyChangedServiceIsReportedInMultiServiceStack(t *testing.T) {
	repoRoot := t.TempDir()
	writeTestCompose(t, repoRoot, "stacks/myapp.yml", "services:\n  api:\n    image: nginx:1.25\n  worker:\n    image: nginx:1.25\n")

	m := &manifest.Manifest{
		Stacks: []manifest.Stack{
			{Name: "myapp", Compose: "stacks/myapp.yml", Services: map[string]manifest.Service{
				"api":    {},
				"worker": {},
			}},
		},
	}
	_, prev, err := DetectChanges(m, map[string]StackSnapshot{}, repoRoot)
	if err != nil {
		t.Fatalf("baseline DetectChanges() returned unexpected error: %v", err)
	}

	m.Stacks[0].Services["api"] = manifest.Service{Secrets: []string{"NEW_SECRET"}}
	changed, _, err := DetectChanges(m, prev, repoRoot)
	if err != nil {
		t.Fatalf("DetectChanges() returned unexpected error: %v", err)
	}
	if len(changed["myapp"]) != 1 || changed["myapp"][0] != "api" {
		t.Errorf("changed[\"myapp\"] = %v, want exactly [\"api\"] (worker's manifest entry and compose content are both unchanged, even though the compose file's overall content hash changed due to api's own definition, worker's own image/secrets snapshot did not change)", changed["myapp"])
	}
}
