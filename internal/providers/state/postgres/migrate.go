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
//
// url.Parse does not reject many malformed or non-URL-style inputs, such
// as a libpq keyword/value DSN (e.g. "host=... password=..."), so a
// scheme check is required to catch those rather than silently producing
// a garbage pgx5:// URL. The url.Parse error itself is deliberately not
// wrapped with %w: a *url.Error's message embeds the original DSN
// (including any password it contains), and that message could otherwise
// reach a fatal log line. The scheme-mismatch error is safe to include
// since it names only the scheme, not the full DSN.
func toPgx5URL(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", errors.New("parsing DSN")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return "", fmt.Errorf("POSTGRES_DSN must be a postgres:// URL, got scheme %q", u.Scheme)
	}
	u.Scheme = "pgx5"
	return u.String(), nil
}
