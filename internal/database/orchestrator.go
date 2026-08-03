package database

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/outoforbitdev/homestead/internal/deployment"
	"github.com/outoforbitdev/homestead/internal/manifest"
	"github.com/outoforbitdev/homestead/internal/network"
	"github.com/outoforbitdev/homestead/internal/providers/secret"
	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// SecretsProjectRef is the fixed Infisical project every cluster
// credential (administrative and per-grantee) is written to
// (technical-design.md Section 12.2). Unlike a consumer's own
// secret_project, this is not configurable per manifest entry.
const SecretsProjectRef = "homestead-databases"

// ClusterOrchestrator runs the cluster provisioning sequence
// (technical-design.md Section 12.1). This milestone's scope excludes
// consumer network attachment (Section 12.3, Milestone 9), backups
// (Section 12.5-12.8), volume validation (Section 12.6), and removal
// (Section 12.4), those all come later.
type ClusterOrchestrator struct {
	StateStore        state.StateStore
	SecretProvider    secret.SecretProvider
	MaxRetries        int
	RetryBaseInterval time.Duration
	HealthTimeout     time.Duration
}

// ProvisionCluster runs the 7-step sequence for cluster: RecordDeployment,
// generate the container spec, docker stack deploy, wait for health,
// generate+store the admin credential, provision every logical database
// and its access tiers (reading only cluster's own manifest entry),
// UpdateDeployment+UpdateServiceState. Retries the whole sequence up to
// MaxRetries additional times with exponential backoff (RetryBaseInterval,
// 2x, 4x), identical in shape to deployment.Orchestrator.DeployStack.
func (o *ClusterOrchestrator) ProvisionCluster(ctx context.Context, manifestHash string, cluster manifest.DatabaseCluster) error {
	if err := ValidateIdentifierComponent(cluster.Name); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	deploymentID, err := o.StateStore.RecordDeployment(ctx, state.Deployment{
		StackName:    cluster.Name,
		ServiceName:  cluster.Name,
		ManifestHash: manifestHash,
		Image:        "postgres:16",
		Status:       state.DeploymentStatusPending,
		StartedAt:    time.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("cluster %s: recording deployment: %w", cluster.Name, err)
	}

	var lastErr error
	attempt := 0
	for ; attempt <= o.MaxRetries; attempt++ {
		if attempt > 0 {
			wait := o.RetryBaseInterval * time.Duration(uint(1)<<(uint(attempt)-1))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				o.updateFailed(ctx, deploymentID, ctx.Err())
				return ctx.Err()
			}
		}

		if updErr := o.StateStore.UpdateDeployment(ctx, deploymentID, state.DeploymentStatusRunning, nil); updErr != nil {
			o.recordEvent(ctx, deploymentID, "update_deployment_failed", updErr.Error())
		}

		lastErr = o.attemptProvision(ctx, cluster)
		if lastErr == nil {
			completedAt := time.Now().UTC()
			if err := o.StateStore.UpdateDeployment(ctx, deploymentID, state.DeploymentStatusSucceeded, &state.DeploymentOutcome{
				RetryCount:  attempt,
				CompletedAt: completedAt,
			}); err != nil {
				o.recordEvent(ctx, deploymentID, "update_deployment_failed", err.Error())
			}
			if err := o.StateStore.UpdateServiceState(ctx, state.ServiceState{
				StackName:      cluster.Name,
				ServiceName:    cluster.Name,
				CurrentImage:   "postgres:16",
				Status:         state.ServiceStateStatusRunning,
				LastDeployedAt: &completedAt,
			}); err != nil {
				o.recordEvent(ctx, deploymentID, "update_service_state_failed", err.Error())
			}
			o.recordEvent(ctx, deploymentID, "cluster_provisioned", fmt.Sprintf("cluster %s provisioned successfully after %d retr(y/ies)", cluster.Name, attempt))
			return nil
		}

		o.recordEvent(ctx, deploymentID, "cluster_provision_attempt_failed", fmt.Sprintf("attempt %d: %v", attempt+1, lastErr))
	}

	o.updateFailed(ctx, deploymentID, lastErr)
	return lastErr
}

func (o *ClusterOrchestrator) updateFailed(ctx context.Context, deploymentID string, cause error) {
	if err := o.StateStore.UpdateDeployment(ctx, deploymentID, state.DeploymentStatusFailed, &state.DeploymentOutcome{
		CompletedAt: time.Now().UTC(),
		Error:       cause.Error(),
	}); err != nil {
		o.recordEvent(ctx, deploymentID, "update_deployment_failed", err.Error())
	}
}

// attemptProvision runs one attempt of steps 2-6 of the sequence: deploy
// the cluster container, wait for health, generate/store the admin
// credential (idempotent: reuses an existing one if already stored), and
// provision every logical database and access tier (idempotent: skips
// any role/database that already exists in Postgres).
func (o *ClusterOrchestrator) attemptProvision(ctx context.Context, cluster manifest.DatabaseCluster) error {
	if err := network.EnsureNetwork(ctx, ClusterNetworkName(cluster.Name)); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	adminKey, err := AdminCredentialKey(cluster.Name)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	adminPassword, err := o.existingOrNewPassword(ctx, adminKey)
	if err != nil {
		return fmt.Errorf("cluster %s: resolving admin credential: %w", cluster.Name, err)
	}

	composeYAML := ComposeYAML(cluster.Name)
	composePath, cleanup, err := writeTempCompose(composeYAML)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}
	defer cleanup()

	if err := deployment.StackDeploy(ctx, cluster.Name, composePath, deploySubprocessEnvWithPassword(adminPassword)); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}
	if err := deployment.WaitForHealthy(ctx, cluster.Name, []string{cluster.Name}, o.HealthTimeout); err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	if err := o.SecretProvider.SetSecret(ctx, SecretsProjectRef, adminKey, adminPassword); err != nil {
		return fmt.Errorf("cluster %s: storing admin credential: %w", cluster.Name, err)
	}

	containerID, err := FindClusterContainerID(ctx, cluster.Name)
	if err != nil {
		return fmt.Errorf("cluster %s: %w", cluster.Name, err)
	}

	for _, db := range cluster.Databases {
		if err := o.provisionDatabase(ctx, containerID, adminPassword, cluster.Name, db); err != nil {
			return fmt.Errorf("cluster %s: database %s: %w", cluster.Name, db.Name, err)
		}
	}
	return nil
}

// provisionDatabase provisions one logical database and every access
// tier's grantees, checking Postgres itself (not Infisical) as the
// source of truth for idempotency: a role that already exists is never
// recreated and its stored credential is never touched, so a redeploy
// never regenerates a password (this milestone's acceptance criteria).
func (o *ClusterOrchestrator) provisionDatabase(ctx context.Context, containerID, adminPassword, clusterName string, db manifest.Database) error {
	if err := ValidateIdentifierComponent(db.Name); err != nil {
		return err
	}

	dbExists, err := o.existsInPostgres(ctx, containerID, adminPassword, DatabaseExistsSQL(db.Name))
	if err != nil {
		return err
	}

	var ownerRole string
	for _, tier := range db.Access {
		if tier.Tier != manifest.AccessTierOwner {
			continue
		}
		if len(tier.Grants) != 1 {
			return fmt.Errorf("database %s: owner tier must have exactly one grant, found %d (should have been caught by manifest validation)", db.Name, len(tier.Grants))
		}
		stack, service, ok := splitGrant(tier.Grants[0])
		if !ok {
			return fmt.Errorf("database %s: owner grant %q is not in \"stack/service\" form", db.Name, tier.Grants[0])
		}
		role, err := OwnerRoleName(db.Name)
		if err != nil {
			return err
		}
		ownerRole = role
		if !dbExists {
			password, err := GeneratePassword()
			if err != nil {
				return err
			}
			if _, err := RunAdminSQL(ctx, containerID, adminPassword, "postgres", CreateOwnerSQL(db.Name, role, password)); err != nil {
				return fmt.Errorf("creating owner role/database: %w", err)
			}
			key, err := GranteeCredentialKey(clusterName, db.Name, stack, service)
			if err != nil {
				return err
			}
			if err := o.SecretProvider.SetSecret(ctx, SecretsProjectRef, key, password); err != nil {
				return fmt.Errorf("storing owner credential: %w", err)
			}
		}
	}

	for _, tier := range db.Access {
		if tier.Tier == manifest.AccessTierOwner {
			continue
		}
		for _, grant := range tier.Grants {
			stack, service, ok := splitGrant(grant)
			if !ok {
				return fmt.Errorf("database %s: grant %q is not in \"stack/service\" form", db.Name, grant)
			}
			role, err := GranteeRoleName(db.Name, stack, service)
			if err != nil {
				return err
			}
			exists, err := o.existsInPostgres(ctx, containerID, adminPassword, RoleExistsSQL(role))
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			password, err := GeneratePassword()
			if err != nil {
				return err
			}
			sql, err := CreateGranteeSQL(tier.Tier, db.Name, role, ownerRole, password)
			if err != nil {
				return err
			}
			if _, err := RunAdminSQL(ctx, containerID, adminPassword, db.Name, sql); err != nil {
				return fmt.Errorf("creating grantee role %s: %w", role, err)
			}
			key, err := GranteeCredentialKey(clusterName, db.Name, stack, service)
			if err != nil {
				return err
			}
			if err := o.SecretProvider.SetSecret(ctx, SecretsProjectRef, key, password); err != nil {
				return fmt.Errorf("storing grantee credential for %s: %w", role, err)
			}
		}
	}
	return nil
}

// existsInPostgres runs an existence-check query (RoleExistsSQL or
// DatabaseExistsSQL) and reports whether it returned a non-empty result.
// Always connects to the "postgres" maintenance database: pg_roles and
// pg_database are shared catalogs visible regardless of which database
// the connection is attached to, so existence checks never need (and
// must never require) a target logical database to already exist.
func (o *ClusterOrchestrator) existsInPostgres(ctx context.Context, containerID, adminPassword, query string) (bool, error) {
	output, err := RunAdminSQL(ctx, containerID, adminPassword, "postgres", query)
	if err != nil {
		return false, err
	}
	return len(trimSpace(output)) > 0, nil
}

// existingOrNewPassword returns the cluster's already-stored admin
// password if one exists in Infisical, or a freshly generated one if
// not. Postgres itself is the source of truth for whether roles exist,
// but the admin credential is generated once, before the container even
// exists, so Infisical is necessarily the source of truth for it
// specifically (there is no container to query yet on first
// provisioning).
func (o *ClusterOrchestrator) existingOrNewPassword(ctx context.Context, key string) (string, error) {
	existing, err := o.SecretProvider.GetSecrets(ctx, SecretsProjectRef, []string{key})
	if err == nil {
		if v, ok := existing[key]; ok {
			return v, nil
		}
	}
	return GeneratePassword()
}

func (o *ClusterOrchestrator) recordEvent(ctx context.Context, deploymentID, eventType, message string) {
	_ = o.StateStore.RecordEvent(ctx, deploymentID, state.PipelineEvent{
		EventType:  eventType,
		Message:    message,
		OccurredAt: time.Now().UTC(),
	})
}

// deploySubprocessEnvWithPassword builds the minimal subprocess
// environment for deploying the cluster container: PATH/HOME plus
// POSTGRES_PASSWORD (interpolated into ComposeYAML's ${POSTGRES_PASSWORD}
// reference), never the agent's own bootstrap credentials, matching
// deployment.Orchestrator's deploySubprocessEnv pattern.
func deploySubprocessEnvWithPassword(password string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"POSTGRES_PASSWORD=" + password,
	}
}

// writeTempCompose writes composeYAML to a fresh temp file, returning
// its path and a cleanup function to remove it.
func writeTempCompose(composeYAML string) (string, func(), error) {
	f, err := os.CreateTemp("", "homestead-cluster-compose-*.yml")
	if err != nil {
		return "", func() {}, fmt.Errorf("creating temp compose file: %w", err)
	}
	if _, err := f.WriteString(composeYAML); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", func() {}, fmt.Errorf("writing temp compose file: %w", err)
	}
	f.Close()
	return f.Name(), func() { os.Remove(f.Name()) }, nil
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\n' || s[start] == '\t' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\n' || s[end-1] == '\t' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

// splitGrant splits a "<stack>/<service>" grant reference into its two
// parts, reporting ok=false if it isn't in that form. Duplicated from
// internal/manifest (unexported there) rather than importing a private
// helper across package boundaries.
func splitGrant(grant string) (stack, service string, ok bool) {
	idx := -1
	for i, r := range grant {
		if r == '/' {
			idx = i
			break
		}
	}
	if idx <= 0 || idx == len(grant)-1 {
		return "", "", false
	}
	return grant[:idx], grant[idx+1:], true
}
