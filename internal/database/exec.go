package database

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// FindClusterContainerID returns the container ID of clusterName's
// running cluster container. Cluster stacks are single-service, with the
// service name equal to the stack name (this package's convention,
// matching ComposeYAML), so the Swarm-qualified service name is
// "<clusterName>_<clusterName>".
func FindClusterContainerID(ctx context.Context, clusterName string) (string, error) {
	qualified := clusterName + "_" + clusterName
	cmd := exec.CommandContext(ctx, "docker", "ps", "-q", "--filter", "name="+qualified)
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("finding container for cluster %s: %w: %s", clusterName, err, exitErr.Stderr)
		}
		return "", fmt.Errorf("finding container for cluster %s: %w", clusterName, err)
	}
	ids := strings.Fields(strings.TrimSpace(string(output)))
	if len(ids) == 0 {
		return "", fmt.Errorf("no running container found for cluster %s (service %s)", clusterName, qualified)
	}
	return ids[0], nil
}

// RunAdminSQL runs sql against containerID by piping it over stdin to
// "docker exec -i <containerID> psql -U postgres -v ON_ERROR_STOP=1",
// with adminPassword set as PGPASSWORD on the subprocess's environment
// only. Passing sql over stdin rather than as a CLI argument means a
// generated password embedded in sql never appears in a host process
// listing (technical-design.md Section 15.4's "subprocess environment
// only, never logged" pattern, extended here to "never in argv" too).
// Uses "-tA" (tuples only, unaligned) so a single-value query's output
// (used by the orchestrator's existence checks) is trivial to parse.
func RunAdminSQL(ctx context.Context, containerID, adminPassword, sql string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", containerID, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-tA")
	cmd.Env = []string{"PGPASSWORD=" + adminPassword}
	cmd.Stdin = strings.NewReader(sql)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("running admin SQL in container %s: %w: %s", containerID, err, stderr.String())
	}
	return stdout.String(), nil
}
