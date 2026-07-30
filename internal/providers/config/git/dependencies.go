package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

// checkSSHKeyPermissions confirms the configured SSH private key file
// exists and is not readable by group or other (mode 0600 or stricter),
// per technical-design.md Section 6.2.
func checkSSHKeyPermissions(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("ssh key %s: %w", path, err)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("ssh key %s has overly permissive mode %04o, expected 0600 or stricter", path, info.Mode().Perm())
	}
	return nil
}

// checkLocalPathWritable confirms localPath exists (creating it if absent)
// and is writable by the current process, per technical-design.md Section
// 6.3's "local clone path writable" check.
func checkLocalPathWritable(localPath string) error {
	if err := os.MkdirAll(localPath, 0o755); err != nil {
		return fmt.Errorf("local clone path %s: %w", localPath, err)
	}
	probe := localPath + "/.homestead-write-check"
	f, err := os.Create(probe)
	if err != nil {
		return fmt.Errorf("local clone path %s is not writable: %w", localPath, err)
	}
	f.Close()
	os.Remove(probe)
	return nil
}

// checkRemoteReachable runs "git ls-remote" against repoURL using the
// configured SSH key, confirming the remote is reachable before any clone
// or fetch is attempted (technical-design.md Section 6.3).
func checkRemoteReachable(ctx context.Context, repoURL, sshKeyPath string) error {
	cmd := exec.CommandContext(ctx, "git", "ls-remote", repoURL)
	cmd.Env = sshEnv(sshKeyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("remote %s not reachable: %w: %s", repoURL, err, output)
	}
	return nil
}

// sshEnv builds a minimal subprocess environment for a git command,
// setting GIT_SSH_COMMAND to use the configured private key when
// sshKeyPath is non-empty. StrictHostKeyChecking is set to accept-new
// (trust-on-first-use) since the agent runs unattended and cannot answer
// an interactive host key prompt. GIT_TERMINAL_PROMPT=0 guarantees git
// never blocks waiting for interactive input. Only PATH and HOME are
// inherited from the agent's own environment; bootstrap credentials
// (INFISICAL_CLIENT_ID, INFISICAL_CLIENT_SECRET, POSTGRES_DSN) are
// deliberately not passed to git or any subprocess it spawns. sshKeyPath
// is assumed not to contain shell-special characters, consistent with the
// plain filesystem paths shown in technical-design.md Section 5.3's
// example configuration.
func sshEnv(sshKeyPath string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"GIT_TERMINAL_PROMPT=0",
	}
	if sshKeyPath != "" {
		env = append(env, "GIT_SSH_COMMAND=ssh -i "+sshKeyPath+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new")
	}
	return env
}
