package main

import (
	"encoding/binary"
	"fmt"
	"os"

	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"golang.org/x/sys/unix"
)

// Repair only the directory explicitly selected for this maintenance command.
// Open a real directory without following the final component; chmod the
// opened inode, never children or a second lookup of the path.
func repairLogStorage(path string) (before, after os.FileMode, err error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, 0, err
	}
	dir := os.NewFile(uintptr(fd), path)
	defer dir.Close()
	fi, err := dir.Stat()
	if err != nil {
		return 0, 0, err
	}
	before = fi.Mode()
	if before.Perm()&0022 == 0 {
		return before, before, nil
	}
	if path == "/app/logs" {
		shared, err := extensionlogs.WindowsLogBind()
		if err != nil {
			return before, 0, err
		}
		if shared {
			fmt.Println("Windows shared log bind detected. Host ACLs control access. No chmod needed.")
			return before, before, nil
		}
	}
	if err := dir.Chmod(before &^ 0022); err != nil {
		return before, 0, err
	}
	fi, err = dir.Stat()
	if err != nil {
		return before, 0, err
	}
	after = fi.Mode()
	if after.Perm()&0022 != 0 {
		return before, after, fmt.Errorf("mode %04o still allows group/other writes", after.Perm())
	}
	return before, after, nil
}

// The bind mount is the only permitted mount boundary. Pin the existing
// objects and validate the whole chain before removing any permission bits.
func repairDiagnosticStorage(root string) error {
	shared := false
	if root == "/app/logs" {
		var err error
		shared, err = extensionlogs.WindowsLogBind()
		if err != nil {
			return err
		}
	}
	type target struct {
		name   string
		mask   uint32
		fd     int
		before unix.Stat_t
	}
	paths := []target{
		{name: root, mask: 0755},
		{name: "client", mask: 0755},
		{name: ".diagnostic-receipts", mask: 0700},
		{name: "journal.sqlite", mask: 0600},
	}
	if root == extensionlogs.DockerStore {
		paths[0].mask = 0700
	}
	parent := unix.AT_FDCWD
	for i := range paths {
		p := &paths[i]
		how := unix.OpenHow{
			Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_DIRECTORY,
			Resolve: unix.RESOLVE_NO_SYMLINKS,
		}
		if i > 0 {
			how.Resolve |= unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV
		}
		journal := i == len(paths)-1
		if journal {
			// Reject special files before open, then verify the opened inode below.
			var st unix.Stat_t
			if err := unix.Fstatat(parent, p.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if err == unix.ENOENT {
					paths = paths[:i]
					break
				}
				return fmt.Errorf("%s: %w", p.name, err)
			}
			if st.Mode&unix.S_IFMT != unix.S_IFREG {
				return fmt.Errorf("%s: expected a regular file", p.name)
			}
			how.Flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_NOCTTY
		}
		fd, err := unix.Openat2(parent, p.name, &how)
		if err == unix.ENOENT && i > 0 && !journal {
			paths = paths[:i]
			break
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		defer unix.Close(fd)
		p.fd = fd
		if err = unix.Fstat(fd, &p.before); err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		if err := checkDiagnosticAccess(&p.before, p.mask); !shared && err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		if journal {
			if err = checkDiagnosticJournal(fd, &p.before); err != nil {
				return fmt.Errorf("%s: %w", p.name, err)
			}
		}
		parent = fd
	}
	parent = unix.AT_FDCWD
	for _, p := range paths {
		var current unix.Stat_t
		if err := unix.Fstatat(parent, p.name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
		if current.Dev != p.before.Dev || current.Ino != p.before.Ino || current.Uid != p.before.Uid || current.Mode != p.before.Mode || current.Nlink != p.before.Nlink {
			return fmt.Errorf("%s: storage changed during inspection", p.name)
		}
		if shared {
			parent = p.fd
			continue
		}
		before := current.Mode & 0777
		after := before & p.mask
		if before != after {
			if err := unix.Fchmod(p.fd, after); err != nil {
				return fmt.Errorf("%s: %w", p.name, err)
			}
			if err := unix.Fstat(p.fd, &current); err != nil {
				return fmt.Errorf("%s: %w", p.name, err)
			}
			if current.Mode&0777 != after {
				return fmt.Errorf("%s: storage did not apply mode %04o", p.name, after)
			}
		}
		fmt.Printf("diagnostic storage %s: %04o -> %04o\n", p.name, before, after)
		parent = p.fd
	}
	if shared {
		fmt.Println("Windows shared diagnostic files verified. Host ACLs control access. No chmod needed.")
	}
	return nil
}

func checkDiagnosticAccess(st *unix.Stat_t, mask uint32) error {
	if st.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("expected service UID %d, found UID %d", os.Geteuid(), st.Uid)
	}
	owner := mask & 0700
	if st.Mode&07000 != 0 || st.Mode&owner != owner {
		return fmt.Errorf("expected owner mode %04o and no special bits", owner)
	}
	return nil
}

// Inspect the pinned file without opening SQLite or creating sidecars.
// Match the TIK8 application ID and rollback-journal formats used by extensionlogs.
func checkDiagnosticJournal(fd int, st *unix.Stat_t) error {
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return fmt.Errorf("expected a regular file with one link")
	}
	var header [100]byte
	n, err := unix.Pread(fd, header[:], 0)
	if err != nil {
		return err
	}
	pageSize := int64(binary.BigEndian.Uint16(header[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	pages := int64(binary.BigEndian.Uint32(header[28:32]))
	version := binary.BigEndian.Uint32(header[60:64])
	if n != len(header) || string(header[:16]) != "SQLite format 3\x00" || header[18] != 1 || header[19] != 1 ||
		string(header[68:72]) != "TIK8" || (version != 2 && version != 3) ||
		pageSize < 512 || pageSize&(pageSize-1) != 0 || pages < 2 || st.Size != pages*pageSize {
		return fmt.Errorf("unrecognized, incomplete or WAL receipt database")
	}
	return nil
}
