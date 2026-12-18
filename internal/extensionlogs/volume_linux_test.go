package extensionlogs

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestDiagnosticVolumePreservesReceiptsAndSettings(t *testing.T) {
	ctx := t.Context()
	source, volume := newPrivateStoreDir(t), newPrivateStoreDir(t)
	s := New(source)
	// Imported bytes include the original policy, canonical journal, legacy
	// JSONL, derived projections and both generations of device status.
	policy := Policy{Enabled: true, RetentionDays: 0, MaxSize: 0, MaxUnit: "TB"}
	if err := s.SetPolicy(policy); err != nil {
		t.Fatal(err)
	}
	const owner = 31
	session := testSession("fixture", launchA)
	if _, err := s.Start(owner, session); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(owner, testBatch(session, time.Now().UTC(), "extension.ready")); err != nil {
		t.Fatal(err)
	}
	batch := receiptFixtureBatch(301, receiptFixtureEvent(1, fixtureTime))
	want, err := s.AppendReceipt(ctx, owner, receiptFixtureMeta(), batch)
	if err != nil {
		t.Fatal(err)
	}
	status := ClientStatusReport{QueuedBatches: 3}
	if err := s.AppendClientStatusReport(owner, session.DeviceID, status); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SaveD04StatusSnapshot(owner, session.DeviceID, status); !ok || err != nil {
		t.Fatal("snapshot", err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "server.log"), []byte("server"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := s.receiptJournal(policy).path(false)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(source, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chmod(path, 0777)
	}); err != nil {
		t.Fatal(err)
	}
	var shared *LogRootPermissionsError
	if _, err := s.ReadAdminPreview(ctx, Filter{}, 50, ""); !errors.As(err, &shared) || !errors.Is(err, ErrReceiptPath) {
		t.Fatalf("insecure source was not identified: %v", err)
	}
	if err := initializeVolume(source, volume); err != nil {
		t.Fatal(err)
	}
	dst := New(filepath.Join(volume, "store"))
	if _, err := os.Lstat(filepath.Join(dst.dir, "server.log")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("imported unrelated logs")
	}
	if p, err := dst.Policy(); err != nil || p != policy {
		t.Fatal("policy", p, err)
	}
	if got, err := dst.ClientStatusReports(owner); err != nil || got[session.DeviceID] != status {
		t.Fatal("client status", err)
	}
	if got, err := dst.D04StatusSnapshots(owner); err != nil || len(got) != 1 {
		t.Fatal("D04 status", err)
	}
	privateDB, err := dst.receiptJournal(policy).path(false)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(privateDB); err != nil || !bytes.Equal(before, b) {
		t.Fatal("changed journal during import", err)
	}
	if err := filepath.WalkDir(dst.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if d.IsDir() {
			mode = 0700
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s: mode %o want %o", path, info.Mode().Perm(), mode)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if replay, err := dst.AppendReceipt(ctx, owner, receiptFixtureMeta(), batch); err != nil || !reflect.DeepEqual(replay, want) {
		t.Fatal("existing batch was not deduplicated", err)
	}
	if _, err := dst.AppendReceipt(ctx, owner, receiptFixtureMeta(), receiptFixtureBatch(302, receiptFixtureEvent(2, fixtureTime))); err != nil {
		t.Fatal(err)
	}
	policy.Enabled = false
	if err := dst.SetPolicy(policy); err != nil {
		t.Fatal(err)
	}
	if err := initializeVolume(source, volume); err != nil {
		t.Fatal(err)
	}
	cold := New(dst.dir)
	if p, err := cold.Policy(); err != nil || p != policy {
		t.Fatal("startup restored stale policy", p, err)
	}
	if _, err := cold.AppendReceipt(ctx, owner, receiptFixtureMeta(), batch); !errors.Is(err, ErrDisabled) {
		t.Fatal("disabled upload resumed", err)
	}
	if err := cold.Sweep(); err != nil {
		t.Fatal(err)
	}
	page, err := cold.ReadAdminPreview(ctx, Filter{}, 50, "")
	if err != nil || page.Incomplete || len(page.Entries) != 3 {
		t.Fatal("unexpected entries on restart", len(page.Entries), err)
	}
	exported, err := cold.ExportReceipts(ctx, Filter{}, page.Snapshot)
	if err != nil || !reflect.DeepEqual(exported, page.Entries) {
		t.Fatal("export differs from listing", err)
	}
	if b, err := os.ReadFile(db); err != nil || !bytes.Equal(before, b) {
		t.Fatal("source bytes changed", err)
	}
	if f, err := os.Stat(db); err != nil || !os.SameFile(old, f) || f.Mode().Perm() != 0777 {
		t.Fatal("source replaced or permissions changed", err)
	}
}

func TestDiagnosticVolumeRejectsBadSourceWithoutPublishing(t *testing.T) {
	for _, kind := range []string{"symlink-top", "symlink-file", "socket-or-pipe", "hardlink", "foreign-db", "sidecar", "settings"} {
		t.Run(kind, func(t *testing.T) {
			src, volume := newPrivateStoreDir(t), newPrivateStoreDir(t)
			journal := filepath.Join(src, "client", ".diagnostic-receipts")
			if err := os.MkdirAll(journal, 0700); err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(journal, receiptFilename)
			target := filepath.Join(t.TempDir(), "outside")
			if err := os.WriteFile(target, []byte("outside"), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "symlink-top":
				err = os.Symlink(filepath.Dir(target), filepath.Join(src, "extension"))
			case "symlink-file":
				err = os.Symlink(target, db)
			case "socket-or-pipe":
				err = unix.Mkfifo(db, 0600)
			case "hardlink":
				err = os.Link(target, db)
			case "foreign-db":
				err = os.WriteFile(db, []byte("not a valid SQLite database"), 0600)
			case "sidecar":
				err = os.WriteFile(db+"-wal", []byte("pending"), 0600)
			case "settings":
				if err = os.Mkdir(filepath.Join(src, legacyDir), 0700); err == nil {
					err = os.WriteFile(filepath.Join(src, legacyDir, "settings.json"), []byte("not-json"), 0600)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := initializeVolume(src, volume); err == nil {
				t.Fatal("unsafe import succeeded")
			}
			if entries, err := os.ReadDir(volume); err != nil || len(entries) != 0 {
				t.Fatal("partial destination left behind", err)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "outside" {
				t.Fatal("changed unrelated file", err)
			}
		})
	}
}

func TestDiagnosticVolumeEmptyAndUnrecognizedDestination(t *testing.T) {
	src, volume := newPrivateStoreDir(t), newPrivateStoreDir(t)
	if err := os.Chmod(src, 0777); err != nil {
		t.Fatal(err)
	}
	if err := initializeVolume(src, volume); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(volume, "store")
	store := New(active)
	if err := store.Sweep(); err != nil {
		t.Fatal(err)
	}
	if page, err := store.ReadAdminPreview(t.Context(), Filter{}, 50, ""); err != nil || len(page.Entries) != 0 {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(active, "client", ".diagnostic-receipts", receiptFilename)); !os.IsNotExist(err) {
		t.Fatal("created a journal without data", err)
	}
	if err := os.Remove(filepath.Join(active, volumeMarker)); err != nil {
		t.Fatal(err)
	}
	if err := initializeVolume(src, volume); err == nil {
		t.Fatal("adopted unmarked store")
	}
	for _, mode := range []os.FileMode{0777, 0555} {
		other := newPrivateStoreDir(t)
		if err := os.Chmod(other, mode); err != nil {
			t.Fatal(err)
		}
		if err := initializeVolume(src, other); err == nil {
			t.Fatalf("accepted unsafe destination %o", mode)
		}
	}
	unknown := newPrivateStoreDir(t)
	if err := os.WriteFile(filepath.Join(unknown, "unrelated"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initializeVolume(src, unknown); err == nil {
		t.Fatal("reused a non-empty volume")
	}
}

func TestMountedLogRootDistinguishesSharedAndIndependentHistory(t *testing.T) {
	source, volume := newPrivateStoreDir(t), newPrivateStoreDir(t)
	s := New(source)
	batch := receiptFixtureBatch(919, receiptFixtureEvent(1, fixtureTime))
	if _, err := s.AppendReceipt(t.Context(), 31, receiptFixtureMeta(), batch); err != nil {
		t.Fatal(err)
	}
	if err := initializeVolume(source, volume); err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(volume, "store")
	if got, err := mountedLogRoot(source, volume); err != nil || got != expected {
		t.Fatalf("import not recognized %q %v", got, err)
	}
	if _, err := s.AppendReceipt(t.Context(), 31, receiptFixtureMeta(), receiptFixtureBatch(920, receiptFixtureEvent(2, fixtureTime))); err != nil {
		t.Fatal(err)
	}
	if got, err := mountedLogRoot(source, volume); err == nil || got != "" {
		t.Fatal("independent history silently selected", got, err)
	}
	if got, err := mountedLogRoot(newPrivateStoreDir(t), volume); err != nil || got != expected {
		t.Fatal("failed to use existing volume", got, err)
	}
	if err := os.Remove(filepath.Join(expected, importedHistory)); err != nil {
		t.Fatal(err)
	}
	if got, err := mountedLogRoot(source, volume); err == nil || got != "" {
		t.Fatal("assumed unverified histories were related")
	}
}
