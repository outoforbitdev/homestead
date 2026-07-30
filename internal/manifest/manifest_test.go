package manifest

import "testing"

const exampleManifest = `
version: "1"

database_clusters:
  - name: myapp-postgres
    engine: postgres
    version: "16"
    databases:
      - name: myapp
        access:
          - tier: owner
            grants:
              - myapp/api
          - tier: read_only
            grants:
              - analytics/reporting
              - monitoring/grafana
    backup:
      schedule: "0 2 * * *"
      destination: /mnt/backup/myapp-postgres
      retention_days: 7

stacks:
  - name: myapp
    compose: stacks/myapp.yml
    services:
      api:
        type: application
        secret_project: myapp-prod
        secrets:
          - API_KEY

  - name: analytics
    compose: stacks/analytics.yml
    services:
      reporting:
        type: application
        secret_project: analytics-prod
        secrets: []

  - name: monitoring
    compose: stacks/monitoring.yml
    services:
      grafana:
        type: application
        secret_project: monitoring
        secrets:
          - GF_SECURITY_ADMIN_PASSWORD
`

func TestParse_FullExample(t *testing.T) {
	m, err := Parse([]byte(exampleManifest))
	if err != nil {
		t.Fatalf("Parse() returned unexpected error: %v", err)
	}

	if m.Version != "1" {
		t.Errorf("Version = %q, want %q", m.Version, "1")
	}

	if len(m.DatabaseClusters) != 1 {
		t.Fatalf("len(DatabaseClusters) = %d, want 1", len(m.DatabaseClusters))
	}
	cluster := m.DatabaseClusters[0]
	if cluster.Name != "myapp-postgres" {
		t.Errorf("cluster.Name = %q, want %q", cluster.Name, "myapp-postgres")
	}
	if cluster.Engine != "postgres" || cluster.Version != "16" {
		t.Errorf("cluster.Engine/Version = %q/%q, want postgres/16", cluster.Engine, cluster.Version)
	}
	if len(cluster.Databases) != 1 {
		t.Fatalf("len(cluster.Databases) = %d, want 1", len(cluster.Databases))
	}
	db := cluster.Databases[0]
	if db.Name != "myapp" {
		t.Errorf("db.Name = %q, want %q", db.Name, "myapp")
	}
	if len(db.Access) != 2 {
		t.Fatalf("len(db.Access) = %d, want 2", len(db.Access))
	}
	if db.Access[0].Tier != AccessTierOwner || len(db.Access[0].Grants) != 1 || db.Access[0].Grants[0] != "myapp/api" {
		t.Errorf("db.Access[0] = %+v, want owner tier with one grant myapp/api", db.Access[0])
	}
	if db.Access[1].Tier != AccessTierReadOnly || len(db.Access[1].Grants) != 2 {
		t.Errorf("db.Access[1] = %+v, want read_only tier with two grants", db.Access[1])
	}
	if cluster.Backup.Schedule != "0 2 * * *" {
		t.Errorf("cluster.Backup.Schedule = %q, want %q", cluster.Backup.Schedule, "0 2 * * *")
	}
	if cluster.Backup.Destination != "/mnt/backup/myapp-postgres" {
		t.Errorf("cluster.Backup.Destination = %q, want %q", cluster.Backup.Destination, "/mnt/backup/myapp-postgres")
	}
	if cluster.Backup.RetentionDays != 7 {
		t.Errorf("cluster.Backup.RetentionDays = %d, want 7", cluster.Backup.RetentionDays)
	}

	if len(m.Stacks) != 3 {
		t.Fatalf("len(Stacks) = %d, want 3", len(m.Stacks))
	}
	apiStack := m.Stacks[0]
	if apiStack.Name != "myapp" || apiStack.Compose != "stacks/myapp.yml" {
		t.Errorf("Stacks[0] = %+v, want name myapp, compose stacks/myapp.yml", apiStack)
	}
	svc, ok := apiStack.Services["api"]
	if !ok {
		t.Fatalf(`Stacks[0].Services missing "api"`)
	}
	if svc.Type != "application" || svc.SecretProject != "myapp-prod" || len(svc.Secrets) != 1 || svc.Secrets[0] != "API_KEY" {
		t.Errorf("Stacks[0].Services[api] = %+v, unexpected fields", svc)
	}
}

func TestParse_MalformedYAML(t *testing.T) {
	_, err := Parse([]byte("stacks: [this is not, valid: yaml"))
	if err == nil {
		t.Fatal("Parse() returned nil error, want a YAML parse error")
	}
}

func TestParse_TypoTopLevelKeyIsRejected(t *testing.T) {
	const typoManifest = `
version: "1"
stack:
  - name: myapp
    compose: stacks/myapp.yml
`
	m, err := Parse([]byte(typoManifest))
	if err == nil {
		t.Fatalf("Parse() returned nil error for a typo'd top-level key, want a strict-decoding error; got manifest %+v", m)
	}
}

func TestParse_EmptyManifest(t *testing.T) {
	m, err := Parse([]byte(""))
	if err != nil {
		t.Fatalf("Parse() returned unexpected error for empty input: %v", err)
	}
	if len(m.Stacks) != 0 || len(m.DatabaseClusters) != 0 {
		t.Errorf("Parse(\"\") = %+v, want zero-value Manifest", m)
	}
}
