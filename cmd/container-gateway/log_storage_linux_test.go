package main

import (
	"os"
	"path/filepath"
	"testing"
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
