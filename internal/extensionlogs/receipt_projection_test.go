package extensionlogs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func projectionFixtureFiles(t *testing.T, dir string) map[string][]DiagnosticReceiptRow {
	t.Helper()
	files := make(map[string][]DiagnosticReceiptRow)
	err := filepath.WalkDir(dir, func(path string, item fs.DirEntry, err error) error {
		if err != nil || !item.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") {
			return err
		}
		if !strings.HasPrefix(item.Name(), "receipt_") && !strings.HasPrefix(item.Name(), "migrated_") {
			return nil
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		defer input.Close()
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		lines := bufio.NewScanner(input)
		for lines.Scan() {
			var row DiagnosticReceiptRow
			if err := json.Unmarshal(lines.Bytes(), &row); err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = append(files[filepath.ToSlash(rel)], row)
		}
		if files[filepath.ToSlash(rel)] == nil {
			t.Errorf("projected an empty file: %s", rel)
		}
		st, err := input.Stat()
		if err != nil {
			return err
		}
		if st.Mode().Perm()&0077 != 0 {
			t.Errorf("projection is not owner-private: %s", rel)
		}
		return lines.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestReceiptProjectionThreeModesReplayAndLateEvent(t *testing.T) {
	ctx := context.Background()
	s := New(t.TempDir())
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	now := start
	s.now = func() time.Time { return now }
	base := receiptFixtureMeta()
	base.Mode = ModeExtension
	if _, err := s.Start(42, base); err != nil {
		t.Fatal(err)
	}
	if files := projectionFixtureFiles(t, s.dir); len(files) != 0 {
		t.Fatal("start without a recorded event wrote a file", files)
	}
	browser, exam, browser2 := base, base, base
	browser.Mode, browser.BrowserID = ModeBrowser, "isolated:browser-one"
	browser2.Mode, browser2.BrowserID = ModeBrowser, "isolated:browser-two"
	exam.Mode = ModeExam
	first := receiptFixtureBatch(512, receiptFixtureEvent(1, "2026-01-02T09:00:00.000Z"))
	for _, meta := range []Session{base, browser, browser2, exam} {
		proof, err := s.AppendReceipt(ctx, 42, meta, first)
		if err != nil {
			t.Fatal(err)
		}
		replay, err := s.AppendReceipt(ctx, 42, meta, first)
		if err != nil || !reflect.DeepEqual(proof, replay) {
			t.Fatal("projection changed canonical replay", err)
		}
	}
	now = now.Add(time.Hour)
	late := receiptFixtureBatch(513, receiptFixtureEvent(2, "2026-01-02T08:00:00.000Z"))
	if _, err := s.AppendReceipt(ctx, 42, base, late); err != nil {
		t.Fatal(err)
	}
	files := projectionFixtureFiles(t, s.dir)
	if len(files) != 4 {
		t.Fatalf("got %d projected scopes, want 4", len(files))
	}
	modes := map[string]int{}
	host := "h" + receiptKey("device", browser.DeviceID)
	for path, rows := range files {
		first := rows[0]
		modes[first.Mode]++
		dirs := map[string]string{ModeExtension: plainDir, ModeBrowser: browserDir + "/" + host, ModeExam: examDir}
		if !strings.HasPrefix(path, dirs[first.Mode]+"/") || !strings.Contains(filepath.Base(path), "_u42_m"+first.Mode) ||
			!strings.Contains(path, base.LaunchID) || strings.Contains(path, browser.BrowserID) {
			t.Fatalf("wrong route or filename: %s", path)
		}
		if first.DeviceID != maskedDiagnosticID(receiptKey("device", base.DeviceID)) || first.UserID != 42 || first.LaunchID != base.LaunchID {
			t.Fatalf("wrong projection metadata: %+v", first)
		}
		if first.Mode == ModeExtension {
			if len(rows) != 2 || rows[0].Time != late.Entries[0].Time || rows[1].Time != "2026-01-02T09:00:00.000Z" ||
				rows[0].ReceivedAt != journalTime(now.UnixMilli()) || rows[1].ReceivedAt != journalTime(start.UnixMilli()) ||
				!rows[0].ClockRegressed || rows[1].ClockRegressed {
				t.Fatalf("delivery order replaced event time or lost a clock: %+v", rows)
			}
		} else if len(rows) != 1 {
			t.Fatalf("retry duplicated file rows: %s (%d)", path, len(rows))
		}
	}
	if !reflect.DeepEqual(modes, map[string]int{ModeExtension: 1, ModeBrowser: 2, ModeExam: 1}) {
		t.Fatal("mode routing:", modes)
	}
	canonical, _, err := s.ReadReceipts(ctx, Filter{}, 20, "")
	if err != nil || len(canonical) != 5 {
		t.Fatalf("projection reentered canonical reads: count=%d err=%v", len(canonical), err)
	}
}

func TestReceiptProjectionRejectsLinkedDestinationsWithoutLosingProof(t *testing.T) {
	ctx := context.Background()
	s := New(t.TempDir())
	if err := os.Mkdir(filepath.Join(s.dir, "client"), 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(s.dir, examDir)); err != nil {
		t.Skip("symlink fixture unavailable:", err)
	}
	meta := receiptFixtureMeta()
	meta.Mode = ModeExam
	first := receiptFixtureBatch(615, receiptFixtureEvent(1, fixtureTime))
	p1, err := s.AppendReceipt(ctx, 42, meta, first)
	if err != nil || p1.Stored != 1 {
		t.Fatal("optional projection rejected a durable receipt", p1, err)
	}
	replay, err := s.AppendReceipt(ctx, 42, meta, first)
	if err != nil || !reflect.DeepEqual(p1, replay) {
		t.Fatal("projection failure invalidated canonical replay", err)
	}
	if err := s.Sweep(); !errors.Is(err, ErrReceiptPath) {
		t.Fatal("unsafe destination did not surface a maintenance error", err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("projector followed a linked directory", entries, err)
	}
}

func TestReceiptProjectionObeysAvailableHeadroomWithoutRetiringCanonicalPayload(t *testing.T) {
	ctx := context.Background()
	s := New(t.TempDir())
	if err := s.SetPolicy(Policy{true, 7, 1}); err != nil {
		t.Fatal(err)
	}
	meta := receiptFixtureMeta()
	batch := receiptFixtureBatch(620, receiptFixtureEvent(1, fixtureTime))
	first, err := s.AppendReceipt(ctx, 42, meta, batch)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := projectionFixtureFiles(t, s.dir)
	if len(fixtures) != 1 {
		t.Fatalf("expected initial file before reducing headroom: %d", len(fixtures))
	}
	var projectionBytes int64
	for path := range fixtures {
		info, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		projectionBytes += info.Size()
	}
	bytes, err := s.receiptJournal(Policy{true, 7, 1}).physicalSize()
	if err != nil {
		t.Fatal(err)
	}
	originalUnit := s.unitBytes
	s.unitBytes = bytes + projectionBytes/2
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if projected := projectionFixtureFiles(t, s.dir); len(projected) != 0 {
		t.Fatal("projection exceeded headroom", projected)
	}
	rows, _, err := s.ReadReceipts(ctx, Filter{}, 10, "")
	if err != nil || len(rows) != 1 {
		t.Fatal("canonical payload was removed to provide projection space", rows, err)
	}
	replayed, err := s.AppendReceipt(ctx, 42, meta, batch)
	if err != nil || !reflect.DeepEqual(first, replayed) {
		t.Fatal("reducing headroom changed replay", err)
	}
	s.unitBytes = originalUnit
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if got := projectionFixtureFiles(t, s.dir); !reflect.DeepEqual(got, fixtures) {
		t.Fatal("restored headroom could not regenerate data", got)
	}
}

func TestReceiptProjectionSegmentsColdRepairAndExpiry(t *testing.T) {
	ctx := context.Background()
	s := New(t.TempDir())
	s.segmentBytes = 1 // force rotation at row boundaries, never empty output
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	now := start
	s.now = func() time.Time { return now }
	base := receiptFixtureMeta()
	if _, err := s.AppendReceipt(ctx, 42, base, receiptFixtureBatch(520, receiptFixtureEvent(1, "2026-01-02T09:00:00.000Z"))); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if _, err := s.AppendReceipt(ctx, 42, base, receiptFixtureBatch(521, receiptFixtureEvent(2, "2026-01-02T10:00:00.000Z"))); err != nil {
		t.Fatal(err)
	}
	files := projectionFixtureFiles(t, s.dir)
	if len(files) != 2 {
		t.Fatalf("size rotation produced %d segments, want 2", len(files))
	}
	for file := range files {
		if err := os.Remove(filepath.Join(s.dir, filepath.FromSlash(file))); err != nil {
			t.Fatal(err)
		}
	}
	reopened := New(s.dir)
	reopened.segmentBytes = s.segmentBytes
	reopened.now = s.now
	if err := reopened.Sweep(); err != nil {
		t.Fatal(err)
	}
	if got := projectionFixtureFiles(t, s.dir); !reflect.DeepEqual(got, files) {
		t.Fatal("cold repair could not reconstruct files", got)
	}
	now = start.Add(7 * 24 * time.Hour)
	if err := reopened.Sweep(); err != nil {
		t.Fatal(err)
	}
	files = projectionFixtureFiles(t, s.dir)
	if len(files) != 1 {
		t.Fatalf("expiry did not remove older projection: %d files", len(files))
	}
	for _, rows := range files {
		if len(rows) != 1 || rows[0].Time != "2026-01-02T10:00:00.000Z" {
			t.Fatal("expiry retained wrong row", rows)
		}
	}
}

func TestReceiptProjectionMigratesFlatLegacyWithoutSecondIngestion(t *testing.T) {
	s := New(t.TempDir())
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	meta := receiptFixtureMeta()
	meta.Mode, meta.BrowserID = ModeBrowser, "legacy:safe-browser"
	legacyOwnedRecord(t, s, 29, meta, "sync.failed", now.Add(-time.Hour))
	var old string
	for name := range s.files {
		old = filepath.Join(s.dir, legacyDir, filepath.Base(name))
		if err := os.MkdirAll(filepath.Dir(old), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(s.dir, name), old); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	files := projectionFixtureFiles(t, s.dir)
	if len(files) != 1 {
		t.Fatalf("want exactly one migrated projection, got %d", len(files))
	}
	for path, rows := range files {
		if !strings.HasPrefix(path, browserDir+"/h"+receiptKey("device", meta.DeviceID)+"/migrated_") ||
			len(rows) != 1 || rows[0].Mode != ModeBrowser || rows[0].BrowserID != maskedDiagnosticID(receiptKey("browser", meta.BrowserID)) ||
			rows[0].LaunchID != meta.LaunchID || rows[0].UserID != 29 {
			t.Fatal("legacy scope was lost during projection", path, rows)
		}
	}
	after, err := os.ReadFile(old)
	if err != nil || string(after) != string(raw) {
		t.Fatal("legacy source was moved or rewritten", err)
	}
	rows, _, err := s.ReadReceipts(context.Background(), Filter{}, 20, "")
	if err != nil || len(rows) != 1 {
		t.Fatal("legacy copy replayed back into canonical results", len(rows), err)
	}
}
