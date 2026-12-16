package extensionlogs

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/unix"
)

type windowsShare struct {
	root    string
	mountID uint64
}

var activeWindowsShare atomic.Pointer[windowsShare]

// Mountinfo distinguishes Docker Desktop's Windows drive from a Linux
// bind directory under the same WSL kernel. A permissive mode alone never
// selects this policy, even when the operator requests explicit detection.
func windowsShareType(fstype, source, root, options string, explicit bool) bool {
	switch {
	case fstype == "9p" || fstype == "drvfs":
		if len(source) >= 2 && source[1] == ':' && (fstype == "drvfs" || strings.Contains(options, "aname=drvfs")) {
			return true
		}
	case fstype == "virtiofs" || fstype == "fuse" || strings.HasPrefix(fstype, "fuse.") || fstype == "grpcfuse":
		for _, prefix := range []string{"/run/desktop/mnt/host/", "/host_mnt/"} {
			for _, v := range []string{root, source} {
				drive, ok := strings.CutPrefix(v, prefix)
				if ok && len(drive) > 1 && drive[0] >= 'a' && drive[0] <= 'z' && drive[1] == '/' {
					return true
				}
			}
		}
	case fstype == "cifs" || fstype == "smb3" || fstype == "fuseblk":
		// A network filesystem is not automatically a Windows share.
	default:
		return false
	}
	return explicit
}

// Docker Desktop from PowerShell can mount a Windows-created directory as
// mode 0777, yet honor mode 0600 on new files. Identify the metadata option
// independently from shares that cannot persist Unix permissions at all.
func drvfsMetadata(fs, source, options string) bool {
	if fs != "9p" || len(source) < 2 || source[1] != ':' ||
		!(source[0] >= 'A' && source[0] <= 'Z' || source[0] >= 'a' && source[0] <= 'z') {
		return false
	}
	var drvfs, metadata bool
	for _, option := range strings.FieldsFunc(options, func(r rune) bool { return r == ',' || r == ';' }) {
		switch option {
		case "aname=drvfs":
			drvfs = true
		case "metadata":
			metadata = true
		}
	}
	return drvfs && metadata
}

func findWindowsShare(data string, root string, mountID uint64, explicit bool) (matched, metadata bool) {
	for line := range strings.SplitSeq(data, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		fields, fs := strings.Fields(left), strings.Fields(right)
		if len(fields) < 6 || len(fs) < 3 || fields[4] != root || fields[0] != strconv.FormatUint(mountID, 10) {
			continue
		}
		matched = windowsShareType(fs[0], fs[1], fields[3], fs[2], explicit)
		// An entire shared drive must never be chmod'ed as a log folder.
		subdir := strings.HasPrefix(fields[3], "/") && fields[3] != "/"
		return matched, matched && subdir && drvfsMetadata(fs[0], fs[1], fs[2])
	}
	return false, false
}

func pinnedStat(path string) (unix.Statx_t, error) {
	var st unix.Statx_t
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_CLOEXEC | unix.O_NOFOLLOW, Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return st, err
	}
	defer unix.Close(fd)
	err = unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_MNT_ID, &st)
	return st, err
}

// Tighten only the mount root. This is never a recursive change, a chown,
// or a permission exemption. All journal and child checks stay strict.
func prepareDrvfsRoot(path string, expected unix.Statx_t) error {
	if expected.Mode&07777 != 0777 || expected.Uid != uint32(os.Geteuid()) {
		return nil
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var current unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_MNT_ID, &current); err != nil {
		return err
	}
	if current.Mnt_id != expected.Mnt_id || current.Ino != expected.Ino || current.Uid != expected.Uid ||
		current.Mode != expected.Mode || current.Attributes&unix.STATX_ATTR_MOUNT_ROOT == 0 {
		return ErrReceiptPath
	}
	if err := unix.Fchmod(fd, 0755); err != nil {
		return err
	}
	var after unix.Stat_t
	if err := unix.Fstat(fd, &after); err != nil {
		return err
	}
	if after.Mode&07777 != 0755 {
		return fmt.Errorf("expected 0755 after chmod, got %04o", after.Mode&07777)
	}
	log.Print("Windows DrvFS metadata: restricted /app/logs from 0777 to 0755")
	return nil
}

func detectWindowsShare(path string, explicit, startup bool) (*windowsShare, error) {
	st, err := pinnedStat(path)
	if err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mask&unix.STATX_MNT_ID == 0 || st.Attributes&unix.STATX_ATTR_MOUNT_ROOT == 0 {
		if explicit {
			return nil, errors.New("windows-bind requires a real bind mount at /app/logs")
		}
		return nil, nil
	}
	info, err := os.ReadFile("/proc/self/mountinfo")
	matched, metadata := findWindowsShare(string(info), path, st.Mnt_id, explicit)
	if err != nil || !matched {
		if explicit {
			return nil, errors.New("windows-bind requires a Windows shared filesystem at /app/logs")
		}
		return nil, nil
	}
	// Use a fresh, empty file to determine whether this drive enforces mode bits.
	f, err := os.CreateTemp(path, ".tiku-mode-check-")
	if err != nil {
		return nil, fmt.Errorf("cannot check Windows log mount: %w", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(0600); err != nil && !errors.Is(err, unix.EPERM) && !errors.Is(err, unix.EOPNOTSUPP) {
		return nil, err
	}
	probe, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !probe.Mode().IsRegular() || probe.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, ErrReceiptPath
	}
	if probe.Mode().Perm()&0077 == 0 {
		if startup && path == dockerLogBind && metadata {
			if err := prepareDrvfsRoot(path, st); err != nil {
				// The diagnostic reader still checks actual permissions. Keep
				// other services running if the mount cannot be prepared.
				log.Printf("cannot restrict Windows DrvFS log root: %v", err)
			}
		}
		return nil, nil
	}
	return &windowsShare{root: path, mountID: st.Mnt_id}, nil
}

func enableWindowsLogBind(explicit, startup bool) (bool, error) {
	shared, err := detectWindowsShare(dockerLogBind, explicit, startup)
	if err != nil {
		return false, err
	}
	activeWindowsShare.Store(shared)
	return shared != nil, nil
}

func diagnosticPermissions(name string, info os.FileInfo) (os.FileMode, error) {
	expected, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() && (!info.Mode().IsRegular() || expected.Nlink != 1) {
		return 0, ErrReceiptPath
	}
	mode := info.Mode().Perm()
	shared := activeWindowsShare.Load()
	if shared == nil {
		return mode, nil
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return 0, err
	}
	if abs != shared.root && !strings.HasPrefix(abs, shared.root+string(os.PathSeparator)) {
		return mode, nil
	}
	// Even under this shared drive a replacement, symlink or nested mount
	// cannot inherit the exception from the configured parent.
	st, err := pinnedStat(abs)
	if err != nil || st.Mnt_id != shared.mountID || st.Ino != expected.Ino ||
		uint32(st.Mode)&unix.S_IFMT != expected.Mode&unix.S_IFMT || !info.IsDir() && st.Nlink != 1 {
		return 0, ErrReceiptPath
	}
	return mode & 0700, nil
}
