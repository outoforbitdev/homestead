package agent

import (
	"errors"
	"testing"
)

// fakeLookPath returns a test LookPath function that uses the provided map
// to determine whether a tool is found.
func fakeLookPath(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if path, ok := found[name]; ok {
			return path, nil
		}
		return "", errors.New("executable file not found in $PATH")
	}
}

func TestCheckToolsPresent_AllFound(t *testing.T) {
	lookPath := fakeLookPath(map[string]string{
		"git":    "/usr/bin/git",
		"docker": "/usr/local/bin/docker",
	})

	if err := CheckToolsPresent(lookPath); err != nil {
		t.Fatalf("CheckToolsPresent() returned unexpected error: %v", err)
	}
}

func TestCheckToolsPresent_MissingOne(t *testing.T) {
	lookPath := fakeLookPath(map[string]string{
		"git": "/usr/bin/git",
	})

	err := CheckToolsPresent(lookPath)
	if err == nil {
		t.Fatal("CheckToolsPresent() returned nil error, want an error naming docker")
	}
	if got := err.Error(); !contains(got, "docker") {
		t.Errorf("CheckToolsPresent() error = %q, want it to contain %q", got, "docker")
	}
}

func TestCheckToolsPresent_MissingAll(t *testing.T) {
	err := CheckToolsPresent(fakeLookPath(map[string]string{}))
	if err == nil {
		t.Fatal("CheckToolsPresent() returned nil error, want an error naming git and docker")
	}
	for _, want := range []string{"git", "docker"} {
		if got := err.Error(); !contains(got, want) {
			t.Errorf("CheckToolsPresent() error = %q, want it to contain %q", got, want)
		}
	}
}

// contains checks whether needle is found as a substring in haystack.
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
