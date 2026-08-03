package database

import (
	"testing"

	"github.com/outoforbitdev/homestead/internal/manifest"
)

func sampleCluster(name string, grants ...string) manifest.DatabaseCluster {
	return manifest.DatabaseCluster{
		Name:    name,
		Engine:  "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{
				Name: "myapp",
				Access: []manifest.AccessTier{
					{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: manifest.AccessTierReadOnly, Grants: grants},
				},
			},
		},
	}
}

func TestDetectClusterChanges_NewClusterIsChanged(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}

	changed, newSnapshots := DetectClusterChanges(m, map[string]ClusterSnapshot{})
	if len(changed) != 1 || changed[0] != "myapp-postgres" {
		t.Errorf("changed = %v, want [\"myapp-postgres\"]", changed)
	}
	if _, ok := newSnapshots["myapp-postgres"]; !ok {
		t.Fatal("newSnapshots has no entry for \"myapp-postgres\"")
	}
}

func TestDetectClusterChanges_UnchangedClusterReportsNoChanges(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}

	_, first := DetectClusterChanges(m, map[string]ClusterSnapshot{})
	changed, _ := DetectClusterChanges(m, first)
	if len(changed) != 0 {
		t.Errorf("changed = %v, want empty (nothing changed since the snapshot was taken)", changed)
	}
}

func TestDetectClusterChanges_NewGrantIsDetected(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}
	_, prev := DetectClusterChanges(m, map[string]ClusterSnapshot{})

	m.DatabaseClusters[0].Databases[0].Access[1].Grants = []string{"analytics/reporting", "monitoring/grafana"}
	changed, _ := DetectClusterChanges(m, prev)
	if len(changed) != 1 || changed[0] != "myapp-postgres" {
		t.Errorf("changed = %v, want [\"myapp-postgres\"] after adding a new grant", changed)
	}
}

func TestDetectClusterChanges_NewDatabaseIsDetected(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{sampleCluster("myapp-postgres", "analytics/reporting")}}
	_, prev := DetectClusterChanges(m, map[string]ClusterSnapshot{})

	m.DatabaseClusters[0].Databases = append(m.DatabaseClusters[0].Databases, manifest.Database{
		Name:   "second",
		Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}},
	})
	changed, _ := DetectClusterChanges(m, prev)
	if len(changed) != 1 || changed[0] != "myapp-postgres" {
		t.Errorf("changed = %v, want [\"myapp-postgres\"] after adding a new logical database", changed)
	}
}

func TestDetectClusterChanges_UnrelatedClusterUnaffected(t *testing.T) {
	m := &manifest.Manifest{DatabaseClusters: []manifest.DatabaseCluster{
		sampleCluster("cluster-a", "analytics/reporting"),
		sampleCluster("cluster-b", "monitoring/grafana"),
	}}
	_, prev := DetectClusterChanges(m, map[string]ClusterSnapshot{})

	m.DatabaseClusters[0].Databases[0].Access[1].Grants = []string{"analytics/reporting", "extra/service"}
	changed, _ := DetectClusterChanges(m, prev)
	if len(changed) != 1 || changed[0] != "cluster-a" {
		t.Errorf("changed = %v, want exactly [\"cluster-a\"] (cluster-b's content is unchanged)", changed)
	}
}
