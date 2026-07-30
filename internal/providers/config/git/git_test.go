package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureCloned_ClonesWhenAbsent(t *testing.T) {
	remoteDir, headSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")

	if err := ensureCloned(context.Background(), remoteDir, localPath, ""); err != nil {
		t.Fatalf("ensureCloned() returned unexpected error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localPath, ".git")); err != nil {
		t.Fatalf("ensureCloned() did not create a .git directory: %v", err)
	}

	sha, err := remoteBranchSHA(context.Background(), localPath, "main")
	if err != nil {
		t.Fatalf("remoteBranchSHA() returned unexpected error: %v", err)
	}
	if sha != headSHA {
		t.Errorf("remoteBranchSHA() = %q, want %q", sha, headSHA)
	}
}

func TestEnsureCloned_NoOpWhenAlreadyCloned(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")

	if err := ensureCloned(context.Background(), remoteDir, localPath, ""); err != nil {
		t.Fatalf("first ensureCloned() returned unexpected error: %v", err)
	}
	if err := ensureCloned(context.Background(), remoteDir, localPath, ""); err != nil {
		t.Fatalf("second ensureCloned() returned unexpected error: %v", err)
	}
}

func TestFetchOrigin_PicksUpNewCommit(t *testing.T) {
	remoteDir, firstSHA := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")
	ctx := context.Background()

	if err := ensureCloned(ctx, remoteDir, localPath, ""); err != nil {
		t.Fatalf("ensureCloned() returned unexpected error: %v", err)
	}

	secondSHA := pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "version: \"2\"\n"})
	if secondSHA == firstSHA {
		t.Fatal("test setup error: second commit has the same SHA as the first")
	}

	if err := fetchOrigin(ctx, localPath, ""); err != nil {
		t.Fatalf("fetchOrigin() returned unexpected error: %v", err)
	}

	sha, err := remoteBranchSHA(ctx, localPath, "main")
	if err != nil {
		t.Fatalf("remoteBranchSHA() returned unexpected error: %v", err)
	}
	if sha != secondSHA {
		t.Errorf("remoteBranchSHA() after fetch = %q, want %q", sha, secondSHA)
	}
}

func TestCheckoutBranch_UpdatesWorkingTree(t *testing.T) {
	remoteDir, _ := newTestRemote(t, map[string]string{"manifest.yml": "version: \"1\"\n"})
	localPath := filepath.Join(t.TempDir(), "clone")
	ctx := context.Background()

	if err := ensureCloned(ctx, remoteDir, localPath, ""); err != nil {
		t.Fatalf("ensureCloned() returned unexpected error: %v", err)
	}

	pushAdditionalCommit(t, remoteDir, map[string]string{"manifest.yml": "version: \"2\"\n"})
	if err := fetchOrigin(ctx, localPath, ""); err != nil {
		t.Fatalf("fetchOrigin() returned unexpected error: %v", err)
	}
	if err := checkoutBranch(ctx, localPath, "main"); err != nil {
		t.Fatalf("checkoutBranch() returned unexpected error: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(localPath, "manifest.yml"))
	if err != nil {
		t.Fatalf("reading checked-out manifest.yml: %v", err)
	}
	if string(data) != "version: \"2\"\n" {
		t.Errorf("manifest.yml content = %q, want %q", string(data), "version: \"2\"\n")
	}
}

// pushAdditionalCommit clones remoteDir into a fresh scratch directory,
// writes the given files, commits, and pushes, simulating a second push to
// the same remote after the agent's own clone already exists. It returns
// the new commit's SHA.
func pushAdditionalCommit(t *testing.T, remoteDir string, files map[string]string) string {
	t.Helper()
	scratchDir := t.TempDir()
	runGit(t, "", "clone", remoteDir, scratchDir)
	runGit(t, scratchDir, "config", "user.email", "test@example.com")
	runGit(t, scratchDir, "config", "user.name", "Test")

	for relPath, content := range files {
		fullPath := filepath.Join(scratchDir, relPath)
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %s: %v", relPath, err)
		}
	}

	runGit(t, scratchDir, "add", "-A")
	runGit(t, scratchDir, "commit", "-m", "second commit")
	runGit(t, scratchDir, "push", "origin", "main")

	return strings.TrimSpace(runGitOutput(t, scratchDir, "rev-parse", "HEAD"))
}
