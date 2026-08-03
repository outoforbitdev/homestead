package database

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

// ClusterSnapshot captures everything change detection needs to compare
// one cluster's databases[]/access[] content between polls. Engine and
// version changes are out of scope for Phase 1 (technical-design.md
// Section 19, Open Question 2) and are not compared here.
type ClusterSnapshot struct {
	ContentHash string
}

// DetectClusterChanges returns the names of clusters in m whose
// databases[]/access[] content differs from prevSnapshots, and the
// freshly computed snapshot for every cluster in m regardless of whether
// anything changed (technical-design.md Section 11.2, extended to
// database_clusters:).
func DetectClusterChanges(m *manifest.Manifest, prevSnapshots map[string]ClusterSnapshot) ([]string, map[string]ClusterSnapshot) {
	var changed []string
	newSnapshots := make(map[string]ClusterSnapshot, len(m.DatabaseClusters))

	for _, cluster := range m.DatabaseClusters {
		hash := clusterContentHash(cluster)
		prev, had := prevSnapshots[cluster.Name]
		if !had || prev.ContentHash != hash {
			changed = append(changed, cluster.Name)
		}
		newSnapshots[cluster.Name] = ClusterSnapshot{ContentHash: hash}
	}

	return changed, newSnapshots
}

// clusterContentHash returns a deterministic hash of a cluster's
// databases[]/access[] content, independent of map/slice ordering
// quirks a YAML re-parse might introduce (grants within a tier are
// sorted before hashing, since their order carries no meaning).
func clusterContentHash(cluster manifest.DatabaseCluster) string {
	h := sha256.New()
	for _, db := range cluster.Databases {
		// hash.Hash.Write never returns an error (per the crypto/sha256 and
		// hash.Hash contracts), so the fmt.Fprintf return values below are
		// intentionally ignored.
		_, _ = fmt.Fprintf(h, "db:%s\n", db.Name)
		for _, tier := range db.Access {
			grants := append([]string(nil), tier.Grants...)
			sort.Strings(grants)
			_, _ = fmt.Fprintf(h, "tier:%s\n", tier.Tier)
			for _, g := range grants {
				_, _ = fmt.Fprintf(h, "grant:%s\n", g)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
