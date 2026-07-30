package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	agentconfig "github.com/outoforbitdev/homestead/internal/config"
	configprovider "github.com/outoforbitdev/homestead/internal/providers/config"
)

var _ configprovider.ConfigProvider = (*Provider)(nil)

func testSSHKey(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(path, []byte("fake key"), 0o600); err != nil {
		t.Fatalf("writing test ssh key: %v", err)
	}
	return path
}

func TestProvider_Fetch_FirstCallReturnsManifest(t *testing.T) {
	remoteDir, headSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})

	m, hash, err := p.Fetch(context.Background(), "")
	if err != nil {
		t.Fatalf("Fetch() returned unexpected error: %v", err)
	}
	if m == nil {
		t.Fatal("Fetch() returned nil manifest on first call, want the parsed manifest.yml")
	}
	if hash != headSHA {
		t.Errorf("Fetch() hash = %q, want %q", hash, headSHA)
	}
}

func TestProvider_Fetch_UnchangedReturnsNilManifest(t *testing.T) {
	remoteDir, headSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})
	ctx := context.Background()

	if _, _, err := p.Fetch(ctx, ""); err != nil {
		t.Fatalf("first Fetch() returned unexpected error: %v", err)
	}

	m, hash, err := p.Fetch(ctx, headSHA)
	if err != nil {
		t.Fatalf("second Fetch() returned unexpected error: %v", err)
	}
	if m != nil {
		t.Errorf("Fetch() with unchanged hash returned a non-nil manifest, want nil")
	}
	if hash != headSHA {
		t.Errorf("Fetch() hash = %q, want unchanged %q", hash, headSHA)
	}
}

func TestProvider_Fetch_DetectsNewCommit(t *testing.T) {
	remoteDir, firstSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})
	ctx := context.Background()

	if _, _, err := p.Fetch(ctx, ""); err != nil {
		t.Fatalf("first Fetch() returned unexpected error: %v", err)
	}

	secondSHA := pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "version: \"2\"\n"})

	m, hash, err := p.Fetch(ctx, firstSHA)
	if err != nil {
		t.Fatalf("second Fetch() returned unexpected error: %v", err)
	}
	if m == nil {
		t.Fatal("Fetch() with a changed remote returned a nil manifest, want the parsed manifest.yml")
	}
	if hash != secondSHA {
		t.Errorf("Fetch() hash = %q, want %q", hash, secondSHA)
	}
}

func TestProvider_Fetch_InvalidManifestDoesNotAdvanceHash(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "stacks: [this is not, valid: yaml"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})

	m, hash, err := p.Fetch(context.Background(), "")
	if err == nil {
		t.Fatal("Fetch() returned nil error for a malformed manifest, want a parse error")
	}
	if m != nil {
		t.Errorf("Fetch() returned a non-nil manifest alongside an error, want nil")
	}
	if hash != "" {
		t.Errorf(`Fetch() hash = %q on a failed fetch, want lastHash ("") unchanged`, hash)
	}
	var depErr *DependencyError
	if errors.As(err, &depErr) {
		t.Errorf("Fetch() returned a *DependencyError for a manifest parse failure, want a plain recoverable error")
	}
}

func TestProvider_Fetch_InvalidManifestRestoresWorkingTree(t *testing.T) {
	firstManifest := "version: \"1\"\n"
	remoteDir, firstSHA := newTestRemote(t, map[string]string{"manifest.yml": firstManifest})

	localPath := filepath.Join(t.TempDir(), "clone")
	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  localPath,
		SSHKeyPath: testSSHKey(t),
	})
	ctx := context.Background()

	if _, _, err := p.Fetch(ctx, ""); err != nil {
		t.Fatalf("first Fetch() returned unexpected error: %v", err)
	}

	pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "stacks: [this is not, valid: yaml"})

	m, hash, err := p.Fetch(ctx, firstSHA)
	if err == nil {
		t.Fatal("second Fetch() returned nil error for a malformed manifest, want a parse error")
	}
	if m != nil {
		t.Errorf("Fetch() returned a non-nil manifest alongside an error, want nil")
	}
	if hash != firstSHA {
		t.Errorf("Fetch() hash = %q, want lastHash %q unchanged", hash, firstSHA)
	}

	data, readErr := os.ReadFile(filepath.Join(localPath, "manifest.yml"))
	if readErr != nil {
		t.Fatalf("reading working tree manifest.yml: %v", readErr)
	}
	if string(data) != firstManifest {
		t.Errorf("working tree manifest.yml = %q after a failed Fetch, want it restored to the first commit's content %q", string(data), firstManifest)
	}
}

func TestProvider_Fetch_NonexistentBranchIsGitOperationError(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "does-not-exist-branch",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: testSSHKey(t),
	})

	_, _, err := p.Fetch(context.Background(), "")
	if err == nil {
		t.Fatal("Fetch() returned nil error for a nonexistent branch, want a git operation error")
	}
	var gitOpErr *GitOperationError
	if !errors.As(err, &gitOpErr) {
		t.Errorf("Fetch() error = %v (%T), want a *GitOperationError", err, err)
	}
	var depErr *DependencyError
	if errors.As(err, &depErr) {
		t.Errorf("Fetch() error = %v, want it not to be a *DependencyError", err)
	}
}

func TestProvider_Fetch_MissingSSHKeyIsDependencyError(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})

	p := NewProvider(agentconfig.GitConfig{
		RepoURL:    remoteDir,
		Branch:     "main",
		LocalPath:  filepath.Join(t.TempDir(), "clone"),
		SSHKeyPath: filepath.Join(t.TempDir(), "does-not-exist"),
	})

	_, _, err := p.Fetch(context.Background(), "")
	if err == nil {
		t.Fatal("Fetch() returned nil error for a missing SSH key, want a dependency error")
	}
	var depErr *DependencyError
	if !errors.As(err, &depErr) {
		t.Errorf("Fetch() error = %v (%T), want a *DependencyError", err, err)
	}
}
