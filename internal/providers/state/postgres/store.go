package postgres

import (
	"context"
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

// RecordDeployment implements state.StateStore.RecordDeployment.
func (s *Store) RecordDeployment(ctx context.Context, d state.Deployment) (string, error) {
	const query = `
		INSERT INTO deployments (stack_name, service_name, manifest_hash, image, status, retry_count)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`
	var id string
	err := s.pool.QueryRow(ctx, query, d.StackName, d.ServiceName, d.ManifestHash, d.Image, d.Status, d.RetryCount).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("recording deployment: %w", err)
	}
	return id, nil
}

// UpdateDeployment implements state.StateStore.UpdateDeployment. A nil
// outcome updates only status, leaving retry_count and completed_at
// unchanged.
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
