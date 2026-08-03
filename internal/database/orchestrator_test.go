package database

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

type fakeClusterStateStore struct {
	mu            sync.Mutex
	deployments   []state.Deployment
	updates       map[string]state.DeploymentStatus
	serviceStates []state.ServiceState
	nextID        int
}

func newFakeClusterStateStore() *fakeClusterStateStore {
	return &fakeClusterStateStore{updates: make(map[string]state.DeploymentStatus)}
}

func (f *fakeClusterStateStore) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "cluster-dep-" + string(rune('a'+f.nextID))
	f.deployments = append(f.deployments, d)
	return id, nil
}

func (f *fakeClusterStateStore) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates[id] = status
	return nil
}

func (f *fakeClusterStateStore) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error {
	return nil
}

func (f *fakeClusterStateStore) RecordBackup(ctx context.Context, b state.BackupRecord) error {
	return nil
}

func (f *fakeClusterStateStore) UpdateServiceState(ctx context.Context, s state.ServiceState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serviceStates = append(f.serviceStates, s)
	return nil
}

type fakeClusterSecretProvider struct {
	mu      sync.Mutex
	secrets map[string]string
}

func newFakeClusterSecretProvider() *fakeClusterSecretProvider {
	return &fakeClusterSecretProvider{secrets: make(map[string]string)}
}

func (f *fakeClusterSecretProvider) GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make(map[string]string, len(keys))
	for _, k := range keys {
		v, ok := f.secrets[k]
		if !ok {
			return nil, &missingSecretError{key: k}
		}
		result[k] = v
	}
	return result, nil
}

func (f *fakeClusterSecretProvider) SetSecret(ctx context.Context, projectRef, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[key] = value
	return nil
}

type missingSecretError struct{ key string }

func (e *missingSecretError) Error() string { return "secret not found: " + e.key }

// removeClusterVolume removes the named Docker volume a cluster's compose
// template creates (internal/database/template.go's ComposeYAML declares
// "<clusterName>_data", which Swarm prefixes with the stack name,
// producing "<clusterName>_<clusterName>_data"). docker stack rm does
// NOT remove named volumes, and is itself asynchronous (it returns before
// the stack's container has actually finished terminating), so a volume
// removal attempted immediately afterward can fail because the volume
// still appears in use. This retries briefly rather than leaving a stale
// volume behind that would silently corrupt the NEXT run of this same
// fixed-name test (confirmed: this happened for real in this repo before
// this fix, a leftover volume from one run caused the next run's
// orchestrator to correctly skip already-provisioned work, but the
// test's own fresh fake secret provider then failed asserting a
// credential was never written).
func removeClusterVolume(clusterName string) {
	volumeName := clusterName + "_" + clusterName + "_data"
	deadline := time.Now().Add(15 * time.Second)
	for {
		if err := exec.Command("docker", "volume", "rm", volumeName).Run(); err == nil {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func TestClusterOrchestrator_ProvisionCluster_CreatesDatabaseAndRoles(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := "homestead-db-orch-test"
	exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	exec.Command("docker", "stack", "rm", clusterName).Run()
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
		removeClusterVolume(clusterName)
	})

	fakeStore := newFakeClusterStateStore()
	fakeSecrets := newFakeClusterSecretProvider()
	o := &ClusterOrchestrator{
		StateStore:        fakeStore,
		SecretProvider:    fakeSecrets,
		MaxRetries:        1,
		RetryBaseInterval: time.Second,
		HealthTimeout:     90 * time.Second,
	}

	cluster := manifest.DatabaseCluster{
		Name:    clusterName,
		Engine:  "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{
				Name: "myapp",
				Access: []manifest.AccessTier{
					{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: manifest.AccessTierReadOnly, Grants: []string{"analytics/reporting"}},
				},
			},
		},
	}

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("ProvisionCluster() returned unexpected error: %v", err)
	}

	adminKey, _ := AdminCredentialKey(clusterName)
	fakeSecrets.mu.Lock()
	adminPassword, ok := fakeSecrets.secrets[adminKey]
	fakeSecrets.mu.Unlock()
	if !ok {
		t.Fatalf("admin credential %q was not written to Infisical", adminKey)
	}

	ownerKey, _ := GranteeCredentialKey(clusterName, "myapp", "myapp", "api")
	fakeSecrets.mu.Lock()
	_, ok = fakeSecrets.secrets[ownerKey]
	fakeSecrets.mu.Unlock()
	if !ok {
		t.Errorf("owner credential %q was not written to Infisical", ownerKey)
	}

	readOnlyKey, _ := GranteeCredentialKey(clusterName, "myapp", "analytics", "reporting")
	fakeSecrets.mu.Lock()
	_, ok = fakeSecrets.secrets[readOnlyKey]
	fakeSecrets.mu.Unlock()
	if !ok {
		t.Errorf("read-only grantee credential %q was not written to Infisical", readOnlyKey)
	}

	containerID, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}
	output, err := RunAdminSQL(context.Background(), containerID, adminPassword, "postgres", DatabaseExistsSQL("myapp"))
	if err != nil {
		t.Fatalf("RunAdminSQL() returned unexpected error: %v", err)
	}
	if output == "" {
		t.Error("logical database \"myapp\" does not exist after ProvisionCluster()")
	}
}

func TestClusterOrchestrator_ProvisionCluster_RedeployDoesNotRegenerateCredentials(t *testing.T) {
	skipUnlessSwarmActive(t)

	// Kept short deliberately: FindClusterContainerID/ComposeYAML's
	// single-service-stack convention (Tasks 3/4) derives the Swarm
	// qualified service name as "<clusterName>_<clusterName>", and
	// Docker rejects any service name over 63 characters, so clusterName
	// itself must stay at or under 31 characters.
	clusterName := "homestead-db-idempotent-test"
	exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	exec.Command("docker", "stack", "rm", clusterName).Run()
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
		removeClusterVolume(clusterName)
	})

	fakeStore := newFakeClusterStateStore()
	fakeSecrets := newFakeClusterSecretProvider()
	o := &ClusterOrchestrator{
		StateStore:        fakeStore,
		SecretProvider:    fakeSecrets,
		MaxRetries:        1,
		RetryBaseInterval: time.Second,
		HealthTimeout:     90 * time.Second,
	}

	cluster := manifest.DatabaseCluster{
		Name:    clusterName,
		Engine:  "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{Name: "myapp", Access: []manifest.AccessTier{{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}}}},
		},
	}

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("first ProvisionCluster() returned unexpected error: %v", err)
	}

	ownerKey, _ := GranteeCredentialKey(clusterName, "myapp", "myapp", "api")
	fakeSecrets.mu.Lock()
	firstPassword := fakeSecrets.secrets[ownerKey]
	fakeSecrets.mu.Unlock()

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("second ProvisionCluster() (redeploy, unchanged) returned unexpected error: %v", err)
	}

	fakeSecrets.mu.Lock()
	secondPassword := fakeSecrets.secrets[ownerKey]
	fakeSecrets.mu.Unlock()

	if firstPassword != secondPassword {
		t.Error("redeploying an unchanged cluster regenerated the owner's credential, want it unchanged")
	}
}

// TestClusterOrchestrator_ProvisionCluster_GranteeHasEffectivePrivilegesOnTargetDatabase
// asserts effective privileges (has_table_privilege on a table created in
// the actual target database), not just role/database existence in
// pg_roles/pg_database. The prior tests in this file could not have
// caught Finding C1 (grantee SQL landing in the wrong database) because
// they only checked existence, which silently succeeds even when
// GRANT/ALTER DEFAULT PRIVILEGES statements ran against the wrong
// database's public schema.
func TestClusterOrchestrator_ProvisionCluster_GranteeHasEffectivePrivilegesOnTargetDatabase(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := "homestead-db-priv-test"
	exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	exec.Command("docker", "stack", "rm", clusterName).Run()
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
		removeClusterVolume(clusterName)
	})

	fakeStore := newFakeClusterStateStore()
	fakeSecrets := newFakeClusterSecretProvider()
	o := &ClusterOrchestrator{
		StateStore:        fakeStore,
		SecretProvider:    fakeSecrets,
		MaxRetries:        1,
		RetryBaseInterval: time.Second,
		HealthTimeout:     90 * time.Second,
	}

	cluster := manifest.DatabaseCluster{
		Name:    clusterName,
		Engine:  "postgres",
		Version: "16",
		Databases: []manifest.Database{
			{
				Name: "myapp",
				Access: []manifest.AccessTier{
					{Tier: manifest.AccessTierOwner, Grants: []string{"myapp/api"}},
					{Tier: manifest.AccessTierReadOnly, Grants: []string{"analytics/reporting"}},
				},
			},
		},
	}

	if err := o.ProvisionCluster(context.Background(), "hash1", cluster); err != nil {
		t.Fatalf("ProvisionCluster() returned unexpected error: %v", err)
	}

	adminKey, _ := AdminCredentialKey(clusterName)
	fakeSecrets.mu.Lock()
	adminPassword := fakeSecrets.secrets[adminKey]
	fakeSecrets.mu.Unlock()

	containerID, err := FindClusterContainerID(context.Background(), clusterName)
	if err != nil {
		t.Fatalf("FindClusterContainerID() returned unexpected error: %v", err)
	}

	// Create the table AS the owner role (via SET ROLE, which a
	// superuser connection can always assume), not as the "postgres"
	// superuser used to run this SQL: ALTER DEFAULT PRIVILEGES FOR ROLE
	// only applies to objects subsequently created BY that specific
	// role, so this is exactly the scenario it exists to cover.
	ownerRole, err := OwnerRoleName("myapp")
	if err != nil {
		t.Fatalf("OwnerRoleName() returned unexpected error: %v", err)
	}
	createTableSQL := fmt.Sprintf("SET ROLE %s;\nCREATE TABLE t (id INT);\nRESET ROLE;\n", ownerRole)
	if _, err := RunAdminSQL(context.Background(), containerID, adminPassword, "myapp", createTableSQL); err != nil {
		t.Fatalf("creating test table: %v", err)
	}

	// The read-only grantee must have SELECT on that table, proving the
	// grant statements actually landed in "myapp", not "postgres".
	output, err := RunAdminSQL(context.Background(), containerID, adminPassword, "myapp", "SELECT has_table_privilege('myapp_analytics_reporting', 't', 'SELECT');")
	if err != nil {
		t.Fatalf("checking grantee privilege: %v", err)
	}
	if got := strings.TrimSpace(output); got != "t" {
		t.Errorf("has_table_privilege(myapp_analytics_reporting, t, SELECT) = %q, want \"t\" (grantee should have SELECT on the target database's table)", got)
	}
}
