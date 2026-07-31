package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// composeFile is the minimal shape needed to read a service's image
// reference out of a Docker Compose file.
type composeFile struct {
	Services map[string]struct {
		Image string `yaml:"image"`
	} `yaml:"services"`
}

// serviceImage reads composePath and returns serviceName's image
// reference, or an error if the file can't be read/parsed or the service
// isn't present.
func serviceImage(composePath, serviceName string) (string, error) {
	data, err := os.ReadFile(composePath)
	if err != nil {
		return "", fmt.Errorf("reading compose file %s: %w", composePath, err)
	}
	var cf composeFile
	if err := yaml.Unmarshal(data, &cf); err != nil {
		return "", fmt.Errorf("parsing compose file %s: %w", composePath, err)
	}
	svc, ok := cf.Services[serviceName]
	if !ok {
		return "", fmt.Errorf("compose file %s has no service %q", composePath, serviceName)
	}
	return svc.Image, nil
}

// composeFileHash returns a hex-encoded SHA-256 hash of composePath's raw
// file content, used by change detection to notice compose-only edits
// that don't change any service's image or the manifest's secret list
// (technical-design.md Section 11.2).
func composeFileHash(composePath string) (string, error) {
	data, err := os.ReadFile(composePath)
	if err != nil {
		return "", fmt.Errorf("reading compose file %s: %w", composePath, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
