package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestS04InvalidModePrecedesDB(t *testing.T) {
	if os.Getenv("S04_INVALID_MODE_CHILD") == "1" {
		main()
		return
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestS04InvalidModePrecedesDB$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "S04_INVALID_MODE_CHILD=1", "TIKU_APP_MODE=invalid", "SQL_DSN=")
	if err := cmd.Run(); err == nil {
		t.Fatal("invalid mode accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "tiku.db")); !os.IsNotExist(err) {
		t.Fatal("invalid mode reached DB init")
	}
}
