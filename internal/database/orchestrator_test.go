package database

import (
	"context"
	"os/exec"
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

func TestClusterOrchestrator_ProvisionCluster_CreatesDatabaseAndRoles(t *testing.T) {
	skipUnlessSwarmActive(t)

	clusterName := "homestead-db-orch-test"
	exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
	exec.Command("docker", "stack", "rm", clusterName).Run()
	t.Cleanup(func() {
		exec.Command("docker", "stack", "rm", clusterName).Run()
		exec.Command("docker", "network", "rm", ClusterNetworkName(clusterName)).Run()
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
	output, err := RunAdminSQL(context.Background(), containerID, adminPassword, DatabaseExistsSQL("myapp"))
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
