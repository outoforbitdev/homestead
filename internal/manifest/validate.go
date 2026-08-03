package manifest

import (
	"fmt"

	"github.com/robfig/cron/v3"
)

// Validate checks the Section 9.4 rules that need only the manifest
// itself: uniqueness of cluster/database/stack names, the exactly-one-owner
// rule, grant uniqueness, and cron expression syntax. Cross-file rules
// (compose paths, service existence, grant-references-real-service) are
// checked separately by ValidateComposeReferences, since those require
// reading files elsewhere in the config repo.
func Validate(m *Manifest) error {
	if err := validateUniqueClusterNames(m); err != nil {
		return err
	}
	if err := validateUniqueStackNames(m); err != nil {
		return err
	}
	for _, cluster := range m.DatabaseClusters {
		if err := validateUniqueDatabaseNames(cluster); err != nil {
			return err
		}
		if err := validateClusterNameLength(cluster.Name); err != nil {
			return err
		}
		for _, db := range cluster.Databases {
			if err := validateDatabaseAccess(cluster.Name, db); err != nil {
				return err
			}
		}
		if cluster.Backup.Schedule != "" {
			if err := validateCronExpression(cluster.Name, cluster.Backup.Schedule); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateUniqueClusterNames(m *Manifest) error {
	seen := make(map[string]bool, len(m.DatabaseClusters))
	for _, c := range m.DatabaseClusters {
		if seen[c.Name] {
			return fmt.Errorf("database_clusters: duplicate cluster name %q", c.Name)
		}
		seen[c.Name] = true
	}
	return nil
}

func validateUniqueStackNames(m *Manifest) error {
	seen := make(map[string]bool, len(m.Stacks))
	for _, s := range m.Stacks {
		if seen[s.Name] {
			return fmt.Errorf("stacks: duplicate stack name %q", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

func validateUniqueDatabaseNames(cluster DatabaseCluster) error {
	seen := make(map[string]bool, len(cluster.Databases))
	for _, db := range cluster.Databases {
		if seen[db.Name] {
			return fmt.Errorf("database_clusters[%s]: duplicate database name %q", cluster.Name, db.Name)
		}
		seen[db.Name] = true
	}
	return nil
}

// validateDatabaseAccess enforces that a database has exactly one owner
// access entry with exactly one grant, and that no stack/service appears
// more than once across all access entries for the database.
func validateDatabaseAccess(clusterName string, db Database) error {
	var ownerCount int
	var ownerGrantCount int
	seenGrants := make(map[string]bool)
	for _, tier := range db.Access {
		if tier.Tier == AccessTierOwner {
			ownerCount++
			ownerGrantCount = len(tier.Grants)
		}
		for _, grant := range tier.Grants {
			if seenGrants[grant] {
				return fmt.Errorf("database_clusters[%s].databases[%s]: %q appears more than once across access grants", clusterName, db.Name, grant)
			}
			seenGrants[grant] = true
		}
	}
	if ownerCount != 1 {
		return fmt.Errorf(`database_clusters[%s].databases[%s]: must have exactly one access entry with tier "owner", found %d`, clusterName, db.Name, ownerCount)
	}
	if ownerGrantCount != 1 {
		return fmt.Errorf("database_clusters[%s].databases[%s]: owner access entry must have exactly one grant, found %d", clusterName, db.Name, ownerGrantCount)
	}
	return nil
}

// validateClusterNameLength rejects a cluster name too long for the
// agent's provisioning to succeed. The agent deploys each cluster as a
// single-service Swarm stack where the stack name and its one service
// name are both the cluster's own name (internal/database/template.go's
// convention), so Docker's Swarm-qualified "<stack>_<service>" name
// doubles the cluster name plus one separator character. Docker rejects
// any such qualified name over 63 characters, so the cluster name itself
// must stay at or under 31 characters for deployment to succeed;
// catching this here gives a clear parse-time error instead of an opaque
// Docker daemon failure at deploy time.
func validateClusterNameLength(clusterName string) error {
	const maxClusterNameLength = 31
	if len(clusterName) > maxClusterNameLength {
		return fmt.Errorf("database_clusters: cluster name %q is %d characters, exceeding the maximum of %d (the agent's Swarm-qualified name for this cluster's container doubles the name, and Docker rejects names over 63 characters total)", clusterName, len(clusterName), maxClusterNameLength)
	}
	return nil
}

// validateCronExpression checks that schedule is a valid standard 5-field
// cron expression (minute hour day-of-month month day-of-week).
func validateCronExpression(clusterName, schedule string) error {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	if _, err := parser.Parse(schedule); err != nil {
		return fmt.Errorf("database_clusters[%s].backup.schedule: invalid cron expression %q: %w", clusterName, schedule, err)
	}
	return nil
}
