package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/outoforbitdev/homestead/internal/providers/state"
)

// Store implements state.StateStore (internal/providers/state) against a
// PostgreSQL database, using a connection pool. Per technical-design.md
// Section 11.5's "state store writes" note, writes from concurrent
// goroutines are serialized at the database level; no additional
// application-level lock is needed. Each operation is its own short
// transaction (implicit, one statement per call).
type Store struct {
	pool *pgxpool.Pool
}

// NewStore constructs a Store backed by pool. The caller owns the pool's
// lifecycle (creation and Close).
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// RecordDeployment implements state.StateStore.RecordDeployment. If
// d.StartedAt is the zero time.Time, the column default (now()) is used
// instead of persisting the zero value.
func (s *Store) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	var startedAt *time.Time
	if !d.StartedAt.IsZero() {
		startedAt = &d.StartedAt
	}

	const query = `
		INSERT INTO deployments (stack_name, service_name, manifest_hash, image, status, retry_count, started_at)
		VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7, now()))
		RETURNING id
	`
	var id string
	err := s.pool.QueryRow(ctx, query, d.StackName, d.ServiceName, d.ManifestHash, d.Image, d.Status, d.RetryCount, startedAt).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("recording deployment: %w", err)
	}
	return id, nil
}

// UpdateDeployment implements state.StateStore.UpdateDeployment. A nil
// outcome updates only status, leaving retry_count and completed_at
// unchanged.
//
// Note: outcome.Error is not currently persisted to the deployments row;
// there is no column for it, and adding one is out of scope for this fix.
func (s *Store) UpdateDeployment(ctx context.Context, id string, status state.DeploymentStatus, outcome *state.DeploymentOutcome) error {
	var (
		retryCount  *int
		completedAt *time.Time
	)
	if outcome != nil {
		retryCount = &outcome.RetryCount
		completedAt = &outcome.CompletedAt
	}

	const query = `
		UPDATE deployments
		SET status = $2, retry_count = COALESCE($3, retry_count), completed_at = COALESCE($4, completed_at)
		WHERE id = $1
	`
	tag, err := s.pool.Exec(ctx, query, id, status, retryCount, completedAt)
	if err != nil {
		return fmt.Errorf("updating deployment %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("updating deployment %s: no such deployment", id)
	}
	return nil
}

// RecordEvent implements state.StateStore.RecordEvent. An empty
// deploymentID records the event with no associated deployment (NULL in
// pipeline_events.deployment_id).
func (s *Store) RecordEvent(ctx context.Context, deploymentID string, event state.PipelineEvent) error {
	var metadataJSON []byte
	if event.Metadata != nil {
		var err error
		metadataJSON, err = json.Marshal(event.Metadata)
		if err != nil {
			return fmt.Errorf("marshaling event metadata: %w", err)
		}
	}

	var depID *string
	if deploymentID != "" {
		depID = &deploymentID
	}

	var occurredAt *time.Time
	if !event.OccurredAt.IsZero() {
		occurredAt = &event.OccurredAt
	}

	const query = `
		INSERT INTO pipeline_events (deployment_id, event_type, message, metadata, occurred_at)
		VALUES ($1, $2, $3, $4, COALESCE($5, now()))
	`
	if _, err := s.pool.Exec(ctx, query, depID, event.EventType, event.Message, metadataJSON, occurredAt); err != nil {
		return fmt.Errorf("recording pipeline event: %w", err)
	}
	return nil
}

// RecordBackup implements state.StateStore.RecordBackup.
func (s *Store) RecordBackup(ctx context.Context, b state.BackupRecord) error {
	var errMsg *string
	if b.ErrorMessage != "" {
		errMsg = &b.ErrorMessage
	}

	const query = `
		INSERT INTO backup_records (cluster_name, backup_type, status, destination, size_bytes, error_message, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`
	if _, err := s.pool.Exec(ctx, query, b.ClusterName, b.BackupType, b.Status, b.Destination, b.SizeBytes, errMsg, b.CompletedAt); err != nil {
		return fmt.Errorf("recording backup: %w", err)
	}
	return nil
}

// UpdateServiceState implements state.StateStore.UpdateServiceState,
// inserting a new row or updating the existing one for the same
// stack/service (service_state's primary key).
func (s *Store) UpdateServiceState(ctx context.Context, svc state.ServiceState) error {
	const query = `
		INSERT INTO service_state (stack_name, service_name, current_image, status, last_deployed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (stack_name, service_name)
		DO UPDATE SET current_image = EXCLUDED.current_image, status = EXCLUDED.status, last_deployed_at = EXCLUDED.last_deployed_at
	`
	if _, err := s.pool.Exec(ctx, query, svc.StackName, svc.ServiceName, svc.CurrentImage, svc.Status, svc.LastDeployedAt); err != nil {
		return fmt.Errorf("updating service state: %w", err)
	}
	return nil
}
