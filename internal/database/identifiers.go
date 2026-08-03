// Package database implements database cluster provisioning
// (technical-design.md Section 12): change detection over
// database_clusters:, a Postgres/16 compose template, a docker-exec-based
// admin SQL executor, and the retry-capable ClusterOrchestrator that ties
// them together with Milestone 6/7's existing network/deployment
// building blocks.
package database

import (
	"fmt"
	"regexp"
	"strings"
)

var identifierPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// ValidateIdentifierComponent returns an error if s contains anything
// outside [a-zA-Z0-9_-]. Cluster, database, stack, and service names all
// originate from the git-controlled manifest, which does not yet enforce
// this format itself (internal/manifest/validate.go only checks
// uniqueness), so this is the last line of defense before s is used to
// build a SQL identifier or an Infisical secret key.
func ValidateIdentifierComponent(s string) error {
	if s == "" || !identifierPattern.MatchString(s) {
		return fmt.Errorf("identifier component %q contains characters outside [a-zA-Z0-9_-], refusing to use it in SQL or a secret key", s)
	}
	return nil
}

func sqlSafeName(s string) string {
	return strings.ReplaceAll(s, "-", "_")
}

// OwnerRoleName returns the Postgres role name for a database's owner.
func OwnerRoleName(database string) (string, error) {
	if err := ValidateIdentifierComponent(database); err != nil {
		return "", err
	}
	return sqlSafeName(database) + "_owner", nil
}

// GranteeRoleName returns the Postgres role name for one grantee of a
// database.
func GranteeRoleName(database, stack, service string) (string, error) {
	for _, s := range []string{database, stack, service} {
		if err := ValidateIdentifierComponent(s); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%s_%s_%s", sqlSafeName(database), sqlSafeName(stack), sqlSafeName(service)), nil
}

// AdminCredentialKey returns the Infisical secret key for a cluster's
// administrative credential (technical-design.md Section 12.2).
func AdminCredentialKey(cluster string) (string, error) {
	if err := ValidateIdentifierComponent(cluster); err != nil {
		return "", err
	}
	return strings.ToUpper(sqlSafeName(cluster)) + "_ADMIN_URL", nil
}

// GranteeCredentialKey returns the Infisical secret key for one grantee's
// credential, keyed by cluster, database, and grantee (Section 12.2).
func GranteeCredentialKey(cluster, database, stack, service string) (string, error) {
	for _, s := range []string{cluster, database, stack, service} {
		if err := ValidateIdentifierComponent(s); err != nil {
			return "", err
		}
	}
	return strings.ToUpper(fmt.Sprintf("%s_%s_%s_%s_URL", sqlSafeName(cluster), sqlSafeName(database), sqlSafeName(stack), sqlSafeName(service))), nil
}

// ClusterNetworkName returns the Docker network name for a cluster
// (technical-design.md Section 12.3). Unlike the other builders in this
// file, this does not validate cluster (network.EnsureNetwork, which
// consumes this name, will itself reject a malformed Docker network name
// via the daemon), since a Docker network name is not a SQL identifier
// and has its own, separately-enforced naming rules.
func ClusterNetworkName(cluster string) string {
	return "homestead_cluster_" + cluster
}
