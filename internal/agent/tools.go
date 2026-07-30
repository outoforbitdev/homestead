package agent

import (
	"fmt"
	"strings"
)

// requiredTools are the external binaries the agent shells out to. Docker
// Swarm milestones (Milestone 6+) rely on "docker"; the Git config provider
// (Milestone 2) relies on "git". Both are checked together here per
// technical-design.md Section 4.4 step 3, which folds the docker check in
// alongside the git check already established at this point in the plan.
var requiredTools = []string{"git", "docker"}

// CheckToolsPresent confirms every required external tool is on PATH.
// lookPath is injected (rather than calling exec.LookPath directly) so
// tests do not depend on the real host's installed tools.
func CheckToolsPresent(lookPath func(string) (string, error)) error {
	var missing []string
	for _, tool := range requiredTools {
		if _, err := lookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("required tool(s) not found on PATH: %s", strings.Join(missing, ", "))
	}
	return nil
}
