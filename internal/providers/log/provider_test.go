// internal/providers/log/provider_test.go
package log

import (
	"context"
	"testing"
	"time"
)

// fakeLogStore exists only to confirm LogStore's method set is satisfiable
// as declared.
type fakeLogStore struct {
	written map[string][]LogEntry
}

func (f *fakeLogStore) Write(ctx context.Context, serviceID string, entries []LogEntry) error {
	if f.written == nil {
		f.written = make(map[string][]LogEntry)
	}
	f.written[serviceID] = append(f.written[serviceID], entries...)
	return nil
}

var _ LogStore = (*fakeLogStore)(nil)

func TestFakeLogStore_Write(t *testing.T) {
	var s LogStore = &fakeLogStore{}
	entry := LogEntry{Timestamp: time.Now(), Stream: "stdout", Message: "hello"}

	if err := s.Write(context.Background(), "api", []LogEntry{entry}); err != nil {
		t.Fatalf("Write() returned unexpected error: %v", err)
	}
}
