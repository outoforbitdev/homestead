package config

import (
	"fmt"
	"strings"
)

// requiredBootstrapEnvVars are the only credentials the agent reads directly
// from the OS environment (Section 5.3) — every other credential flows
// through a SecretProvider.
var requiredBootstrapEnvVars = []string{
	"INFISICAL_CLIENT_ID",
	"INFISICAL_CLIENT_SECRET",
	"POSTGRES_DSN",
}

// ValidateBootstrapEnv confirms every bootstrap credential env var is set.
// getenv is injected (rather than calling os.Getenv directly) so tests don't
// depend on process-global environment state.
func ValidateBootstrapEnv(getenv func(string) string) error {
	var missing []string
	for _, name := range requiredBootstrapEnvVars {
		if getenv(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required bootstrap environment variable(s): %s", strings.Join(missing, ", "))
	}
	return nil
}
