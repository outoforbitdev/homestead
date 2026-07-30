package config

import "testing"

func fakeEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestValidateBootstrapEnv_AllPresent(t *testing.T) {
	getenv := fakeEnv(map[string]string{
		"INFISICAL_CLIENT_ID":     "client-id",
		"INFISICAL_CLIENT_SECRET": "client-secret",
		"POSTGRES_DSN":            "postgres://homestead@localhost/homestead",
	})

	if err := ValidateBootstrapEnv(getenv); err != nil {
		t.Fatalf("ValidateBootstrapEnv() returned unexpected error: %v", err)
	}
}

func TestValidateBootstrapEnv_MissingOne(t *testing.T) {
	getenv := fakeEnv(map[string]string{
		"INFISICAL_CLIENT_ID": "client-id",
		"POSTGRES_DSN":        "postgres://homestead@localhost/homestead",
	})

	err := ValidateBootstrapEnv(getenv)
	if err == nil {
		t.Fatal("ValidateBootstrapEnv() returned nil error, want an error naming INFISICAL_CLIENT_SECRET")
	}
	const want = "INFISICAL_CLIENT_SECRET"
	if got := err.Error(); !contains(got, want) {
		t.Errorf("ValidateBootstrapEnv() error = %q, want it to contain %q", got, want)
	}
}

func TestValidateBootstrapEnv_MissingAll(t *testing.T) {
	getenv := fakeEnv(map[string]string{})

	err := ValidateBootstrapEnv(getenv)
	if err == nil {
		t.Fatal("ValidateBootstrapEnv() returned nil error, want an error naming all three variables")
	}
	for _, want := range []string{"INFISICAL_CLIENT_ID", "INFISICAL_CLIENT_SECRET", "POSTGRES_DSN"} {
		if got := err.Error(); !contains(got, want) {
			t.Errorf("ValidateBootstrapEnv() error = %q, want it to contain %q", got, want)
		}
	}
}
