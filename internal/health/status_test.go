package health

import (
	"sync"
	"testing"
	"time"
)

func TestStatus_InitialStateIsUnreachable(t *testing.T) {
	s := NewStatus()
	cp := s.ConfigProvider()
	if cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = true before any poll, want false")
	}
	if cp.LastPollAt != nil {
		t.Errorf("ConfigProvider().LastPollAt = %v before any poll, want nil", cp.LastPollAt)
	}
}

func TestStatus_RecordConfigProviderPoll_Reachable(t *testing.T) {
	s := NewStatus()
	before := time.Now().UTC()

	s.RecordConfigProviderPoll(true, "abc123")

	cp := s.ConfigProvider()
	if !cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = false, want true")
	}
	if cp.LastManifestHash != "abc123" {
		t.Errorf("ConfigProvider().LastManifestHash = %q, want %q", cp.LastManifestHash, "abc123")
	}
	if cp.LastPollAt == nil || cp.LastPollAt.Before(before) {
		t.Errorf("ConfigProvider().LastPollAt = %v, want a timestamp at or after %v", cp.LastPollAt, before)
	}
}

func TestStatus_RecordConfigProviderPoll_Unreachable(t *testing.T) {
	s := NewStatus()

	s.RecordConfigProviderPoll(false, "")

	cp := s.ConfigProvider()
	if cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = true, want false")
	}
}

func TestStatus_RecordConfigProviderPoll_LatestWins(t *testing.T) {
	s := NewStatus()

	s.RecordConfigProviderPoll(true, "first")
	s.RecordConfigProviderPoll(false, "first")

	cp := s.ConfigProvider()
	if cp.Reachable {
		t.Errorf("ConfigProvider().Reachable = true after a later unreachable record, want false")
	}
}

func TestStatus_RecordConfigProviderPoll_UnreachablePreservesLastPollAt(t *testing.T) {
	s := NewStatus()

	s.RecordConfigProviderPoll(true, "abc123")
	firstPollAt := s.ConfigProvider().LastPollAt
	if firstPollAt == nil {
		t.Fatal("ConfigProvider().LastPollAt = nil after a reachable poll, want a timestamp")
	}

	s.RecordConfigProviderPoll(false, "")

	cp := s.ConfigProvider()
	if cp.LastPollAt == nil {
		t.Fatal("ConfigProvider().LastPollAt = nil after an unreachable poll, want the last successful poll's timestamp preserved")
	}
	if !cp.LastPollAt.Equal(*firstPollAt) {
		t.Errorf("ConfigProvider().LastPollAt = %v after an unreachable poll, want it unchanged from the last successful poll %v", cp.LastPollAt, firstPollAt)
	}
}

func TestStatus_ConcurrentAccess(t *testing.T) {
	s := NewStatus()
	var wg sync.WaitGroup

	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			s.RecordConfigProviderPoll(n%2 == 0, "hash")
		}(i)
		go func() {
			defer wg.Done()
			_ = s.ConfigProvider()
		}()
	}

	wg.Wait()
}
