package log

import (
	"context"
	"time"
)

// LogEntry is a single line of captured container log output.
type LogEntry struct {
	Timestamp time.Time
	Stream    string // "stdout" or "stderr"
	Message   string
}

// LogStore collects and stores container log output. Phase 3, not
// implemented in Phase 1; this interface is defined now so the package
// layout (Section 4.5) is stable, but nothing calls it yet.
type LogStore interface {
	// Write persists a batch of log entries captured from the given service.
	Write(ctx context.Context, serviceID string, entries []LogEntry) error
}
