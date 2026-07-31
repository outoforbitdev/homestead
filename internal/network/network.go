// Package network manages the lifecycle of the Docker networks the agent
// depends on directly (currently just homestead_backup; per-cluster
// networks are added in Milestone 8). Like internal/docker, this shells
// out to the real docker CLI rather than the Docker Engine SDK.
package network

import (
	"context"
	"fmt"
	"os/exec"
)

// EnsureNetwork confirms a Docker network named name exists, creating it
// as an attachable overlay network if absent (technical-design.md Section
// 13.3/13.4). Overlay is required for Docker Swarm stack services to
// attach to it; attachable additionally allows a plain, non-service
// container (such as the dedicated backup container, Section 12.7, not
// yet implemented) to join it directly via "docker network connect" or
// "docker run --network". Creating this network requires the local Docker
// daemon to already be an active Swarm manager; callers are expected to
// have already confirmed that (see docker.VerifySwarmActive), so this
// function does not check it itself.
func EnsureNetwork(ctx context.Context, name string) error {
	inspectCmd := exec.CommandContext(ctx, "docker", "network", "inspect", name)
	if err := inspectCmd.Run(); err == nil {
		return nil
	}

	createCmd := exec.CommandContext(ctx, "docker", "network", "create", "--driver", "overlay", "--attachable", name)
	if output, err := createCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("creating docker network %s: %w: %s", name, err, output)
	}
	return nil
}
