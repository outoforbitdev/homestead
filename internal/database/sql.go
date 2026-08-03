package database

import "fmt"

// RoleExistsSQL returns a query whose output (via psql -tAc) is "1" if
// role exists, or empty if it does not. role must already be
// validated/safe (e.g. via OwnerRoleName or GranteeRoleName).
func RoleExistsSQL(role string) string {
	return fmt.Sprintf("SELECT 1 FROM pg_roles WHERE rolname = '%s';", role)
}

// DatabaseExistsSQL returns a query whose output (via psql -tAc) is "1"
// if database exists, or empty if it does not. database must already be
// validated/safe (e.g. via ValidateIdentifierComponent).
func DatabaseExistsSQL(database string) string {
	return fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname = '%s';", database)
}

// CreateOwnerSQL returns the SQL that creates database's owner role and
// the database itself, owned by that role (technical-design.md Section
// 12.2 step 1). All three arguments must already be validated/safe.
func CreateOwnerSQL(database, ownerRole, password string) string {
	return fmt.Sprintf(
		"CREATE ROLE %s WITH PASSWORD '%s' LOGIN;\nCREATE DATABASE %s OWNER %s;\n",
		ownerRole, password, database, ownerRole,
	)
}

// CreateGranteeSQL returns the SQL that creates one grantee role for
// database with the given access tier's grants (Section 12.2 step 2).
// tier must be "read_write" or "read_only". All string arguments must
// already be validated/safe.
func CreateGranteeSQL(tier, database, role, ownerRole, password string) (string, error) {
	var privileges string
	switch tier {
	case "read_write":
		privileges = "SELECT, INSERT, UPDATE, DELETE"
	case "read_only":
		privileges = "SELECT"
	default:
		return "", fmt.Errorf("database: unsupported access tier %q (owner is handled by CreateOwnerSQL, not CreateGranteeSQL)", tier)
	}
	return fmt.Sprintf(
		"CREATE ROLE %s WITH PASSWORD '%s' LOGIN;\n"+
			"GRANT CONNECT ON DATABASE %s TO %s;\n"+
			"GRANT USAGE ON SCHEMA public TO %s;\n"+
			"GRANT %s ON ALL TABLES IN SCHEMA public TO %s;\n"+
			"ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT %s ON TABLES TO %s;\n",
		role, password,
		database, role,
		role,
		privileges, role,
		ownerRole, privileges, role,
	), nil
}
