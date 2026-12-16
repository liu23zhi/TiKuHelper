package extensionlogs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWindowsDesktopMetadataMount(t *testing.T) {
	const line = `887 876 0:67 /Users/test/logs /app/logs rw,noatime - 9p C:\134 rw,aname=drvfs;path=C:\;uid=0;gid=0;metadata;symlinkroot=/mnt/host/,cache=5,access=client`
	for _, tc := range []struct {
		replace, value string
		want           bool
	}{
		{"metadata", "metadata", true},
		{"/Users/test/logs", "/", false},
		{";metadata;", ";", false},
		{";metadata;", ";nometadata;", false},
		{";metadata;", ";metadata=0;", false},
		{"9p C:", "9p share", false},
		{"9p C:", "ext4 /dev/sdb", false},
		{"aname=drvfs", "aname=other", false},
		{"887 ", "123 ", false},
		{"/app/logs ", "/app/logs/sub ", false},
	} {
		data := strings.Replace(line, tc.replace, tc.value, 1)
		for _, explicit := range []bool{false, true} {
			matched, metadata := findWindowsShare(data, dockerLogBind, 887, explicit)
			if metadata != tc.want || metadata && !matched {
				t.Fatalf("replacement %q explicit=%v: matched=%v metadata=%v", tc.value, explicit, matched, metadata)
			}
		}
	}
}

func TestDrvfsPreparationCannotChangeAnOrdinaryDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	before, err := pinnedStat(dir)
	if err != nil || before.Mnt_id == 0 {
		t.Skip("requires statx mount ID and openat2")
	}
	if before.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0 {
		t.Fatal("temporary directory unexpectedly a mount point")
	}
	if err := prepareDrvfsRoot(dir, before); !errors.Is(err, ErrReceiptPath) {
		t.Fatalf("expected a pinned mount check, got %v", err)
	}
	if shared, err := detectWindowsShare(dir, false, true); shared != nil || err != nil {
		t.Fatalf("unexpected share %v, error %v", shared, err)
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode().Perm() != 0777 {
		t.Fatal("normal startup changed a non-mount directory")
	}
}

func TestWindowsShareRequiresExactMountAndDrive(t *testing.T) {
	const head = "334 222 0:72 /Temp/owned /app/logs rw,noatime - "
	const drv = `9p C:\134 rw,aname=drvfs;path=C:\;uid=1000;gid=1000`
	for _, tc := range []struct {
		name, input    string
		explicit, want bool
	}{
		{"Windows drive", head + drv, false, true},
		{"desktop virtio", strings.Replace(head, "/Temp/owned", "/run/desktop/mnt/host/d/logs", 1) + "virtiofs shared rw", false, true},
		{"generic 9p", head + "9p data rw", false, false},
		{"wrong source", head + "9p data rw,aname=drvfs", false, false},
		{"Linux native", head + "ext4 /dev/sdd rw", false, false},
		{"forced Linux native", head + "ext4 /dev/sdd rw", true, false},
		{"temporary", head + "tmpfs tmpfs rw", true, false},
		{"unrecognized share", head + "virtiofs shared rw", false, false},
		{"explicit share", head + "virtiofs shared rw", true, true},
		{"other mount", strings.Replace(head, "/app/logs", "/app/logs-other", 1) + drv, true, false},
		{"other ID", strings.Replace(head, "334", "337", 1) + drv, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := findWindowsShare(tc.input, dockerLogBind, 334, tc.explicit); got != tc.want {
				t.Fatalf("approved=%v", got)
			}
		})
	}
	if shared, err := detectWindowsShare(t.TempDir(), true, true); shared != nil || err == nil {
		t.Fatal("accepted a plain directory in explicit mode")
	}
}

// Stand in only for the mount identity discovered at startup. Exercise the
// actual receipt, projection, policy, expiry and D04 readers with synthetic
// permission bits and verify that no other path inherits the exception.
func TestWindowsShareModeIsScopedAndSurvivesReplay(t *testing.T) {
	root := newPrivateStoreDir(t)
	st, err := pinnedStat(root)
	if err != nil || st.Mnt_id == 0 {
		t.Skip("requires statx mount ID and openat2")
	}
	s := New(root)
	p := Policy{Enabled: true, MaxSize: 0, RetentionDays: 0, MaxUnit: "TB"}
	if err := s.SetPolicy(p); err != nil {
		t.Fatal(err)
	}
	meta := receiptFixtureMeta()
	batch := receiptFixtureBatch(117, receiptFixtureEvent(1, fixtureTime))
	before, err := s.AppendReceipt(t.Context(), 31, meta, batch)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SaveD04StatusSnapshot(31, meta.DeviceID, ClientStatusReport{QueuedBatches: 2}); err != nil || !ok {
		t.Fatal(err)
	}
	database, err := s.receiptJournal(p).path(false)
	if err != nil {
		t.Fatal(err)
	}
	if err = filepath.WalkDir(root, func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		return os.Chmod(name, 0777)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.receiptJournal(p).path(false); !errors.Is(err, ErrReceiptPath) {
		t.Fatal("0777 Linux paths accepted by default")
	}
	previous := activeWindowsShare.Swap(&windowsShare{root: root, mountID: st.Mnt_id})
	t.Cleanup(func() { activeWindowsShare.Store(previous) })
	s = New(root)
	replayed, err := s.AppendReceipt(t.Context(), 31, meta, batch)
	if err != nil || !reflect.DeepEqual(before, replayed) {
		t.Fatalf("receipt replay: %v", err)
	}
	if _, err = s.ReadAdminPreview(t.Context(), Filter{}, 50, ""); err != nil {
		t.Fatal(err)
	}
	if snapshots, err := s.D04StatusSnapshots(31); err != nil || len(snapshots) != 1 {
		t.Fatalf("snapshots: %v", err)
	}
	if err = s.Sweep(); err != nil {
		t.Fatal(err)
	}
	outside := newPrivateStoreDir(t)
	if err = os.Chmod(outside, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err = New(outside).receiptJournal(p).path(false); !errors.Is(err, ErrReceiptPath) {
		t.Fatal("permission exception escaped its root")
	}
	alias := filepath.Join(outside, "alias")
	if err = os.Link(database, alias); err != nil {
		t.Fatal(err)
	}
	if _, err = s.receiptJournal(p).path(false); !errors.Is(err, ErrReceiptPath) {
		t.Fatal("hard-linked journal accepted")
	}
	if err = os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(outside, "anything"), database+"-journal"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.receiptJournal(p).path(false); !errors.Is(err, ErrReceiptPath) {
		t.Fatal("linked SQLite sidecar accepted")
	}
	if err = os.Remove(database + "-journal"); err != nil {
		t.Fatal(err)
	}
	activeWindowsShare.Store(&windowsShare{root: root, mountID: st.Mnt_id + 1})
	if _, err = s.receiptJournal(p).path(false); !errors.Is(err, ErrReceiptPath) {
		t.Fatal("replaced mount accepted")
	}
}
