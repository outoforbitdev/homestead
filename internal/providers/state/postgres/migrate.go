package postgres

import (
	"embed"
	"errors"
	"fmt"
	"net/url"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// RunMigrations applies all pending schema migrations (technical-design.md
// Section 8.2) to the database at dsn, using golang-migrate. It is safe to
// call on every agent startup: already-applied migrations are skipped, and
// migrations already at the latest version return no error.
func RunMigrations(dsn string) error {
	sourceDriver, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("loading embedded migrations: %w", err)
	}

	migrateDSN, err := toPgx5URL(dsn)
	if err != nil {
		return fmt.Errorf("preparing migration DSN: %w", err)
	}

	m, err := migrate.NewWithSourceInstance("iofs", sourceDriver, migrateDSN)
	if err != nil {
		return fmt.Errorf("initializing migrator: %w", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("applying migrations: %w", err)
	}

	return nil
}

// toPgx5URL rewrites dsn's scheme to "pgx5", the scheme the golang-migrate
// pgx/v5 database driver registers itself under.
func toPgx5URL(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parsing DSN: %w", err)
	}
	u.Scheme = "pgx5"
	return u.String(), nil
}
