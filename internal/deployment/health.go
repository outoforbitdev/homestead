package deployment

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// WaitForHealthy polls "docker stack services" until every service named
// in serviceNames (bare names, not Swarm's "<stack>_<service>" qualified
// form) has reached its desired replica count, or returns a timeout error.
// Reaching desired replica count is the correct signal to poll for rather
// than implementing an independent health check layer: Swarm's own
// rolling-update gate (deploy.update_config.order: start-first) already
// keeps the old task running until the new one's Docker healthcheck
// passes, so a stable replica count implies the healthcheck gate was
// satisfied (technical-design.md Section 10.4).
func WaitForHealthy(ctx context.Context, stackName string, serviceNames []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		healthy, err := allServicesHealthy(ctx, stackName, serviceNames)
		if err != nil {
			return err
		}
		if healthy {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("stack %s: service(s) %v did not reach desired replica count within %s", stackName, serviceNames, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func allServicesHealthy(ctx context.Context, stackName string, serviceNames []string) (bool, error) {
	cmd := exec.CommandContext(ctx, "docker", "stack", "services", stackName, "--format", "{{.Name}}\t{{.Replicas}}")
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return false, fmt.Errorf("docker stack services %s: %w: %s", stackName, err, exitErr.Stderr)
		}
		return false, fmt.Errorf("docker stack services %s: %w", stackName, err)
	}

	replicas := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.SplitN(line, "\t", 2)
		if len(fields) != 2 {
			continue
		}
		replicas[fields[0]] = fields[1]
	}

	for _, service := range serviceNames {
		qualified := stackName + "_" + service
		ratio, ok := replicas[qualified]
		if !ok {
			return false, nil
		}
		parts := strings.SplitN(ratio, "/", 2)
		if len(parts) != 2 || parts[0] != parts[1] || parts[0] == "0" {
			return false, nil
		}

		updating, err := serviceUpdateInProgress(ctx, qualified)
		if err != nil {
			return false, err
		}
		if updating {
			return false, nil
		}
	}
	return true, nil
}

// serviceUpdateInProgress reports whether qualified (a Swarm-qualified
// "<stack>_<service>" name) is still mid rolling-update or has just
// rolled back, so a stable replica count observed at the very start of an
// update (before Swarm has begun replacing the old task) isn't mistaken
// for success. Docker reports UpdateStatus.State as empty when no update
// has ever run and "completed" once one finishes successfully;
// "updating", "paused", "rollback_started", and "rollback_paused" are all
// still in flight, and "rollback_completed" means the new image never
// actually became the running one.
func serviceUpdateInProgress(ctx context.Context, qualified string) (bool, error) {
	// A service that has never been updated has a nil UpdateStatus (not
	// an empty struct), so ".UpdateStatus.State" alone would error out
	// with "map has no entry for key UpdateStatus" on a brand-new
	// service's first-ever deploy; "with" guards against that by only
	// evaluating .State when .UpdateStatus is non-nil.
	cmd := exec.CommandContext(ctx, "docker", "service", "inspect", qualified, "--format", "{{with .UpdateStatus}}{{.State}}{{end}}")
	output, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return false, fmt.Errorf("docker service inspect %s: %w: %s", qualified, err, exitErr.Stderr)
		}
		return false, fmt.Errorf("docker service inspect %s: %w", qualified, err)
	}
	switch strings.TrimSpace(string(output)) {
	case "", "completed":
		return false, nil
	default:
		return true, nil
	}
}
