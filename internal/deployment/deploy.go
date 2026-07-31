package deployment

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// StackDeploy runs "docker stack deploy" for stackName using the compose
// file at composePath (technical-design.md Section 10.2). env becomes the
// subprocess's entire environment, this is how secrets are injected
// (Compose interpolates ${VAR} references from the subprocess environment
// it inherits), never via shell interpolation, and never written to disk.
func StackDeploy(ctx context.Context, stackName, composePath string, env []string) error {
	cmd := exec.CommandContext(ctx, "docker", "stack", "deploy",
		"--compose-file", composePath,
		"--with-registry-auth",
		stackName,
	)
	cmd.Env = env

	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("docker stack deploy %s: %w: %s", stackName, err, exitErr.Stderr)
		}
		return fmt.Errorf("docker stack deploy %s: %w", stackName, err)
	}
	_ = output
	return nil
}
