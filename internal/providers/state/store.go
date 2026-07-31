package state

import "context"

// StateStore persists deployment events and pipeline state.
type StateStore interface {
	// RecordDeployment creates a new deployment record and returns its
	// generated ID for use in subsequent UpdateDeployment and RecordEvent calls.
	RecordDeployment(ctx context.Context, d Deployment) (id string, err error)

	// UpdateDeployment sets the deployment's status and, once known, its
	// outcome, for a deployment previously created by RecordDeployment.
	UpdateDeployment(ctx context.Context, id string, status DeploymentStatus, outcome *DeploymentOutcome) error

	// RecordEvent records a pipeline event, optionally associated with a
	// deployment. Pass an empty string for deploymentID to record an event
	// with no associated deployment (for example, a manifest-level
	// validation failure detected before any deployment sequence begins).
	RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error

	// RecordBackup records the outcome of a backup job.
	RecordBackup(ctx context.Context, b BackupRecord) error

	// UpdateServiceState records the current live state of a deployed service.
	UpdateServiceState(ctx context.Context, s ServiceState) error
}
