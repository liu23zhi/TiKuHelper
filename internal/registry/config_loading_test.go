package registry

import (
	"os"
	"strings"
	"testing"
)

func TestSQLDSNIsOnlyDatabaseConfiguration(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("config.yaml", []byte("mysql: wrong\nlimit: ["), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ input, driver, path string }{
		{"", "sqlite", "tiku.db"},
		{"sqlite:data/tiku.db", "sqlite", "data/tiku.db"},
		{"sqlite:/tmp/fixture.db", "sqlite", "/tmp/fixture.db"},
		{"file:test.db?mode=rw", "sqlite", "file:test.db?mode=rw"},
		{":memory:", "sqlite", ":memory:"},
		{"a:s@tcp(localhost:3306)/tiku", "mysql", ""},
		{"root@unix(/var/run/socket)/tiku", "mysql", ""},
		{"postgres://tiku:p%40ss@localhost:5432/tiku", "postgres", ""},
		{"postgresql://tiku@localhost:5432/tiku", "postgres", ""},
	} {
		t.Setenv("TIKU_BUNDLED", "")
		t.Setenv("SQL_DSN", tc.input)
		c, err := ConfigWithError()
		if err != nil || c.Database.Driver != tc.driver || c.Database.Path != tc.path {
			t.Fatalf("%q %v", tc.input, err)
		}
		if tc.driver == "mysql" && !strings.Contains(c.Database.DSN, "parseTime=true") {
			t.Error("missing parseTime")
		}
	}
	t.Setenv("TIKU_BUNDLED", "1")
	t.Setenv("SQL_DSN", "")
	if c, e := ConfigWithError(); e != nil || c.Database.Path != "data/tiku.db" {
		t.Fatal("missing persistent default")
	}
	for _, dsn := range []string{"sqlite:", "oops", "user:NEVERPRINT@tcp(/bad", "postgres://user:NEVERPRINT@localhost", "http://NEVERPRINT/test", "file:%ZZ"} {
		t.Setenv("SQL_DSN", dsn)
		if _, e := ConfigWithError(); e == nil || strings.Contains(e.Error(), "NEVERPRINT") {
			t.Errorf("expected sanitised error for %q: %v", dsn, e)
		}
	}
}
