package extensionlogs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// A missing mount must not put durable receipts in the image's writable
// layer. The shared Windows directory is only a source for the first copy.
func prepareDockerVolume() error {
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, dockerVolume, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS, &st); err != nil {
		return err
	}
	if st.Attributes&unix.STATX_ATTR_MOUNT_ROOT == 0 {
		return errors.New("mount a dedicated Docker volume at this path")
	}
	var disk unix.Statfs_t
	if err := unix.Statfs(dockerVolume, &disk); err != nil {
		return err
	}
	if uint32(disk.Type) == unix.TMPFS_MAGIC || uint32(disk.Type) == unix.RAMFS_MAGIC {
		return errors.New("temporary filesystem is not a persistent diagnostic volume")
	}
	if disk.Flags&unix.ST_RDONLY != 0 {
		return errors.New("diagnostic volume must be writable")
	}
	return initializeVolume("/app/logs", dockerVolume)
}

const volumeMarker = ".tiku-diagnostics-v1"

func checkVolumeDir(path string, forbidden os.FileMode) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) ||
		fi.Mode().Perm()&0700 != 0700 || fi.Mode().Perm()&forbidden != 0 {
		return fmt.Errorf("%s: expected a private directory owned by the service", path)
	}
	return nil
}

// Populate a new private volume once, while the old writer is stopped. The
// original tree is never modified. A failed import cannot publish a partial
// copy or make a later restart replace the active journal with old bytes.
func initializeVolume(source, volume string) error {
	if err := checkVolumeDir(volume, 0022); err != nil {
		return err
	}
	active := filepath.Join(volume, "store")
	if err := checkVolumeDir(active, 0077); err == nil {
		marker, err := os.Lstat(filepath.Join(active, volumeMarker))
		if err != nil || !marker.Mode().IsRegular() || marker.Mode().Perm() != 0600 || marker.Size() != 0 ||
			marker.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || marker.Sys().(*syscall.Stat_t).Nlink != 1 {
			return errors.New("unrecognized diagnostic store; refusing to replace it")
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(volume)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("expected an empty diagnostic volume for the first import")
	}
	stage, err := os.MkdirTemp(volume, ".import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := copyDiagnosticData(source, stage); err != nil {
		return err
	}
	// Use the same read-only format, policy and database checks as the
	// administrator, including support for interrupted first-write headers.
	if _, err := New(stage).ReadAdminPreview(context.Background(), Filter{}, 1, ""); err != nil {
		return fmt.Errorf("cannot verify imported diagnostics: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stage, volumeMarker), nil, 0600); err != nil {
		return err
	}
	return unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, active, unix.RENAME_NOREPLACE)
}

func copyDiagnosticData(source, stage string) error {
	fi, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("expected a real logs directory")
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	// Only these three trees belong to extensionlogs. Do not transfer
	// server logs or unrelated files from the host.
	for _, top := range []string{legacyDir, "client", d04StatusFolder} {
		info, err := root.Lstat(top)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s: expected a real directory", top)
		}
		err = fs.WalkDir(root.FS(), top, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Sys().(*syscall.Stat_t).Dev != fi.Sys().(*syscall.Stat_t).Dev {
				return fmt.Errorf("%s: nested filesystem", top)
			}
			dst := filepath.Join(stage, name)
			if info.IsDir() {
				return os.Mkdir(dst, 0700)
			}
			if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				return fmt.Errorf("%s: refusing links and special files", top)
			}
			if strings.HasPrefix(name, "client/.diagnostic-receipts/"+receiptFilename+"-") {
				return errors.New("SQLite sidecar present; stop the previous writer and verify the original journal")
			}
			return copyDiagnosticFile(root, name, dst, info)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func copyDiagnosticFile(root *os.Root, name, dst string, before os.FileInfo) error {
	src, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	if fi, err := src.Stat(); err != nil || !os.SameFile(before, fi) {
		return errors.New("diagnostic source changed before import")
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, src)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(before, after) || before.Size() != n || after.Size() != n || !before.ModTime().Equal(after.ModTime()) {
		return errors.New("diagnostic source changed during import")
	}
	return os.Chtimes(dst, before.ModTime(), before.ModTime())
}
