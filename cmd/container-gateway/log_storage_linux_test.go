package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"golang.org/x/sys/unix"
)

func TestRepairLogStorageRejectsSymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "other")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0777); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "logs")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repairLogStorage(link); err == nil {
		t.Fatal("repaired a symlink instead of refusing it")
	}
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0777 {
		t.Fatalf("symlink target permissions changed to %04o", fi.Mode().Perm())
	}
}

func diagnosticFixture(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	s := extensionlogs.New(root)
	meta := extensionlogs.Session{Mode: extensionlogs.ModeExtension, Version: "dev", DeviceID: "fixture", LaunchID: "11111111-1111-4111-8111-111111111111"}
	batch := extensionlogs.ReceiptBatch{BatchID: "22222222-2222-4222-8222-222222222222", Entries: []extensionlogs.ReceiptEvent{
		{EventID: "33333333-3333-4333-8333-333333333333", EventSeq: 1, Time: "2026-12-14T00:00:00.000Z", Level: "info", Event: "sync.success"},
	}}
	if _, err := s.AppendReceipt(context.Background(), 17, meta, batch); err != nil {
		t.Fatal(err)
	}
	client := filepath.Join(root, "client")
	private := filepath.Join(client, ".diagnostic-receipts")
	paths := []string{root, client, private, filepath.Join(private, "journal.sqlite")}
	for _, p := range paths {
		if err := os.Chmod(p, 0777); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

func TestRepairDiagnosticStoragePreservesJournal(t *testing.T) {
	paths := diagnosticFixture(t)
	file := paths[3]
	unrelated := filepath.Join(paths[2], "other")
	if err := os.WriteFile(unrelated, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unrelated, 0666); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	s := extensionlogs.New(paths[0])
	if _, err = s.ReadUnified(context.Background(), extensionlogs.Filter{}, 50, ""); err == nil {
		t.Fatal("unsafe storage did not fail before repair")
	}
	for range 2 {
		if err := repairDiagnosticStorage(paths[0]); err != nil {
			t.Fatal(err)
		}
		for i, p := range append(paths, unrelated) {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			want := []os.FileMode{0755, 0755, 0700, 0600, 0666}
			if fi.Mode().Perm() != want[i] {
				t.Fatalf("%s: %04o, want %04o", p, fi.Mode().Perm(), want[i])
			}
			if i == 3 && !os.SameFile(before, fi) {
				t.Fatal("journal replaced")
			}
		}
		if current, err := os.ReadFile(file); err != nil || !bytes.Equal(original, current) {
			t.Fatal("journal content changed", err)
		}
	}
	page, err := s.ReadUnified(context.Background(), extensionlogs.Filter{}, 50, "")
	if err != nil || len(page.Entries) != 1 || page.Entries[0].UserID != 17 {
		t.Fatal("cannot read original receipt", err)
	}
}

func TestRepairDiagnosticStorageRejectsUnsafePathBeforeChanges(t *testing.T) {
	for _, tc := range []string{"root-link", "client-link", "private-link", "journal-link", "hardlink", "fifo", "wrong-directory", "foreign", "wal", "owner-read-only", "truncated", "unmarked"} {
		t.Run(tc, func(t *testing.T) {
			paths := diagnosticFixture(t)
			file := paths[3]
			var err error
			switch tc {
			case "root-link", "client-link", "private-link", "journal-link":
				n := map[string]int{"root-link": 0, "client-link": 1, "private-link": 2, "journal-link": 3}[tc]
				if n == 0 {
					paths[0] = filepath.Join(t.TempDir(), "logs")
					err = os.Symlink(filepath.Dir(paths[1]), paths[0])
				} else {
					if err = os.Rename(paths[n], paths[n]+".actual"); err != nil {
						t.Fatal(err)
					}
					err = os.Symlink(paths[n]+".actual", paths[n])
				}
			case "hardlink":
				err = os.Link(file, filepath.Join(paths[0], "another.db"))
			case "fifo":
				if err = os.Remove(file); err != nil {
					t.Fatal(err)
				}
				err = unix.Mkfifo(file, 0600)
			case "wrong-directory":
				if err = os.Rename(paths[2], paths[2]+".actual"); err != nil {
					t.Fatal(err)
				}
				err = os.WriteFile(paths[2], []byte("unrelated"), 0600)
			case "foreign", "wal":
				q := "PRAGMA application_id=42"
				if tc == "wal" {
					q = "PRAGMA journal_mode=WAL"
				}
				db, e := sql.Open("sqlite", file)
				if e != nil {
					t.Fatal(e)
				}
				_, err = db.Exec(q)
				if e = db.Close(); e != nil {
					t.Fatal(e)
				}
			case "truncated":
				err = os.Truncate(file, 4096)
			case "unmarked":
				err = os.Truncate(file, 0)
			case "owner-read-only":
				err = os.Chmod(file, 0444)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := repairDiagnosticStorage(paths[0]); err == nil {
				t.Fatal("unexpected repair")
			}
			if fi, err := os.Stat(paths[0]); err != nil || fi.Mode().Perm() != 0777 {
				t.Fatal("root changed despite invalid child", err)
			}
		})
	}
}

func TestRepairDiagnosticStorageMissingSubtree(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0770); err != nil {
		t.Fatal(err)
	}
	if err := repairDiagnosticStorage(root); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(root)
	if err != nil || fi.Mode().Perm() != 0750 {
		t.Fatal("root widened or not repaired", err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal("created missing storage", err)
	}
}

func TestDiagnosticStorageRefusesAnotherOwner(t *testing.T) {
	st := unix.Stat_t{Uid: uint32(os.Geteuid()) + 1, Mode: unix.S_IFREG | 0666}
	if err := checkDiagnosticAccess(&st, 0600); err == nil {
		t.Fatal("accepted another UID")
	}
}
