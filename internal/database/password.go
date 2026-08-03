package database

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// GeneratePassword returns a cryptographically random, hex-encoded
// password. Hex encoding is deliberate: the resulting string contains
// only [0-9a-f], so it never requires SQL-string escaping when embedded
// directly into a generated CREATE ROLE statement.
func GeneratePassword() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating password: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
