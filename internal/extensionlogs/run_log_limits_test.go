package extensionlogs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunLogLimitsUseManagedFileLedger(t *testing.T) {
	store := New(newPrivateStoreDir(t))
	now := time.Date(2026, 12, 25, 9, 15, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	legacyOwnedRecord(t, store, 12, receiptFixtureMeta(), "sync.success", now)
	if store.total <= 0 {
		t.Fatal("missing legacy log bytes")
	}
	for _, tc := range []struct {
		unit  string
		scale int64
	}{{"KB", 1000}, {"MB", 1000000}, {"GB", 1000000000}, {"", 1000000000}, {"TB", 1000000000000}} {
		limits, err := store.RunLogLimits(Policy{RetentionDays: 7, MaxSize: 2, MaxUnit: tc.unit})
		if err != nil || !limits.Limited || limits.RemainingBytes != tc.scale*2-store.total || !limits.Cutoff.Equal(now.Add(-7*24*time.Hour)) {
			t.Fatalf("%q: limits=%v legacy=%d err=%v", tc.unit, limits, store.total, err)
		}
	}
	unlimited, err := store.RunLogLimits(Policy{})
	if err != nil || unlimited.Limited || !unlimited.Cutoff.IsZero() {
		t.Fatalf("zero limits=%v err=%v", unlimited, err)
	}
	if _, err := store.RunLogLimits(Policy{MaxSize: math.MaxInt64, MaxUnit: "TB"}); err != ErrPolicy {
		t.Fatalf("accepted overflowing budget: %v", err)
	}
}

func TestRunLogCleanupAfterSweepReleasesStoreLock(t *testing.T) {
	store := New(newPrivateStoreDir(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	store.RunCleanup(ctx, func(err error) { t.Errorf("cleanup failed: %v", err) }, func(ctx context.Context) error {
		_, err := store.Policy()
		cancel()
		done <- err
		return nil
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run-log cleanup waited for the store lock")
	}
}

func TestRunLogBudgetRequiresUnambiguousCapacityError(t *testing.T) {
	full := fmt.Errorf("budget: %w", ErrReceiptCapacity)
	if !IsReceiptCapacityOnly(full) || !IsReceiptCapacityOnly(errors.Join(full, ErrReceiptCapacity)) {
		t.Fatal("a protected journal must still consume the SQL budget")
	}
	for _, err := range []error{nil, ErrReceiptPath, errors.Join(full, ErrReceiptPath), fmt.Errorf("sweep: %w", errors.Join(ErrLegacyRecord, full))} {
		if IsReceiptCapacityOnly(err) {
			t.Fatalf("not a reliable budget: %v", err)
		}
	}
}

func TestRunLogCleanupRequiresHealthyStorage(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("protected-capacity-%t", full), func(t *testing.T) {
			store := New(newPrivateStoreDir(t))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			policy := Policy{Enabled: true, MaxSize: 1, MaxUnit: "KB"}
			if full {
				if _, err := store.AppendReceipt(ctx, 12, receiptFixtureMeta(), receiptFixtureBatch(31, receiptFixtureEvent(1, fixtureTime))); err != nil {
					t.Fatal(err)
				}
				if err := store.SetPolicy(policy); !IsReceiptCapacityOnly(err) {
					t.Fatalf("expected protected capacity: %v", err)
				}
			} else {
				if err := store.SetPolicy(policy); err != nil {
					t.Fatal(err)
				}
				path, err := store.receiptJournal(policy).path(true)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(strings.Repeat("x", 4096)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var called atomic.Bool
			reports := make(chan error, 1)
			store.RunCleanup(ctx, func(err error) { cancel(); reports <- err }, func(context.Context) error { called.Store(true); return nil })
			select {
			case err := <-reports:
				if called.Load() != full || IsReceiptCapacityOnly(err) != full {
					t.Fatalf("SQL cleanup=%t, full=%t, err=%v", called.Load(), full, err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("missing cleanup report")
			}
		})
	}
}

func TestRunLogLimitsProbeIsReadOnly(t *testing.T) {
	policy := Policy{Enabled: true, MaxSize: 1, MaxUnit: "MB"}
	for _, tc := range []struct {
		name, ddl string
		valid     bool
	}{
		{"interrupted first write", "VACUUM", true},
		{"other database", "CREATE TABLE unrelated (id INTEGER)", false},
		{"wrong app", "PRAGMA application_id=25", false},
		{"wal", "PRAGMA journal_mode=WAL", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := New(newPrivateStoreDir(t))
			path, err := store.receiptJournal(policy).path(true)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(tc.ddl); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			limits, err := store.RunLogLimits(policy)
			if (err == nil) != tc.valid || tc.valid && limits.RemainingBytes != 1000000-before.Size() {
				t.Fatalf("budget=%+v err=%v", limits, err)
			}
			after, err := os.Stat(path)
			if err != nil || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				t.Fatalf("probe changed the database: %v", err)
			}
			if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 {
				t.Fatalf("probe created files: %d %v", len(files), err)
			}
			if tc.name == "other database" {
				if err := store.Sweep(); !errors.Is(err, ErrReceiptPath) {
					t.Fatalf("sweep accepted foreign database: %v", err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if _, err := store.RunLogLimits(policy); err == nil {
					t.Fatal("a failed sweep was forgotten after a file disappeared")
				}
				if err := store.Sweep(); err != nil {
					t.Fatal(err)
				}
				if _, err := store.RunLogLimits(policy); err != nil {
					t.Fatalf("healthy sweep did not clear failure: %v", err)
				}
			}
		})
	}
}

func TestRunLogLimitsValidateChangedLegacySegmentsWithoutRepair(t *testing.T) {
	store := New(newPrivateStoreDir(t))
	policy := Policy{Enabled: true, MaxSize: 1, MaxUnit: "MB"}
	legacyOwnedRecord(t, store, 12, receiptFixtureMeta(), "sync.success", time.Now().UTC())
	if _, err := store.RunLogLimits(policy); err != nil {
		t.Fatal(err)
	}
	var path string
	for k := range store.files {
		path = filepath.Join(store.dir, k)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	broken := string(before) + "not-a-record\n"
	if err := os.WriteFile(path, []byte(broken), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunLogLimits(policy); !errors.Is(err, ErrLegacyRecord) {
		t.Fatalf("accepted malformed legacy history: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != broken {
		t.Fatal("read-only budget repaired a segment")
	}
	if err := store.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunLogLimits(policy); err != nil {
		t.Fatalf("budget did not recover after repair: %v", err)
	}
}

func TestRunLogIngestionFailureQueuesOneRecheck(t *testing.T) {
	store := New(newPrivateStoreDir(t))
	policy := Policy{Enabled: true, MaxSize: 1, MaxUnit: "MB"}
	path, err := store.receiptJournal(policy).path(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.sweepReceiptBudget(policy, time.Now(), false); err == nil {
			t.Fatal("corrupt journal was accepted by the ingestion check")
		}
		select {
		case <-store.wakeCleanup:
			if i != 0 {
				t.Fatal("failed writes repeatedly woke the cleanup loop")
			}
		default:
			if i == 0 {
				t.Fatal("no recheck requested for failed ingestion")
			}
		}
	}
}
