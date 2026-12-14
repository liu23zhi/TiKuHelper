package extensionlogs

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func requireOneReceiptStorageError(t *testing.T, err error, part, cause string) {
	t.Helper()
	if !errors.Is(err, ErrReceiptPath) {
		t.Fatalf("expected private storage rejection, got %v", err)
	}
	if text := err.Error(); strings.Contains(text, "\n") || strings.Count(text, ErrReceiptPath.Error()) != 1 ||
		!strings.Contains(text, part) || !strings.Contains(text, cause) {
		t.Fatalf("want one error naming %q and %q, got %q", part, cause, text)
	}
}

func TestReceiptCleanupReportsUnsafePathOnceAndResumesAfterRepair(t *testing.T) {
	for _, tc := range []struct {
		name, path, reportedMode string
		unsafe, repaired         os.FileMode
	}{
		{"compose_log_root", ".", "0777", 0777, 0755},
		{"client_subdirectory", "client", "0775", 0775, 0700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			root := newPrivateStoreDir(t)
			s := New(root)
			now := time.Date(2026, 12, 6, 1, 11, 34, 0, time.UTC)
			s.now = func() time.Time { return now }
			if _, err := s.AppendReceipt(ctx, 31, receiptFixtureMeta(), receiptFixtureBatch(811, receiptFixtureEvent(1, fixtureTime))); err != nil {
				t.Fatal(err)
			}
			unsafeDir := filepath.Join(root, tc.path)
			db, err := s.receiptJournal(Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}).path(false)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(db)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(unsafeDir, tc.unsafe); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Lstat(unsafeDir)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != tc.unsafe {
				t.Skip("test filesystem does not support setting POSIX modes")
			}
			now = now.Add(8 * 24 * time.Hour)
			requireOneReceiptStorageError(t, s.Sweep(), unsafeDir, tc.reportedMode)
			if fi, err := os.Lstat(unsafeDir); err != nil || fi.Mode().Perm() != tc.unsafe {
				t.Fatalf("cleanup must not silently change existing directory permissions: %v %v", fi, err)
			}
			if after, err := os.ReadFile(db); err != nil || !bytes.Equal(before, after) {
				t.Fatalf("unsafe storage must not be changed: %v", err)
			}
			if err := os.Chmod(unsafeDir, tc.repaired); err != nil {
				t.Fatal(err)
			}
			if err := s.Sweep(); err != nil {
				t.Fatalf("cleanup after fixture permission repair: %v", err)
			}
			dbHandle, err := s.receiptJournal(Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}).open(false)
			if err != nil {
				t.Fatal(err)
			}
			defer dbHandle.Close()
			var remaining int
			if err := dbHandle.QueryRow("SELECT count(*) FROM receipt_segments").Scan(&remaining); err != nil || remaining != 0 {
				t.Fatalf("after the repair an expired receipt should be removed, got %d (%v)", remaining, err)
			}
		})
	}
}

func TestReceiptCleanupReportsDatabaseMismatchOnceWithoutAdoptingIt(t *testing.T) {
	for _, tc := range []struct {
		label, sql, want string
	}{
		{"foreign application", "PRAGMA application_id=1234", "application_id"},
		{"WAL mode", "PRAGMA journal_mode=WAL", "journal_mode"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s := New(newPrivateStoreDir(t))
			path, err := s.receiptJournal(Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}).path(true)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(tc.sql); err != nil {
				db.Close()
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			requireOneReceiptStorageError(t, s.Sweep(), receiptFilename, tc.want)
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
				t.Fatalf("cleanup changed a rejected SQLite journal: %v", err)
			}
		})
	}
}
