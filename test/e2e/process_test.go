//go:build e2e

package e2e

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// agentProcess wraps a running homestead-agent subprocess, capturing its
// log output (written to stderr via the standard log package) line by
// line so tests can assert on specific messages appearing without racing
// the process's own output.
type agentProcess struct {
	cmd         *exec.Cmd
	mu          sync.Mutex
	lines       []string
	consumeDone chan struct{}
}

// startAgent starts the real agent binary with the given config path and
// environment, capturing its stderr output. The process is killed
// automatically at test cleanup if still running.
func startAgent(t *testing.T, configPath string, env []string) *agentProcess {
	t.Helper()

	cmd := exec.Command(agentBinary, "-config", configPath)
	cmd.Env = env

	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatalf("creating stderr pipe: %v", err)
	}

	ap := &agentProcess{cmd: cmd, consumeDone: make(chan struct{})}

	if err := cmd.Start(); err != nil {
		t.Fatalf("starting agent: %v", err)
	}

	go func() {
		defer close(ap.consumeDone)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			ap.mu.Lock()
			ap.lines = append(ap.lines, scanner.Text())
			ap.mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		if ap.isAlive(t) {
			ap.cmd.Process.Kill()
			ap.cmd.Wait()
		}
	})

	return ap
}

// waitForLine polls the process's captured log output until a line
// containing substr appears anywhere in its history (including lines
// already captured before this call), or fails the test after timeout,
// printing everything captured so far to aid debugging. Use this for a
// message that is only ever expected to appear once. If substr may have
// already appeared earlier in the same test (for example, the same
// message recurring after being resolved), use waitForNewLine instead, or
// this call will return immediately on the stale match without waiting
// for the new occurrence.
func (a *agentProcess) waitForLine(t *testing.T, substr string, timeout time.Duration) string {
	t.Helper()
	return a.waitForLineFrom(t, 0, substr, timeout)
}

// waitForNewLine polls only lines captured after this call begins,
// ignoring any prior occurrence of substr already in the process's log
// history. Use this when substr may repeat (for example, the same
// manifest_validation_failed message recurring after a fix), so the test
// waits for the next genuinely new occurrence rather than matching a
// stale one instantly.
func (a *agentProcess) waitForNewLine(t *testing.T, substr string, timeout time.Duration) string {
	t.Helper()
	a.mu.Lock()
	startIdx := len(a.lines)
	a.mu.Unlock()
	return a.waitForLineFrom(t, startIdx, substr, timeout)
}

func (a *agentProcess) waitForLineFrom(t *testing.T, startIdx int, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		a.mu.Lock()
		for i := startIdx; i < len(a.lines); i++ {
			if strings.Contains(a.lines[i], substr) {
				line := a.lines[i]
				a.mu.Unlock()
				return line
			}
		}
		a.mu.Unlock()

		if time.Now().After(deadline) {
			a.mu.Lock()
			snapshot := strings.Join(a.lines, "\n")
			a.mu.Unlock()
			t.Fatalf("timed out after %s waiting for log line containing %q\ncaptured output:\n%s", timeout, substr, snapshot)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// isAlive reports whether the agent process is still running.
func (a *agentProcess) isAlive(t *testing.T) bool {
	t.Helper()
	if a.cmd.ProcessState != nil {
		return false
	}
	return a.cmd.Process.Signal(syscall.Signal(0)) == nil
}

// waitForExit waits for the process to exit on its own, returning its
// exit code. It fails the test if the process is still running after
// timeout.
func (a *agentProcess) waitForExit(t *testing.T, timeout time.Duration) int {
	t.Helper()

	done := make(chan error, 1)
	go func() { done <- a.cmd.Wait() }()

	select {
	case err := <-done:
		<-a.consumeDone
		if err == nil {
			return 0
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		t.Fatalf("waiting for agent process: %v", err)
		return -1
	case <-time.After(timeout):
		a.cmd.Process.Kill()
		t.Fatalf("agent did not exit within %s", timeout)
		return -1
	}
}

// stop sends SIGTERM and waits for a graceful exit, returning the exit
// code.
func (a *agentProcess) stop(t *testing.T, timeout time.Duration) int {
	t.Helper()
	if err := a.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("sending SIGTERM: %v", err)
	}
	return a.waitForExit(t, timeout)
}

// buildEnv constructs a subprocess environment from the current process's
// environment, with each key in overrides removed from the base and
// re-added once, avoiding the ambiguity of a duplicate key appearing twice
// in the resulting slice.
func buildEnv(overrides map[string]string) []string {
	base := os.Environ()
	result := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key := strings.SplitN(kv, "=", 2)[0]
		if _, overridden := overrides[key]; overridden {
			continue
		}
		result = append(result, kv)
	}
	for k, v := range overrides {
		result = append(result, k+"="+v)
	}
	return result
}
