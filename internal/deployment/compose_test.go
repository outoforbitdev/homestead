package deployment

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServiceImage_ReturnsImageForNamedService(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.25\n  worker:\n    image: myrepo/worker:2.0\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	got, err := serviceImage(path, "worker")
	if err != nil {
		t.Fatalf("serviceImage() returned unexpected error: %v", err)
	}
	if got != "myrepo/worker:2.0" {
		t.Errorf("serviceImage() = %q, want %q", got, "myrepo/worker:2.0")
	}
}

func TestServiceImage_MissingServiceReturnsError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	_, err := serviceImage(path, "does-not-exist")
	if err == nil {
		t.Fatal("serviceImage() returned nil error for a service not in the compose file, want an error")
	}
}

func TestComposeFileHash_SameContentSameHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	content := "services:\n  api:\n    image: nginx:1.25\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}

	h1, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() returned unexpected error: %v", err)
	}
	h2, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() (second call) returned unexpected error: %v", err)
	}
	if h1 != h2 {
		t.Errorf("composeFileHash() returned different hashes for unchanged content: %q vs %q", h1, h2)
	}
}

func TestComposeFileHash_DifferentContentDifferentHash(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")

	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatalf("writing compose file: %v", err)
	}
	h1, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() returned unexpected error: %v", err)
	}

	if err := os.WriteFile(path, []byte("services:\n  api:\n    image: nginx:1.27\n"), 0o644); err != nil {
		t.Fatalf("rewriting compose file: %v", err)
	}
	h2, err := composeFileHash(path)
	if err != nil {
		t.Fatalf("composeFileHash() (second call) returned unexpected error: %v", err)
	}
	if h1 == h2 {
		t.Error("composeFileHash() returned the same hash for different content")
	}
}
