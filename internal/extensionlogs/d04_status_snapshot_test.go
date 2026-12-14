package extensionlogs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newD04Fixture(t *testing.T) *Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return New(dir)
}

func TestD04SnapshotOverwritesAndUsesReceiptPseudonymWithoutTouchingLegacy(t *testing.T) {
	s := newD04Fixture(t)
	now := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	const owner int32 = 191
	const actualDevice = "real-fixture-device-do-not-serialize"
	legacy := ClientStatusReport{QueuedBatches: 22}
	if err := s.AppendClientStatusReport(owner, actualDevice, legacy); err != nil {
		t.Fatal(err)
	}
	if accepted, err := s.SaveD04StatusSnapshot(owner, actualDevice, ClientStatusReport{QueuedBatches: 6}); !accepted || err != nil {
		t.Fatalf("first snapshot: accepted=%v err=%v", accepted, err)
	}
	now = now.Add(time.Hour)
	latest := ClientStatusReport{QueuedBatches: 2, LastError: "network.timeout"}
	if accepted, err := s.SaveD04StatusSnapshot(owner, actualDevice, latest); !accepted || err != nil {
		t.Fatalf("overwrite: accepted=%v err=%v", accepted, err)
	}
	alias := maskedDiagnosticID(receiptKey("device", actualDevice))
	rows, err := s.D04StatusSnapshots(owner)
	if err != nil || len(rows) != 1 || rows[alias] != latest {
		t.Fatalf("latest-only read: %+v %v", rows, err)
	}
	other, err := s.D04StatusSnapshots(owner + 1)
	if err != nil || len(other) != 0 {
		t.Fatalf("other owner status: %+v %v", other, err)
	}
	items, err := os.ReadDir(filepath.Join(s.dir, d04StatusFolder))
	if err != nil || len(items) != 1 {
		t.Fatalf("expected exactly one snapshot file, got %d (%v)", len(items), err)
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, d04StatusFolder, items[0].Name()))
	if err != nil || strings.Contains(string(raw), actualDevice) || strings.Contains(items[0].Name(), actualDevice) {
		t.Fatalf("raw device in snapshot: %v", err)
	}
	var wire map[string]json.RawMessage
	if err = json.Unmarshal(raw, &wire); err != nil || len(wire) != 3 || wire["received_at"] == nil ||
		string(wire["queued_batches"]) != "2" || string(wire["last_error"]) != `"network.timeout"` {
		t.Fatalf("not an allowlisted persisted snapshot: %s %v", raw, err)
	}
	legacyRows, err := s.ClientStatusReports(owner)
	if err != nil || legacyRows[actualDevice] != legacy {
		t.Fatalf("legacy snapshot changed: %+v %v", legacyRows, err)
	}
}

func TestD04SnapshotIdleExpiryAndRestartCleanup(t *testing.T) {
	s := newD04Fixture(t)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	start := now
	if accepted, err := s.SaveD04StatusSnapshot(197, "idle-device", ClientStatusReport{QueuedBatches: 3}); !accepted || err != nil {
		t.Fatalf("seed: %v %v", accepted, err)
	}
	sibling := start.Add(5 * time.Hour)
	now = sibling
	if accepted, err := s.SaveD04StatusSnapshot(197, "later-device", ClientStatusReport{QueuedBatches: 1}); !accepted || err != nil {
		t.Fatalf("seed sibling: %v %v", accepted, err)
	}
	now = start.Add(24*time.Hour - time.Nanosecond)
	next, err := s.sweepD04StatusSnapshots()
	if err != nil || !next.Equal(start.Add(24*time.Hour)) {
		t.Fatalf("cleanup wakeup deadline=%v err=%v", next, err)
	}
	now = start.Add(24 * time.Hour)
	if err = s.Sweep(); err != nil {
		t.Fatal(err)
	}
	items, err := os.ReadDir(filepath.Join(s.dir, d04StatusFolder))
	if err != nil || len(items) != 1 {
		t.Fatalf("first file not physically deleted at boundary: files=%d err=%v", len(items), err)
	}
	status, err := s.D04StatusSnapshots(197)
	if err != nil || len(status) != 1 || status[maskedDiagnosticID(receiptKey("device", "later-device"))].QueuedBatches != 1 {
		t.Fatalf("sibling read after first expiry: %+v %v", status, err)
	}
	// Restart long after the remaining expiry, no writes or admin reads.
	reopened := New(s.dir)
	reopened.now = func() time.Time { return sibling.Add(25 * time.Hour) }
	setStatusPolicy(t, reopened, Policy{Enabled: false, RetentionDays: 7, MaxSize: 10})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fault := make(chan error, 2)
	reopened.RunCleanup(ctx, func(err error) {
		select {
		case fault <- err:
		default:
		}
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		select {
		case e := <-fault:
			t.Fatal(e)
		default:
		}
		items, err = os.ReadDir(filepath.Join(s.dir, d04StatusFolder))
		if err == nil && len(items) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cleanup runner did not remove expired snapshot without reads/writes: files=%d err=%v", len(items), err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestD04SnapshotValidationAndDisabledPolicyNeverPersist(t *testing.T) {
	s := newD04Fixture(t)
	for _, r := range []ClientStatusReport{
		{QueuedBatches: -1}, {QueuedBatches: 65}, {QueuedBatches: 1, LastError: "error text"},
		{QueuedBatches: 0, LastError: "network.timeout"},
	} {
		if accepted, err := s.SaveD04StatusSnapshot(198, "fixture-bad", r); accepted || !errors.Is(err, ErrClientStatusReport) {
			t.Fatalf("invalid status silently accepted: %+v %v %v", r, accepted, err)
		}
	}
	if accepted, err := s.SaveD04StatusSnapshot(198, "../fixture", ClientStatusReport{QueuedBatches: 1}); accepted || !errors.Is(err, ErrClientStatusReport) {
		t.Fatalf("invalid device accepted: %v %v", accepted, err)
	}
	setStatusPolicy(t, s, Policy{Enabled: false, RetentionDays: 7, MaxSize: 10})
	if accepted, err := s.SaveD04StatusSnapshot(198, "fixture", ClientStatusReport{QueuedBatches: 0}); accepted || err != nil {
		t.Fatalf("disabled report: accepted=%v err=%v", accepted, err)
	}
	if _, err := os.Stat(filepath.Join(s.dir, d04StatusFolder)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled/invalid requests created a status directory: %v", err)
	}
}

func TestD04SnapshotLiveTimerExpiresWithoutNewWrites(t *testing.T) {
	s := newD04Fixture(t)
	s.now = func() time.Time { return time.Now().Add(-24*time.Hour + 200*time.Millisecond) }
	if accepted, err := s.SaveD04StatusSnapshot(200, "timer-device", ClientStatusReport{QueuedBatches: 1}); !accepted || err != nil {
		t.Fatalf("seed: %v %v", accepted, err)
	}
	s.now = time.Now
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fault := make(chan error, 2)
	s.RunCleanup(ctx, func(err error) {
		select {
		case fault <- err:
		default:
		}
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case e := <-fault:
			t.Fatal(e)
		default:
		}
		items, err := os.ReadDir(filepath.Join(s.dir, d04StatusFolder))
		if err == nil && len(items) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("live cleanup did not schedule the expiry deadline without new writes")
}
