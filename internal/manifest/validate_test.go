package manifest

import (
	"strings"
	"testing"
)

func validDatabaseCluster() DatabaseCluster {
	return DatabaseCluster{
		Name:    "myapp-postgres",
		Engine:  "postgres",
		Version: "16",
		Databases: []Database{
			{
				Name: "myapp",
				Access: []AccessTier{
					{Tier: AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: AccessTierReadOnly, Grants: []string{"analytics/reporting"}},
				},
			},
		},
		Backup: Backup{Schedule: "0 2 * * *"},
	}
}

func TestValidate_ValidManifest(t *testing.T) {
	m := &Manifest{
		DatabaseClusters: []DatabaseCluster{validDatabaseCluster()},
		Stacks:           []Stack{{Name: "myapp"}, {Name: "analytics"}},
	}
	if err := Validate(m); err != nil {
		t.Fatalf("Validate() returned unexpected error: %v", err)
	}
}

func TestValidate_DuplicateClusterName(t *testing.T) {
	c := validDatabaseCluster()
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c, c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate cluster name error")
	}
	if !contains(err.Error(), "duplicate cluster name") {
		t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), "duplicate cluster name")
	}
}

func TestValidate_DuplicateStackName(t *testing.T) {
	m := &Manifest{Stacks: []Stack{{Name: "myapp"}, {Name: "myapp"}}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate stack name error")
	}
	if !contains(err.Error(), "duplicate stack name") {
		t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), "duplicate stack name")
	}
}

func TestValidate_DuplicateDatabaseNameWithinCluster(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases = append(c.Databases, c.Databases[0])
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate database name error")
	}
	if !contains(err.Error(), "duplicate database name") {
		t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), "duplicate database name")
	}
}

func TestValidate_MissingOwnerTier(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access = []AccessTier{{Tier: AccessTierReadOnly, Grants: []string{"analytics/reporting"}}}
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a missing-owner error")
	}
	if !contains(err.Error(), `exactly one access entry with tier "owner"`) {
		t.Errorf("Validate() error = %q, want it to mention the owner-tier rule", err.Error())
	}
}

func TestValidate_MultipleOwnerTiers(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access = append(c.Databases[0].Access, AccessTier{Tier: AccessTierOwner, Grants: []string{"other/svc"}})
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	if err := Validate(m); err == nil {
		t.Fatal("Validate() returned nil error, want a multiple-owner error")
	}
}

func TestValidate_OwnerTierMultipleGrants(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access[0].Grants = []string{"myapp/api", "myapp/worker"}
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want an owner-must-have-one-grant error")
	}
	if !contains(err.Error(), "exactly one grant") {
		t.Errorf("Validate() error = %q, want it to mention the one-grant rule", err.Error())
	}
}

func TestValidate_DuplicateGrantAcrossTiers(t *testing.T) {
	c := validDatabaseCluster()
	c.Databases[0].Access = append(c.Databases[0].Access, AccessTier{Tier: AccessTierReadWrite, Grants: []string{"myapp/api"}})
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want a duplicate-grant error")
	}
	if !contains(err.Error(), "appears more than once") {
		t.Errorf("Validate() error = %q, want it to mention the duplicate grant", err.Error())
	}
}

func TestValidate_InvalidCronExpression(t *testing.T) {
	c := validDatabaseCluster()
	c.Backup.Schedule = "not a cron expression"
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error, want an invalid cron expression error")
	}
	if !contains(err.Error(), "invalid cron expression") {
		t.Errorf("Validate() error = %q, want it to mention the invalid cron expression", err.Error())
	}
}

func TestValidate_EmptyBackupScheduleSkipped(t *testing.T) {
	c := validDatabaseCluster()
	c.Backup = Backup{}
	m := &Manifest{DatabaseClusters: []DatabaseCluster{c}}
	if err := Validate(m); err != nil {
		t.Fatalf("Validate() returned unexpected error for an unconfigured backup: %v", err)
	}
}

func TestValidate_ClusterNameTooLongReturnsError(t *testing.T) {
	m := &Manifest{
		DatabaseClusters: []DatabaseCluster{
			{
				Name:    "this-cluster-name-is-definitely-too-long-for-swarm",
				Engine:  "postgres",
				Version: "16",
				Databases: []Database{
					{Name: "myapp", Access: []AccessTier{{Tier: AccessTierOwner, Grants: []string{"myapp/api"}}}},
				},
			},
		},
	}
	err := Validate(m)
	if err == nil {
		t.Fatal("Validate() returned nil error for a cluster name over 31 characters, want an error")
	}
}

func TestValidate_ClusterNameAtLimitIsAccepted(t *testing.T) {
	name := strings.Repeat("a", 31) // exactly at the limit
	m := &Manifest{
		DatabaseClusters: []DatabaseCluster{
			{
				Name:    name,
				Engine:  "postgres",
				Version: "16",
				Databases: []Database{
					{Name: "myapp", Access: []AccessTier{{Tier: AccessTierOwner, Grants: []string{"myapp/api"}}}},
				},
			},
		},
	}
	if err := Validate(m); err != nil {
		t.Errorf("Validate() returned unexpected error for a 31-character cluster name (exactly at the limit): %v", err)
	}
}

// contains is a small substring helper, matching the pattern already used
// in internal/config's and internal/agent's test files.
func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
