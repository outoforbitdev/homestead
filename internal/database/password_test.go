package database

import "testing"

func TestGeneratePassword_ReturnsHexEncoded64Chars(t *testing.T) {
	got, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword() returned unexpected error: %v", err)
	}
	if len(got) != 64 {
		t.Errorf("GeneratePassword() returned %d characters, want 64 (32 random bytes hex-encoded)", len(got))
	}
	for _, r := range got {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			t.Fatalf("GeneratePassword() returned a non-hex character %q, want only [0-9a-f] (no SQL-escaping-relevant characters)", r)
		}
	}
}

func TestGeneratePassword_ReturnsDistinctValues(t *testing.T) {
	a, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword() returned unexpected error: %v", err)
	}
	b, err := GeneratePassword()
	if err != nil {
		t.Fatalf("GeneratePassword() (second call) returned unexpected error: %v", err)
	}
	if a == b {
		t.Error("GeneratePassword() returned the same value twice in a row, want cryptographically distinct passwords")
	}
}
