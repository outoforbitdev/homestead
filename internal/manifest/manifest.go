// internal/manifest/manifest.go
package manifest

// Manifest is a placeholder for the full Homestead manifest schema
// (stacks + database_clusters). It exists in Milestone 1 only so that
// ConfigProvider.Fetch has a concrete return type to compile against.
// The full schema — including the nested databases[].access[] structure —
// is defined in Milestone 2 (technical-design.md Section 9.2).
type Manifest struct{}
