// Package network manages the lifecycle of the Docker networks the agent
// depends on directly (currently just homestead_backup; per-cluster
// networks are added in Milestone 8). Like internal/docker, this shells
// out to the real docker CLI rather than the Docker Engine SDK.
package network

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// EnsureNetwork confirms a Docker network named name exists as an
// attachable overlay network, creating it if absent. If a network with
// this name already exists but is not an attachable overlay network (a
// different driver, or overlay without --attachable), it returns a
// descriptive error rather than silently proceeding, since diagnosing that
// mismatch later (when something tries to join the network) would be far
// less legible than catching it here at startup.
func EnsureNetwork(ctx context.Context, name string) error {
	inspectCmd := exec.CommandContext(ctx, "docker", "network", "inspect", "--format", "{{.Driver}} {{.Attachable}}", "--", name)
	output, err := inspectCmd.Output()
	if err == nil {
		fields := strings.Fields(strings.TrimSpace(string(output)))
		var driver, attachable string
		if len(fields) > 0 {
			driver = fields[0]
		}
		if len(fields) > 1 {
			attachable = fields[1]
		}
		if driver == "overlay" && attachable == "true" {
			return nil
		}
		return fmt.Errorf("docker network %s already exists but is not an attachable overlay network (driver=%q attachable=%q); remove it manually or rename it before starting the agent", name, driver, attachable)
	}

	createCmd := exec.CommandContext(ctx, "docker", "network", "create", "--driver", "overlay", "--attachable", "--", name)
	if createOutput, createErr := createCmd.CombinedOutput(); createErr != nil {
		return fmt.Errorf("creating docker network %s: %w: %s", name, createErr, createOutput)
	}
	return nil
}
