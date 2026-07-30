package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ensureCloned clones repoURL into localPath if it isn't already a git
// clone (technical-design.md Section 6.3's "if the local clone does not
// exist, performs an initial git clone"). It is a no-op if localPath
// already contains a .git directory.
func ensureCloned(ctx context.Context, repoURL, localPath, sshKeyPath string) error {
	if _, err := os.Stat(filepath.Join(localPath, ".git")); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking local clone path %s: %w", localPath, err)
	}

	cmd := exec.CommandContext(ctx, "git", "clone", repoURL, localPath)
	cmd.Env = sshEnv(sshKeyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cloning %s: %w: %s", repoURL, err, output)
	}
	return nil
}

// fetchOrigin runs "git fetch origin" in localPath (technical-design.md
// Section 6.1 step 1).
func fetchOrigin(ctx context.Context, localPath, sshKeyPath string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", localPath, "fetch", "origin")
	cmd.Env = sshEnv(sshKeyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("fetching origin: %w: %s", err, output)
	}
	return nil
}

// remoteBranchSHA returns the commit SHA that origin/branch currently
// points to in the local clone at localPath. Call after fetchOrigin so the
// remote-tracking ref is up to date.
func remoteBranchSHA(ctx context.Context, localPath, branch string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", localPath, "rev-parse", "origin/"+branch)
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolving origin/%s: %w", branch, err)
	}
	return strings.TrimSpace(string(output)), nil
}

// checkoutBranch updates the working tree at localPath to match
// origin/branch (technical-design.md Section 6.1 step 4).
func checkoutBranch(ctx context.Context, localPath, branch string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", localPath, "checkout", "origin/"+branch)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("checking out origin/%s: %w: %s", branch, err, output)
	}
	return nil
}
