// Package docker wraps the subset of the "docker" CLI the agent needs at
// startup: confirming Swarm mode is active. This shells out to the real
// docker binary via os/exec rather than the Docker Engine SDK, matching
// this project's established pattern (the git config provider, and the
// design's "docker stack deploy" approach in technical-design.md Section
// 10.2) of avoiding heavyweight client libraries in favor of the same CLI
// an operator would use by hand.
package docker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// VerifySwarmActive confirms the local Docker daemon is the active
// participant of an initialized Swarm (technical-design.md Section 10.1).
// A single-node Swarm manager is a manual operator prerequisite; the agent
// verifies this but never runs "docker swarm init" itself.
func VerifySwarmActive(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "docker", "info", "--format", "{{.Swarm.LocalNodeState}}")
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("checking docker swarm state: %w: %s", err, exitErr.Stderr)
		}
		return fmt.Errorf("checking docker swarm state: %w", err)
	}
	return swarmStateReport(strings.TrimSpace(string(output)))
}

// swarmStateReport interprets a docker daemon's reported
// Swarm.LocalNodeState value (one of "inactive", "pending", "active",
// "locked", "error" per Docker's own documented states) and returns a
// descriptive error naming the required remediation if the daemon is not
// the active participant of an initialized Swarm.
func swarmStateReport(state string) error {
	if state != "active" {
		return fmt.Errorf("docker swarm is not initialized on this host (state: %q); run 'docker swarm init' before starting the agent", state)
	}
	return nil
}
