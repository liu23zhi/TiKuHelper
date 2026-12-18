package manager

import (
	"os"
	"strings"
	"testing"
)

func TestStrictConfigLoadBeforeDatabasePreservesError(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("SQL_DSN", "postgres://test:NEVER_PRINT@localhost")
	m, err := CreateManager()
	if m != nil || err == nil || strings.Contains(err.Error(), "NEVER_PRINT") || !strings.HasPrefix(err.Error(), "load configuration: ") {
		t.Fatal("unsafe configuration failure", err)
	}
	if _, e := os.Stat("tiku.db"); !os.IsNotExist(e) {
		t.Fatal("silent fallback to SQLite")
	}
}
