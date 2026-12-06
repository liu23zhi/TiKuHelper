package main

import (
	"fmt"
	"os"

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
