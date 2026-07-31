package docker

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestSwarmStateReport_Active(t *testing.T) {
	if err := swarmStateReport("active"); err != nil {
		t.Errorf("swarmStateReport(\"active\") returned unexpected error: %v", err)
	}
}

func TestSwarmStateReport_Inactive(t *testing.T) {
	err := swarmStateReport("inactive")
	if err == nil {
		t.Fatal("swarmStateReport(\"inactive\") returned nil error, want an error naming the remediation")
	}
	if !strings.Contains(err.Error(), "docker swarm init") {
		t.Errorf("swarmStateReport(\"inactive\") error = %q, want it to mention %q", err.Error(), "docker swarm init")
	}
}

func TestSwarmStateReport_Pending(t *testing.T) {
	// "pending" is a real Docker-reported transitional state (e.g. mid-join
	// on a multi-node cluster); it is not "active" and must still be
	// treated as not-ready.
	if err := swarmStateReport("pending"); err == nil {
		t.Fatal("swarmStateReport(\"pending\") returned nil error, want an error")
	}
}

func TestSwarmStateReport_Locked(t *testing.T) {
	// "locked" is a real Docker-reported state for an autolock-enabled
	// manager that hasn't been unlocked yet after a restart.
	if err := swarmStateReport("locked"); err == nil {
		t.Fatal("swarmStateReport(\"locked\") returned nil error, want an error")
	}
}

// TestVerifySwarmActive_RealDockerDaemon exercises VerifySwarmActive
// against whatever real Docker daemon is available in this environment,
// without asserting a specific outcome: the host's actual Swarm state is
// unknown and must not be mutated by any automated test (see this
// project's Milestone 6 plan's Global Constraints). This is a smoke test
// confirming the command actually runs and its output parses without a
// Go-level error, not an assertion that Swarm is (or isn't) active.
func TestVerifySwarmActive_RealDockerDaemon(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not installed on PATH, skipping real-daemon smoke test")
	}
	err := VerifySwarmActive(context.Background())
	t.Logf("VerifySwarmActive() against the real host daemon returned: %v", err)
}
