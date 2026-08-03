package database

import (
	"strings"
	"testing"
)

func TestRoleExistsSQL_ContainsRoleName(t *testing.T) {
	got := RoleExistsSQL("myapp_owner")
	if !strings.Contains(got, "myapp_owner") {
		t.Errorf("RoleExistsSQL() = %q, want it to reference the role name", got)
	}
	if !strings.Contains(got, "pg_roles") {
		t.Errorf("RoleExistsSQL() = %q, want it to query pg_roles", got)
	}
}

func TestDatabaseExistsSQL_ContainsDatabaseName(t *testing.T) {
	got := DatabaseExistsSQL("myapp")
	if !strings.Contains(got, "myapp") {
		t.Errorf("DatabaseExistsSQL() = %q, want it to reference the database name", got)
	}
	if !strings.Contains(got, "pg_database") {
		t.Errorf("DatabaseExistsSQL() = %q, want it to query pg_database", got)
	}
}

func TestCreateOwnerSQL_ContainsRoleDatabaseAndPassword(t *testing.T) {
	got := CreateOwnerSQL("myapp", "myapp_owner", "abc123")
	if !strings.Contains(got, "CREATE ROLE myapp_owner") {
		t.Errorf("CreateOwnerSQL() = %q, want it to create the owner role", got)
	}
	if !strings.Contains(got, "abc123") {
		t.Errorf("CreateOwnerSQL() = %q, want it to set the given password", got)
	}
	if !strings.Contains(got, "CREATE DATABASE myapp OWNER myapp_owner") {
		t.Errorf("CreateOwnerSQL() = %q, want it to create the database owned by the role", got)
	}
}

func TestCreateGranteeSQL_ReadWrite(t *testing.T) {
	got, err := CreateGranteeSQL("read_write", "myapp", "myapp_analytics_reporting", "myapp_owner", "xyz789")
	if err != nil {
		t.Fatalf("CreateGranteeSQL() returned unexpected error: %v", err)
	}
	for _, want := range []string{
		"CREATE ROLE myapp_analytics_reporting",
		"xyz789",
		"GRANT CONNECT ON DATABASE myapp TO myapp_analytics_reporting",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO myapp_analytics_reporting",
		"ALTER DEFAULT PRIVILEGES FOR ROLE myapp_owner IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO myapp_analytics_reporting",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("CreateGranteeSQL(read_write) = %q, want it to contain %q", got, want)
		}
	}
}

func TestCreateGranteeSQL_ReadOnly(t *testing.T) {
	got, err := CreateGranteeSQL("read_only", "myapp", "myapp_monitoring_grafana", "myapp_owner", "def456")
	if err != nil {
		t.Fatalf("CreateGranteeSQL() returned unexpected error: %v", err)
	}
	if !strings.Contains(got, "GRANT SELECT ON ALL TABLES IN SCHEMA public TO myapp_monitoring_grafana") {
		t.Errorf("CreateGranteeSQL(read_only) = %q, want SELECT-only grants", got)
	}
	if strings.Contains(got, "INSERT") || strings.Contains(got, "UPDATE") || strings.Contains(got, "DELETE") {
		t.Errorf("CreateGranteeSQL(read_only) = %q, want no write grants", got)
	}
}

func TestCreateGranteeSQL_UnknownTierReturnsError(t *testing.T) {
	_, err := CreateGranteeSQL("owner", "myapp", "myapp_owner", "myapp_owner", "abc123")
	if err == nil {
		t.Fatal("CreateGranteeSQL(\"owner\") returned nil error, want an error naming an unsupported tier (owner is handled by CreateOwnerSQL, not this function)")
	}
}
