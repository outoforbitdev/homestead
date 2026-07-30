package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// composeFile is the minimal shape needed to read service names out of a
// Docker Compose file (technical-design.md Section 9.3). The agent does not
// otherwise interpret compose file content in this milestone.
type composeFile struct {
	Services map[string]interface{} `yaml:"services"`
}

// ValidateComposeReferences checks the Section 9.4 rules that require
// reading files elsewhere in the config repo: every stack's compose path
// exists, every declared service key matches a service in that compose
// file, and every database access grant references a stack/service that
// actually exists in stacks:. repoRoot is the local clone's root directory
// that compose paths are relative to.
func ValidateComposeReferences(m *Manifest, repoRoot string) error {
	stackServices := make(map[string]map[string]bool, len(m.Stacks))

	for _, stack := range m.Stacks {
		composePath := filepath.Join(repoRoot, stack.Compose)
		rel, err := filepath.Rel(repoRoot, composePath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("stacks[%s]: compose path %q resolves outside the config repo", stack.Name, stack.Compose)
		}
		data, err := os.ReadFile(composePath)
		if err != nil {
			return fmt.Errorf("stacks[%s]: compose file %q not found: %w", stack.Name, stack.Compose, err)
		}

		var cf composeFile
		if err := yaml.Unmarshal(data, &cf); err != nil {
			return fmt.Errorf("stacks[%s]: parsing compose file %q: %w", stack.Name, stack.Compose, err)
		}

		services := make(map[string]bool, len(stack.Services))
		for serviceName := range stack.Services {
			if _, ok := cf.Services[serviceName]; !ok {
				return fmt.Errorf("stacks[%s]: service %q has no matching service in compose file %q", stack.Name, serviceName, stack.Compose)
			}
			services[serviceName] = true
		}
		stackServices[stack.Name] = services
	}

	for _, cluster := range m.DatabaseClusters {
		for _, db := range cluster.Databases {
			for _, tier := range db.Access {
				for _, grant := range tier.Grants {
					stackName, serviceName, ok := splitGrant(grant)
					if !ok {
						return fmt.Errorf(`database_clusters[%s].databases[%s]: grant %q is not in "stack/service" form`, cluster.Name, db.Name, grant)
					}
					services, ok := stackServices[stackName]
					if !ok {
						return fmt.Errorf("database_clusters[%s].databases[%s]: grant %q references unknown stack %q", cluster.Name, db.Name, grant, stackName)
					}
					if !services[serviceName] {
						return fmt.Errorf("database_clusters[%s].databases[%s]: grant %q references unknown service %q in stack %q", cluster.Name, db.Name, grant, serviceName, stackName)
					}
				}
			}
		}
	}

	return nil
}

// splitGrant splits a "<stack>/<service>" grant reference into its two
// parts, reporting ok=false if it isn't in that form.
func splitGrant(grant string) (stack, service string, ok bool) {
	idx := strings.IndexByte(grant, '/')
	if idx <= 0 || idx == len(grant)-1 {
		return "", "", false
	}
	return grant[:idx], grant[idx+1:], true
}
