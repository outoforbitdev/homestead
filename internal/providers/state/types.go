package state

import "time"

// DeploymentStatus mirrors the deployments.status column (Section 8.2).
type DeploymentStatus string

const (
	DeploymentStatusPending   DeploymentStatus = "pending"
	DeploymentStatusRunning   DeploymentStatus = "running"
	DeploymentStatusSucceeded DeploymentStatus = "succeeded"
	DeploymentStatusFailed    DeploymentStatus = "failed"
)

// Deployment tracks a single deployment attempt for a service.
type Deployment struct {
	StackName    string
	ServiceName  string
	ManifestHash string
	Image        string
	Status       DeploymentStatus
	RetryCount   int
	StartedAt    time.Time
	CompletedAt  *time.Time
}

// DeploymentOutcome is passed to UpdateDeployment when a deployment finishes.
type DeploymentOutcome struct {
	RetryCount  int
	CompletedAt time.Time
	Error       string
}

// PipelineEvent is a single event within a deployment (e.g. "fetching secrets").
type PipelineEvent struct {
	EventType  string
	Message    string
	Metadata   map[string]interface{}
	OccurredAt time.Time
}

// ServiceStateStatus mirrors the service_state.status column (Section 8.2).
type ServiceStateStatus string

const (
	ServiceStateStatusRunning  ServiceStateStatus = "running"
	ServiceStateStatusDegraded ServiceStateStatus = "degraded"
	ServiceStateStatusStopped  ServiceStateStatus = "stopped"
)

// ServiceState records the current live state of a deployed service.
type ServiceState struct {
	StackName      string
	ServiceName    string
	CurrentImage   string
	Status         ServiceStateStatus
	LastDeployedAt *time.Time
}

// BackupType mirrors the backup_records.backup_type column (Section 8.2).
type BackupType string

const (
	BackupTypeScheduled BackupType = "scheduled"
	BackupTypePreDeploy BackupType = "pre-deploy"
)

// BackupStatus mirrors the backup_records.status column (Section 8.2).
type BackupStatus string

const (
	BackupStatusSucceeded BackupStatus = "succeeded"
	BackupStatusFailed    BackupStatus = "failed"
)

// BackupRecord records a backup job outcome. Always keyed by cluster name,
// backups operate at cluster granularity (Section 12.5), never per logical
// database or app-stack.
type BackupRecord struct {
	ClusterName  string
	BackupType   BackupType
	Status       BackupStatus
	Destination  string
	SizeBytes    *int64
	ErrorMessage string
	StartedAt    time.Time
	CompletedAt  *time.Time
}
