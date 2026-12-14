package extensionlogs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestUnifiedReadEmptySQLiteHeader(t *testing.T) {
	s := New(newPrivateStoreDir(t))
	path, err := s.receiptJournal(Policy{}).path(true)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("VACUUM"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if before.Size() == 0 {
		t.Fatal("missing SQLite header")
	}
	page, err := s.ReadUnified(context.Background(), Filter{}, 50, "")
	if err != nil || len(page.Entries) != 0 {
		t.Fatalf("initial list: %+v %v", page, err)
	}
	after, _ := os.Stat(path)
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("list modified the journal")
	}
	if _, err = s.AppendReceipt(context.Background(), 1, receiptFixtureMeta(), receiptFixtureBatch(77, receiptFixtureEvent(1, fixtureTime))); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticUnlimitedAndIndependentLimits(t *testing.T) {
	for _, raw := range []string{`{"enabled":true,"retention_days":0,"max_gb":0}`, `{"enabled":true,"retention_days":0,"max_size":3,"max_unit":"MB"}`, `{"enabled":true,"retention_days":60,"max_size":0,"max_unit":"TB"}`} {
		s := New(newPrivateStoreDir(t))
		var p Policy
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPolicy(p); err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 1, 2, 16, 0, 0, 0, time.UTC)
		s.now = func() time.Time { return now }
		ctx := context.Background()
		m := receiptFixtureMeta()
		legacyOwnedRecord(t, s, 19, m, "settings.saved", now)
		if _, err := s.AppendReceipt(ctx, 19, m, receiptFixtureBatch(77, receiptFixtureEvent(1, fixtureTime))); err != nil {
			t.Fatal(err)
		}
		now = now.Add(30 * 24 * time.Hour)
		if err := s.Sweep(); err != nil {
			t.Fatal(err)
		}
		page, err := s.ReadUnified(ctx, Filter{}, 1, "")
		if err != nil || len(page.Entries) != 1 || page.Next == "" {
			t.Fatalf("%s lost rows %+v: %v", raw, page, err)
		}
		if rows, err := s.ExportReceipts(ctx, Filter{}, page.Snapshot); err != nil || len(rows) != 2 {
			t.Fatal(len(rows), err)
		}
		if !s.nextSweep.After(now) {
			t.Fatalf("busy-loop at zero age: %v", s.nextSweep)
		}
		if err := s.SetPolicy(Policy{Enabled: true, RetentionDays: 2}); err != nil {
			t.Fatal(err)
		}
		if rows, err := s.ExportReceipts(ctx, Filter{}, ""); err != nil || len(rows) != 0 {
			t.Fatal(len(rows), err)
		}
		if _, err := s.ReadUnified(ctx, Filter{}, 1, page.Next); !errors.Is(err, ErrCursor) {
			t.Fatal(err)
		}
	}
}

func TestDiagnosticCapacityUnitsAndBounds(t *testing.T) {
	for unit, factor := range map[string]int64{"KB": 1000, "MB": 1000000, "GB": 1000000000, "TB": 1000000000000} {
		p := Policy{Enabled: true, RetentionDays: 365, MaxSize: 3, MaxUnit: unit}
		s := New(newPrivateStoreDir(t))
		if err := s.SetPolicy(p); err != nil {
			t.Fatal(err)
		}
		got, err := New(s.dir).EffectivePolicy()
		if err != nil || got != p || s.receiptJournal(got).physicalCap != 3*factor {
			t.Fatalf("%s: %+v %v", unit, got, err)
		}
	}
	for _, raw := range []string{`{}`, `{"max_gb":0}`, `{"retention_days":0}`, `{"enabled":null,"retention_days":0,"max_gb":0}`, `{"retention_days":0,"max_gb":null}`, `{"retention_days":0,"max_size":0,"max_unit":"??"}`, `{"retention_days":0,"max_size":1,"max_unit":"KB","max_gb":2}`, `{"retention_days":0,"max_size":9223373,"max_unit":"TB"}`, `{"retention_days":106752,"max_gb":0}`, `{"retention_days":0,"max_gb":-1}`} {
		var p Policy
		if json.Unmarshal([]byte(raw), &p) == nil {
			t.Fatalf("accepted invalid policy %s", raw)
		}
	}
}
