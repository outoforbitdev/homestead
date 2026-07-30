package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// Access tier values for AccessTier.Tier (technical-design.md Section 9.2).
const (
	AccessTierOwner     = "owner"
	AccessTierReadWrite = "read_write"
	AccessTierReadOnly  = "read_only"
)

// Manifest is the parsed representation of manifest.yml, the config repo's
// index file (technical-design.md Section 9.2). It covers both database_clusters
// and stacks; the full nested databases[].access[] structure is present now
// even though nothing acts on it until later milestones, so the schema
// doesn't need retrofitting.
type Manifest struct {
	Version          string            `yaml:"version"`
	DatabaseClusters []DatabaseCluster `yaml:"database_clusters"`
	Stacks           []Stack           `yaml:"stacks"`
}

// DatabaseCluster is a single agent-managed database engine instance that
// may hold more than one logical database. A cluster has no corresponding
// entry in any Compose file.
type DatabaseCluster struct {
	Name      string     `yaml:"name"`
	Engine    string     `yaml:"engine"`
	Version   string     `yaml:"version"`
	Databases []Database `yaml:"databases"`
	Backup    Backup     `yaml:"backup"`
}

// Database is a single logical database within a cluster, unique within
// that cluster (not across the whole manifest).
type Database struct {
	Name   string       `yaml:"name"`
	Access []AccessTier `yaml:"access"`
}

// AccessTier grants one permission tier (owner, read_write, or read_only)
// to a list of "<stack>/<service>" consumers. Access is declared entirely
// on the cluster side; app services never declare a database dependency on
// their own manifest entry.
type AccessTier struct {
	Tier   string   `yaml:"tier"`
	Grants []string `yaml:"grants"`
}

// Backup configures scheduled backups for a database cluster. Backups
// operate at cluster granularity: one backup captures every logical
// database in the cluster.
type Backup struct {
	Schedule      string `yaml:"schedule"`
	Destination   string `yaml:"destination"`
	RetentionDays int    `yaml:"retention_days"`
}

// Stack is a Docker Swarm stack deployed from a compose file. Name becomes
// the Swarm stack name and must be unique across the manifest.
type Stack struct {
	Name     string             `yaml:"name"`
	Compose  string             `yaml:"compose"`
	Services map[string]Service `yaml:"services"`
}

// Service is a single service within a stack. It has no database-related
// field at all: the agent determines what to inject by scanning
// database_clusters[].databases[].access[].grants for this stack/service
// at deploy time, not by anything declared here.
type Service struct {
	Type          string   `yaml:"type"`
	SecretProject string   `yaml:"secret_project"`
	Secrets       []string `yaml:"secrets"`
}

// Parse decodes manifest.yml content into a Manifest. Decoding is strict:
// an unrecognized top-level or nested key (for example a typo'd "stack:"
// instead of "stacks:") is a parse error rather than being silently
// ignored, since a silently-ignored typo would otherwise produce an empty
// Manifest that passes both validation passes trivially. Empty input
// decodes to a zero-value Manifest with no error. Parse does not perform
// any of the Section 9.4 validation rules; call Validate and
// ValidateComposeReferences afterward.
func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parsing manifest: %w", err)
	}
	return &m, nil
}
