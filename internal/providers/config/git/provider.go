package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/outoforbitdev/homestead/internal/config"
	"github.com/outoforbitdev/homestead/internal/manifest"
)

// DependencyError indicates that a Provider's one-time startup dependency
// check failed (SSH key permissions, local clone path writability, or
// remote reachability, technical-design.md Section 6.3). The caller should
// treat this as fatal and stop the agent, unlike a manifest parse or
// validation error returned from a later Fetch call, which is recoverable.
type DependencyError struct {
	Err error
}

// Error returns the wrapped error's message.
func (e *DependencyError) Error() string { return e.Err.Error() }

// Unwrap returns the wrapped error, so errors.As/errors.Is see through it.
func (e *DependencyError) Unwrap() error { return e.Err }

// GitOperationError indicates a git subprocess operation (fetch, resolving
// the remote branch, or checkout) failed after the provider's one-time
// dependency validation already succeeded. It is recoverable: the caller
// should log it and retry on the next poll, distinct from a manifest
// parse or validation failure, which is a content problem rather than a
// connectivity or repository-state problem.
type GitOperationError struct {
	Err error
}

// Error returns the wrapped error's message.
func (e *GitOperationError) Error() string { return e.Err.Error() }

// Unwrap returns the wrapped error, so errors.As/errors.Is see through it.
func (e *GitOperationError) Unwrap() error { return e.Err }

// Provider implements configprovider.ConfigProvider (internal/providers/config)
// against a Git repository, per technical-design.md Section 6.
type Provider struct {
	repoURL    string
	branch     string
	localPath  string
	sshKeyPath string

	mu        sync.Mutex
	validated bool
}

// NewProvider constructs a Provider from the git section of agent.yml.
func NewProvider(cfg config.GitConfig) *Provider {
	return &Provider{
		repoURL:    cfg.RepoURL,
		branch:     cfg.Branch,
		localPath:  cfg.LocalPath,
		sshKeyPath: cfg.SSHKeyPath,
	}
}

// Fetch implements configprovider.ConfigProvider.Fetch (technical-design.md
// Section 6.1). On the first call it validates dependencies and clones the
// repository if absent (Section 6.3), returning a *DependencyError on
// failure. On every call it fetches origin and compares the current
// origin/branch SHA to lastHash: if unchanged, it returns (nil, lastHash,
// nil); if changed, it checks out the new commit, parses manifest.yml, and
// validates it. A git operation failure (fetch, resolving the remote
// branch, or checkout) after the dependency check is returned as a
// *GitOperationError; a manifest parse or validation failure is returned
// as a plain error. Either way lastHash is left unchanged, so the caller
// keeps operating on the last valid manifest and retries on the next
// poll.
func (p *Provider) Fetch(ctx context.Context, lastHash string) (*manifest.Manifest, string, error) {
	if err := p.ensureValidated(ctx); err != nil {
		return nil, lastHash, &DependencyError{Err: err}
	}

	if err := fetchOrigin(ctx, p.localPath, p.sshKeyPath); err != nil {
		return nil, lastHash, &GitOperationError{Err: err}
	}

	sha, err := remoteBranchSHA(ctx, p.localPath, p.branch)
	if err != nil {
		return nil, lastHash, &GitOperationError{Err: err}
	}

	if sha == lastHash {
		return nil, lastHash, nil
	}

	if err := checkoutBranch(ctx, p.localPath, p.branch); err != nil {
		return nil, lastHash, &GitOperationError{Err: err}
	}

	data, err := os.ReadFile(filepath.Join(p.localPath, "manifest.yml"))
	if err != nil {
		p.restoreWorkingTree(ctx, lastHash)
		return nil, lastHash, fmt.Errorf("reading manifest.yml: %w", err)
	}

	m, err := manifest.Parse(data)
	if err != nil {
		p.restoreWorkingTree(ctx, lastHash)
		return nil, lastHash, err
	}

	if err := manifest.Validate(m); err != nil {
		p.restoreWorkingTree(ctx, lastHash)
		return nil, lastHash, err
	}

	if err := manifest.ValidateComposeReferences(m, p.localPath); err != nil {
		p.restoreWorkingTree(ctx, lastHash)
		return nil, lastHash, err
	}

	return m, sha, nil
}

// restoreWorkingTree checks out hash in the working tree at p.localPath,
// used to undo a checkout of a commit that failed manifest validation so
// the working tree stays in sync with lastHash (the caller's notion of the
// current manifest). It is a best-effort operation: if hash is empty (no
// prior valid commit exists yet) or the checkout itself fails, it silently
// does nothing, since there is no better fallback state available.
func (p *Provider) restoreWorkingTree(ctx context.Context, hash string) {
	if hash == "" {
		return
	}
	cmd := exec.CommandContext(ctx, "git", "-C", p.localPath, "checkout", hash)
	_ = cmd.Run()
}

// ensureValidated runs the Section 6.3 startup dependency checks and the
// initial clone exactly once, regardless of how many times Fetch is called.
func (p *Provider) ensureValidated(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.validated {
		return nil
	}
	if err := checkSSHKeyPermissions(p.sshKeyPath); err != nil {
		return err
	}
	if err := checkLocalPathWritable(p.localPath); err != nil {
		return err
	}
	if err := checkRemoteReachable(ctx, p.repoURL, p.sshKeyPath); err != nil {
		return err
	}
	if err := ensureCloned(ctx, p.repoURL, p.localPath, p.sshKeyPath); err != nil {
		return err
	}
	p.validated = true
	return nil
}
