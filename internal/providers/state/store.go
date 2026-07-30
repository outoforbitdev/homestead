package state

import "context"

// StateStore persists deployment events and pipeline state.
type StateStore interface {
	RecordDeployment(ctx context.Context, d Deployment) (id string, err error)
	UpdateDeployment(ctx context.Context, id string, status DeploymentStatus, outcome *DeploymentOutcome) error
	RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error
	RecordBackup(ctx context.Context, b BackupRecord) error
	UpdateServiceState(ctx context.Context, s ServiceState) error
}
