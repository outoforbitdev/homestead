package database

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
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
// "docker exec -i -e PGPASSWORD <containerID> psql -h <containerIP> -U
// postgres -d <database> -v ON_ERROR_STOP=1", with adminPassword set as
// PGPASSWORD on the docker CLI subprocess's own environment (forwarded
// into the container via docker exec's bare "-e PGPASSWORD" form, which
// reads the named variable from the invoking process's environment
// rather than requiring its value on the command line). Passing sql over
// stdin rather than as a CLI argument means a generated password
// embedded in sql never appears in a host process listing. Uses "-tA"
// (tuples only, unaligned) so a single-value query's output (used by the
// orchestrator's existence checks) is trivial to parse.
//
// -h <containerIP> is required, not optional: the official postgres
// image's generated pg_hba.conf sets "local all all trust" AND "host all
// all 127.0.0.1/32 trust" (loopback is trusted too), so connecting with
// no -h (Unix socket) or "-h 127.0.0.1"/"-h localhost" would let
// PGPASSWORD be silently ignored — any password, including a wrong one,
// authenticates successfully. Only the image's broader "host all all all
// scram-sha-256" rule actually checks a password, and that rule only
// matches addresses other than 127.0.0.1/::1, so this connects to the
// container's own non-loopback network address (looked up via "docker
// inspect") specifically to land on that rule. Confirmed empirically in
// this environment: with -h 127.0.0.1, a deliberately wrong PGPASSWORD
// still authenticated; with -h <container's real IP>, it correctly
// failed.
//
// database selects which database psql connects to: existence checks and
// role/database creation use the "postgres" maintenance database
// (pg_roles/pg_database are shared catalogs visible from any connection,
// and CREATE DATABASE cannot run while connected to the database being
// created), but every schema-scoped grant statement (GRANT USAGE ON
// SCHEMA public, GRANT ... ON ALL TABLES IN SCHEMA public, ALTER DEFAULT
// PRIVILEGES ... IN SCHEMA public) only takes effect in whichever
// database the connection is actually attached to, so those MUST run
// with database set to the target logical database, not "postgres".
func RunAdminSQL(ctx context.Context, containerID, adminPassword, database, sql string) (string, error) {
	ip, err := containerIP(ctx, containerID)
	if err != nil {
		return "", err
	}

	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", "-e", "PGPASSWORD", containerID, "psql", "-h", ip, "-U", "postgres", "-d", database, "-v", "ON_ERROR_STOP=1", "-tA")
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"PGPASSWORD=" + adminPassword,
	}
	cmd.Stdin = strings.NewReader(sql)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("running admin SQL in container %s: %w: %s", containerID, err, stderr.String())
	}
	return stdout.String(), nil
}

// containerIP returns containerID's IP address on whichever Docker
// network it is attached to, via "docker inspect". Every cluster
// container this package deploys is attached to exactly one network
// (ComposeYAML's single external cluster network), so the first (and
// only) network's address is always the right one to use.
func containerIP(ctx context.Context, containerID string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", containerID)
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("inspecting network address of container %s: %w: %s", containerID, err, exitErr.Stderr)
		}
		return "", fmt.Errorf("inspecting network address of container %s: %w", containerID, err)
	}
	ip := strings.TrimSpace(string(output))
	if ip == "" {
		return "", fmt.Errorf("container %s has no network IP address", containerID)
	}
	return ip, nil
}
