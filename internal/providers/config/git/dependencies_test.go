package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSSHKeyPermissions_CorrectMode(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("fake key"), 0o600); err != nil {
		t.Fatalf("writing test key: %v", err)
	}

	if err := checkSSHKeyPermissions(keyPath); err != nil {
		t.Fatalf("checkSSHKeyPermissions() returned unexpected error: %v", err)
	}
}

func TestCheckSSHKeyPermissions_TooPermissive(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "id_ed25519")
	if err := os.WriteFile(keyPath, []byte("fake key"), 0o644); err != nil {
		t.Fatalf("writing test key: %v", err)
	}

	if err := checkSSHKeyPermissions(keyPath); err == nil {
		t.Fatal("checkSSHKeyPermissions() returned nil error, want a too-permissive-mode error")
	}
}

func TestCheckSSHKeyPermissions_Missing(t *testing.T) {
	dir := t.TempDir()
	if err := checkSSHKeyPermissions(filepath.Join(dir, "does-not-exist")); err == nil {
		t.Fatal("checkSSHKeyPermissions() returned nil error, want a file-not-found error")
	}
}

func TestCheckLocalPathWritable_CreatesAndWrites(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "clone")

	if err := checkLocalPathWritable(target); err != nil {
		t.Fatalf("checkLocalPathWritable() returned unexpected error: %v", err)
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		t.Fatalf("checkLocalPathWritable() did not create directory %s", target)
	}
}

func TestCheckRemoteReachable_LocalRepo(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"README.md": "test"})

	if err := checkRemoteReachable(context.Background(), remoteDir, ""); err != nil {
		t.Fatalf("checkRemoteReachable() returned unexpected error: %v", err)
	}
}

func TestCheckRemoteReachable_Unreachable(t *testing.T) {
	dir := t.TempDir()
	if err := checkRemoteReachable(context.Background(), filepath.Join(dir, "does-not-exist"), ""); err == nil {
		t.Fatal("checkRemoteReachable() returned nil error, want an unreachable-remote error")
	}
}

// newTestRemote creates a local bare git repository seeded with the given
// files in one commit on the "main" branch, returning the repository's path
// and the commit SHA. Using a local path (rather than a real SSH remote)
// lets git operations be tested without any real network or SSH key, since
// git clone/fetch/ls-remote all work identically against a local path.
func newTestRemote(t *testing.T, files map[string]string) (remoteDir, headSHA string) {
	t.Helper()

	remoteDir = t.TempDir()
	runGit(t, "", "init", "--bare", "-b", "main", remoteDir)

	scratchDir := t.TempDir()
	runGit(t, "", "clone", remoteDir, scratchDir)
	runGit(t, scratchDir, "checkout", "-b", "main")
	runGit(t, scratchDir, "config", "user.email", "test@example.com")
	runGit(t, scratchDir, "config", "user.name", "Test")

	for relPath, content := range files {
		fullPath := filepath.Join(scratchDir, relPath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("creating directory for %s: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", relPath, err)
		}
	}

	runGit(t, scratchDir, "add", "-A")
	runGit(t, scratchDir, "commit", "-m", "test commit")
	runGit(t, scratchDir, "push", "origin", "main")

	headSHA = strings.TrimSpace(runGitOutput(t, scratchDir, "rev-parse", "HEAD"))
	return remoteDir, headSHA
}

// runGit runs a git command in dir (or the current directory if dir is
// ""), failing the test immediately if it errors.
func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	runGitOutput(t, dir, args...)
}

// runGitOutput is runGit but returns the command's combined output.
func runGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmdArgs := args
	if dir != "" {
		cmdArgs = append([]string{"-C", dir}, args...)
	}
	cmd := exec.Command("git", cmdArgs...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return string(output)
}
