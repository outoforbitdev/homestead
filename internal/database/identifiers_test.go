package database

import "testing"

func TestValidateIdentifierComponent_Valid(t *testing.T) {
	for _, s := range []string{"myapp", "myapp-postgres", "my_app", "Analytics123"} {
		if err := ValidateIdentifierComponent(s); err != nil {
			t.Errorf("ValidateIdentifierComponent(%q) returned unexpected error: %v", s, err)
		}
	}
}

func TestValidateIdentifierComponent_Invalid(t *testing.T) {
	for _, s := range []string{"myapp; DROP TABLE users;", "my app", "my'app", "", "myapp/service"} {
		if err := ValidateIdentifierComponent(s); err == nil {
			t.Errorf("ValidateIdentifierComponent(%q) returned nil error, want an error rejecting unsafe characters", s)
		}
	}
}

func TestOwnerRoleName(t *testing.T) {
	got, err := OwnerRoleName("myapp")
	if err != nil {
		t.Fatalf("OwnerRoleName() returned unexpected error: %v", err)
	}
	if got != "myapp_owner" {
		t.Errorf("OwnerRoleName(\"myapp\") = %q, want %q", got, "myapp_owner")
	}
}

func TestOwnerRoleName_RejectsUnsafeInput(t *testing.T) {
	if _, err := OwnerRoleName("myapp; --"); err == nil {
		t.Fatal("OwnerRoleName() returned nil error for unsafe input, want an error")
	}
}

func TestGranteeRoleName(t *testing.T) {
	got, err := GranteeRoleName("myapp", "analytics", "reporting")
	if err != nil {
		t.Fatalf("GranteeRoleName() returned unexpected error: %v", err)
	}
	if got != "myapp_analytics_reporting" {
		t.Errorf("GranteeRoleName(...) = %q, want %q", got, "myapp_analytics_reporting")
	}
}

func TestAdminCredentialKey(t *testing.T) {
	got, err := AdminCredentialKey("myapp-postgres")
	if err != nil {
		t.Fatalf("AdminCredentialKey() returned unexpected error: %v", err)
	}
	if got != "MYAPP_POSTGRES_ADMIN_URL" {
		t.Errorf("AdminCredentialKey(\"myapp-postgres\") = %q, want %q", got, "MYAPP_POSTGRES_ADMIN_URL")
	}
}

func TestGranteeCredentialKey(t *testing.T) {
	got, err := GranteeCredentialKey("myapp-postgres", "myapp", "analytics", "reporting")
	if err != nil {
		t.Fatalf("GranteeCredentialKey() returned unexpected error: %v", err)
	}
	want := "MYAPP_POSTGRES_MYAPP_ANALYTICS_REPORTING_URL"
	if got != want {
		t.Errorf("GranteeCredentialKey(...) = %q, want %q", got, want)
	}
}

func TestClusterNetworkName(t *testing.T) {
	got := ClusterNetworkName("myapp-postgres")
	if got != "homestead_cluster_myapp-postgres" {
		t.Errorf("ClusterNetworkName(\"myapp-postgres\") = %q, want %q", got, "homestead_cluster_myapp-postgres")
	}
}
