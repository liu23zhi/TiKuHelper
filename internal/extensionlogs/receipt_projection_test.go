package extensionlogs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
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
	s := New(privateTempDir(t))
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
	deviceKey := receiptKey("device", base.DeviceID)
	hostDir := browserDir + "/h" + deviceKey
	browser1Key, browser2Key := receiptKey("browser", browser.BrowserID), receiptKey("browser", browser2.BrowserID)
	segment := "_s" + base.LaunchID + "_p00000001.jsonl"
	wantNames := map[string]Filter{
		plainDir + "/receipt_u42_mextension_dh" + deviceKey + segment:                           {Mode: ModeExtension},
		examDir + "/receipt_u42_mnative_exam_dh" + deviceKey + segment:                          {Mode: ModeExam},
		hostDir + "/receipt_u42_mnative_browser_dh" + deviceKey + "_bh" + browser1Key + segment: {Mode: ModeBrowser, BrowserID: "h:" + browser1Key},
		hostDir + "/receipt_u42_mnative_browser_dh" + deviceKey + "_bh" + browser2Key + segment: {Mode: ModeBrowser, BrowserID: "h:" + browser2Key},
	}
	for path, rows := range files {
		first := rows[0]
		modes[first.Mode]++
		filter, ok := wantNames[path]
		if !ok {
			t.Fatalf("filename did not locate its full pseudonymous scope: %s", path)
		}
		filter.UserID, filter.DeviceID, filter.LaunchID = 42, "h:"+deviceKey, base.LaunchID
		byName, cursor, err := s.ReadReceipts(ctx, filter, 20, "")
		if err != nil || cursor != "" || !reflect.DeepEqual(byName, rows) {
			t.Fatalf("scope encoded by filename did not select the matching rows: %s, %v", path, err)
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
	s := New(privateTempDir(t))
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

func TestReceiptProjectionIsolatesUnsafeSiblingDuringWriteAndExpiry(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	for _, cold := range []bool{true, false} {
		name := "expiry with a previously materialized file"
		if cold {
			name = "first write with an unsafe sibling"
		}
		t.Run(name, func(t *testing.T) {
			s := New(privateTempDir(t))
			now := start
			s.now = func() time.Time { return now }
			base := receiptFixtureMeta()
			base.Mode = ModeExtension
			exam := base
			exam.Mode = ModeExam
			browser := base
			browser.Mode, browser.BrowserID = ModeBrowser, "isolated:surviving-browser"
			batch := receiptFixtureBatch(655, receiptFixtureEvent(1, fixtureTime))
			appendMode := func(meta Session) {
				t.Helper()
				proof, err := s.AppendReceipt(ctx, 42, meta, batch)
				if err != nil || proof.Stored != 1 {
					t.Fatalf("canonical %s receipt failed: %+v, %v", meta.Mode, proof, err)
				}
			}
			assertModes := func(want map[string]int) {
				t.Helper()
				got := map[string]int{}
				for _, rows := range projectionFixtureFiles(t, s.dir) {
					for _, row := range rows {
						got[row.Mode]++
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("projected rows by mode: got %v, want %v", got, want)
				}
			}
			if !cold {
				appendMode(base)
				assertModes(map[string]int{ModeExtension: 1})
			}
			outside := t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			linked := filepath.Join(s.dir, examDir)
			if err := os.MkdirAll(filepath.Dir(linked), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, linked); err != nil {
				t.Skip("symlink fixture unavailable:", err)
			}
			if cold {
				appendMode(exam)
				appendMode(base)
				assertModes(map[string]int{ModeExtension: 1})
			} else {
				now = start.Add(time.Hour)
				appendMode(exam)
				appendMode(browser)
				now = start.Add(7 * 24 * time.Hour)
			}
			if err := s.Sweep(); !errors.Is(err, ErrReceiptPath) {
				t.Fatalf("maintenance hid unsafe sibling: %v", err)
			}
			if cold {
				assertModes(map[string]int{ModeExtension: 1})
			} else {
				rows, _, err := s.ReadReceipts(ctx, Filter{Mode: ModeExtension}, 10, "")
				if err != nil || len(rows) != 0 {
					t.Fatalf("expiry did not remove canonical extension row: %d, %v", len(rows), err)
				}
				assertModes(map[string]int{ModeBrowser: 1})
			}
			entries, err := os.ReadDir(outside)
			contents, readErr := os.ReadFile(filepath.Join(outside, "keep.txt"))
			if err != nil || readErr != nil || len(entries) != 1 || string(contents) != "unrelated" {
				t.Fatalf("unsafe target was changed: %d entries, %v, %v", len(entries), err, readErr)
			}
			if err := os.Remove(linked); err != nil {
				t.Fatal(err)
			}
			if err := s.Sweep(); err != nil {
				t.Fatalf("repaired directory was still blocked: %v", err)
			}
			if cold {
				assertModes(map[string]int{ModeExtension: 1, ModeExam: 1})
			} else {
				assertModes(map[string]int{ModeBrowser: 1, ModeExam: 1})
			}
		})
	}
}

func TestReceiptProjectionDoesNotFollowLinkedBrowserRoot(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
	out := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(out, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(s.dir, browserDir)
	if err := os.MkdirAll(filepath.Dir(linked), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, linked); err != nil {
		t.Skip("symlink fixture unavailable:", err)
	}
	plain := receiptFixtureMeta()
	plain.Mode = ModeExtension
	browser := plain
	browser.Mode, browser.BrowserID = ModeBrowser, "isolated:linked-browser"
	for _, meta := range []Session{plain, browser} {
		proof, err := s.AppendReceipt(ctx, 42, meta, receiptFixtureBatch(668, receiptFixtureEvent(1, fixtureTime)))
		if err != nil || proof.Stored != 1 {
			t.Fatalf("linked browser root blocked canonical %s receipt: %v", meta.Mode, err)
		}
	}
	if err := s.Sweep(); !errors.Is(err, ErrReceiptPath) {
		t.Fatalf("maintenance hid linked browser root: %v", err)
	}
	files := projectionFixtureFiles(t, s.dir)
	if len(files) != 1 {
		t.Fatalf("only the plain destination should be written: %v", files)
	}
	for _, rows := range files {
		if len(rows) != 1 || rows[0].Mode != ModeExtension {
			t.Fatalf("wrong surviving mode: %v", rows)
		}
	}
	contents, err := os.ReadFile(out)
	if err != nil || string(contents) != "unrelated" {
		t.Fatal("linked file was changed", err)
	}
	if err := os.Remove(linked); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(); err != nil || len(projectionFixtureFiles(t, s.dir)) != 2 {
		t.Fatal("repaired browser directory did not recover its view", err)
	}
}

func TestReceiptProjectionDoesNotGrowWithUncountedRealDirectory(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
	if err := s.SetPolicy(Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}); err != nil {
		t.Fatal(err)
	}
	exam := receiptFixtureMeta()
	exam.Mode = ModeExam
	plain := exam
	plain.Mode = ModeExtension
	batch := receiptFixtureBatch(672, receiptFixtureEvent(1, fixtureTime))
	if _, err := s.AppendReceipt(ctx, 42, exam, batch); err != nil {
		t.Fatal(err)
	}
	before := projectionFixtureFiles(t, s.dir)
	if len(before) != 1 {
		t.Fatalf("fixture needs existing exam projection: %v", before)
	}
	linked := filepath.Join(s.dir, examDir)
	if err := os.Chmod(linked, 0770); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(linked); err != nil || st.Mode().Perm()&0020 == 0 {
		t.Skip("fixture cannot make a real directory untrusted for this filesystem")
	}
	if err := s.Sweep(); !errors.Is(err, ErrReceiptPath) {
		t.Fatalf("maintenance did not report uncounted directory: %v", err)
	}
	proof, err := s.AppendReceipt(ctx, 42, plain, batch)
	if err != nil || proof.Stored != 1 {
		t.Fatal("uncounted projection bytes must not reject a canonical write", err)
	}
	if got := projectionFixtureFiles(t, s.dir); !reflect.DeepEqual(got, before) {
		t.Fatalf("view grew or changed while resident bytes were uncounted: %d -> %d files", len(before), len(got))
	}
	if err := os.Chmod(linked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(); err != nil || len(projectionFixtureFiles(t, s.dir)) != 2 {
		t.Fatal("healthy views did not resume after budget was known", err)
	}
}

func TestReceiptProjectionObeysAvailableHeadroomWithoutRetiringCanonicalPayload(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
	if err := s.SetPolicy(Policy{Enabled: true, RetentionDays: 7, MaxSize: 1}); err != nil {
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
	bytes, err := s.receiptJournal(Policy{Enabled: true, RetentionDays: 7, MaxSize: 1}).physicalSize()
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

func TestReceiptProjectionRebuildsAfterPruningExpiredViewWithinOneSweep(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	now := start
	s.now = func() time.Time { return now }
	if err := s.SetPolicy(Policy{Enabled: true, RetentionDays: 7, MaxSize: 1}); err != nil {
		t.Fatal(err)
	}
	old, live := receiptFixtureMeta(), receiptFixtureMeta()
	old.LaunchID, live.LaunchID = receiptFixtureID(630), receiptFixtureID(631)
	if _, err := s.AppendReceipt(ctx, 42, old, receiptFixtureBatch(632, receiptFixtureEvent(1, fixtureTime))); err != nil {
		t.Fatal(err)
	}
	now = start.Add(12 * time.Hour)
	liveBatch := receiptFixtureBatch(633, receiptFixtureEvent(1, fixtureTime))
	liveProof, err := s.AppendReceipt(ctx, 42, live, liveBatch)
	if err != nil {
		t.Fatal(err)
	}
	var livePath, expiredPath string
	for path, rows := range projectionFixtureFiles(t, s.dir) {
		if len(rows) != 1 {
			t.Fatalf("expected one row per launch, got %d", len(rows))
		}
		switch rows[0].LaunchID {
		case old.LaunchID:
			expiredPath = filepath.Join(s.dir, filepath.FromSlash(path))
		case live.LaunchID:
			livePath = filepath.Join(s.dir, filepath.FromSlash(path))
		default:
			t.Fatal("unexpected fixture launch")
		}
	}
	liveRaw, err := os.ReadFile(livePath)
	if err != nil || len(liveRaw) == 0 {
		t.Fatalf("live projection was not seeded: %v", err)
	}
	expiredInfo, err := os.Stat(expiredPath)
	if err != nil || expiredInfo.Size() != int64(len(liveRaw)) {
		t.Fatalf("fixture must have equal-sized old and live views: %v", err)
	}
	if err := os.Remove(livePath); err != nil {
		t.Fatal(err)
	}
	cold := New(s.dir)
	cold.now = s.now
	shorter := Policy{Enabled: true, RetentionDays: 1, MaxSize: 1}
	journal := cold.receiptJournal(shorter)
	journalBytes, err := journal.physicalSize()
	if err != nil {
		t.Fatal(err)
	}
	cold.unitBytes = journalBytes + int64(len(liveRaw)) // room for exactly one view
	now = start.Add(24 * time.Hour)
	if err := cold.SetPolicy(shorter); err != nil {
		t.Fatal(err)
	}
	if got, err := journal.physicalSize(); err != nil || got != journalBytes {
		t.Fatalf("fixture journal size changed before the projection pass: %d, %v", got, err)
	}
	if _, err := os.Stat(expiredPath); err != nil {
		t.Fatalf("expired view must still occupy headroom before the sweep: %v", err)
	}
	if err := cold.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(expiredPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired file remains after the sweep: %v", err)
	}
	if got, err := os.ReadFile(livePath); err != nil || !bytes.Equal(got, liveRaw) {
		t.Fatalf("one sweep must rebuild the still-live view after reclaiming expired view bytes: %v", err)
	}
	rows, _, err := cold.ReadReceipts(ctx, Filter{}, 10, "")
	if err != nil || len(rows) != 1 || rows[0].LaunchID != live.LaunchID {
		t.Fatalf("unexpected canonical rows after projection repair: count=%d err=%v", len(rows), err)
	}
	replayed, err := cold.AppendReceipt(ctx, 42, live, liveBatch)
	if err != nil || !reflect.DeepEqual(replayed, liveProof) {
		t.Fatalf("rebuilding the view changed the durable confirmation: %v", err)
	}
	before, err := os.Stat(livePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := cold.Sweep(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(livePath)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("next sweep rewrote an unchanged live view: %v", err)
	}
}

func TestReceiptProjectionSegmentsColdRepairAndExpiry(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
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
	ctx := context.Background()
	s := New(privateTempDir(t))
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	const owner = 29
	meta := receiptFixtureMeta()
	// Deliberately reuse the source device and launch text in all three
	// archives. Mode remains part of each resulting scope.
	scopes := []Session{meta, meta, meta}
	scopes[1].Mode, scopes[1].BrowserID = ModeBrowser, "legacy:safe-browser"
	scopes[2].Mode = ModeExam
	for i, scope := range scopes {
		legacyOwnedRecord(t, s, owner, scope, "sync.failed", now.Add(-time.Duration(i+1)*time.Hour))
	}
	if len(s.files) != len(scopes) {
		t.Fatalf("expected three independent archive segments, got %d", len(s.files))
	}
	type source struct {
		name string
		raw  []byte
		info os.FileInfo
	}
	sources := make(map[string]source)
	for name, seg := range s.files {
		old := filepath.Join(legacyDir, filepath.Base(name))
		path := filepath.Join(s.dir, old)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(s.dir, name), path); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		sources[seg.key.mode] = source{old, raw, info}
	}
	cold := New(s.dir)
	cold.now = s.now
	if err := cold.Sweep(); err != nil {
		t.Fatal(err)
	}
	files := projectionFixtureFiles(t, cold.dir)
	if len(files) != len(scopes) {
		t.Fatalf("want three independent migrated views, got %d", len(files))
	}
	deviceKey := receiptKey("device", meta.DeviceID)
	for _, scope := range scopes {
		src := sources[scope.Mode]
		sourceID := sha256.Sum256([]byte(src.name))
		dir, browserPart, browserAlias := plainDir, "", ""
		switch scope.Mode {
		case ModeBrowser:
			key := receiptKey("browser", scope.BrowserID)
			dir, browserPart, browserAlias = browserDir+"/h"+deviceKey, "_bh"+key, "h:"+key
		case ModeExam:
			dir = examDir
		}
		wantPath := fmt.Sprintf("%s/migrated_u29_m%s_dh%s%s_s%s_f%x_p00000001.jsonl",
			dir, scope.Mode, deviceKey, browserPart, scope.LaunchID, sourceID[:12])
		rows := files[wantPath]
		if len(rows) != 1 || rows[0].Mode != scope.Mode || rows[0].BrowserID != browserAlias ||
			rows[0].LaunchID != scope.LaunchID || rows[0].DeviceID != "h:"+deviceKey || rows[0].UserID != owner {
			t.Fatalf("legacy scope %s was lost during projection: rows=%d", scope.Mode, len(rows))
		}
		byName, cursor, err := cold.ReadReceipts(ctx, Filter{UserID: owner, Mode: scope.Mode,
			DeviceID: "h:" + deviceKey, BrowserID: browserAlias, LaunchID: scope.LaunchID}, 20, "")
		if err != nil || cursor != "" || !reflect.DeepEqual(byName, rows) {
			t.Fatalf("migrated filename did not select its original %s scope: %v", scope.Mode, err)
		}
		path := filepath.Join(s.dir, src.name)
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, src.raw) {
			t.Fatalf("legacy source for %s moved or changed bytes: %v", scope.Mode, err)
		}
		info, err := os.Stat(path)
		if err != nil || !os.SameFile(info, src.info) || !info.ModTime().Equal(src.info.ModTime()) {
			t.Fatalf("legacy source for %s was rewritten: %v", scope.Mode, err)
		}
	}
	rows, _, err := cold.ReadReceipts(ctx, Filter{}, 20, "")
	if err != nil || len(rows) != len(scopes) {
		t.Fatalf("derived views were counted as canonical rows: %d, %v", len(rows), err)
	}
}

func TestReceiptProjectionKeepsOversizeLegacySourceReadable(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	const owner = 29
	meta := receiptFixtureMeta()
	meta.Mode, meta.BrowserID = ModeBrowser, "legacy:safe-large-browser"
	path := filepath.Join(s.dir, legacyDir, filepath.Base(meta.key(owner).segmentName(now.UnixNano())))
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	row := Record{Entry: Entry{Time: now.Add(-time.Minute), Level: "info", Event: "sync.success"},
		Session: meta, UserID: owner, ReceivedAt: now}
	for raw.Len() <= projectionMaxLegacyFile {
		row.Seq++
		if err := enc.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	before := sha256.Sum256(raw.Bytes())
	if err := os.WriteFile(path, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	if views := projectionFixtureFiles(t, s.dir); len(views) != 0 {
		t.Fatalf("oversize legacy source must use compatible reads, not duplicate views: %d", len(views))
	}
	after, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(after) != before {
		t.Fatalf("oversize legacy source changed bytes: %v", err)
	}
	f := Filter{UserID: owner, Mode: ModeBrowser, DeviceID: meta.DeviceID, BrowserID: meta.BrowserID, LaunchID: meta.LaunchID}
	first, next, err := s.ReadReceipts(ctx, f, 1, "")
	if err != nil || next == "" || len(first) != 1 || first[0].Seq != 1 ||
		first[0].BrowserID != maskedDiagnosticID(receiptKey("browser", meta.BrowserID)) || first[0].LaunchID != meta.LaunchID {
		t.Fatalf("oversize source's first filtered page lost its scope: %v", err)
	}
	second, _, err := s.ReadReceipts(ctx, f, 1, next)
	if err != nil || len(second) != 1 || second[0].Seq != 2 || second[0].Session != first[0].Session {
		t.Fatalf("oversize source's next filtered page lost its scope: %v", err)
	}
}

func TestReceiptProjectionPreservesCompleteLegacyTailWithoutLF(t *testing.T) {
	ctx := context.Background()
	const owner = 31
	for _, fixture := range []struct {
		name string
		// A nil override leaves the complete terminal record in place.
		brokenTail []byte
	}{
		{name: "complete JSON at EOF"},
		{name: "torn JSON at EOF", brokenTail: []byte(`{"event":"sync`)},
		{name: "complete JSON missing diagnostic fields", brokenTail: []byte(`{"user_id":31}`)},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			s := New(privateTempDir(t))
			now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
			s.now = func() time.Time { return now }
			meta := receiptFixtureMeta()
			meta.Mode, meta.BrowserID = ModeBrowser, "historical-owned-browser"
			// Arrival order deliberately differs from event-time order.
			legacyOwnedRecord(t, s, owner, meta, "sync.failed", now.Add(-time.Hour))
			legacyOwnedRecord(t, s, owner, meta, "network.offline", now.Add(-2*time.Hour))
			if len(s.files) != 1 {
				t.Fatal("fixture should contain one segment")
			}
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
			if err != nil || !bytes.HasSuffix(raw, []byte("\n")) || bytes.Count(raw, []byte("\n")) != 2 {
				t.Fatal("fixture should contain two complete legacy records", err)
			}
			input := raw[:len(raw)-1]
			want := input
			wantedEvents := []string{"network.offline", "sync.failed"}
			if fixture.brokenTail != nil {
				want = input[:bytes.IndexByte(input, '\n')+1]
				input = append(bytes.Clone(want), fixture.brokenTail...)
				wantedEvents = []string{"sync.failed"}
			}
			if err := os.WriteFile(old, input, 0600); err != nil {
				t.Fatal(err)
			}
			filter := Filter{UserID: owner, Mode: ModeBrowser, DeviceID: meta.DeviceID, BrowserID: meta.BrowserID, LaunchID: meta.LaunchID}
			before, err := s.ReadUnified(ctx, filter, 10, "")
			if fixture.brokenTail == nil {
				// Continue past a preview failure to check that retention does
				// not also delete the valid record.
				if err != nil || len(before.Entries) != 2 {
					t.Errorf("complete legacy EOF row was not readable: rows=%d error=%v", len(before.Entries), err)
				}
			} else if err == nil {
				t.Error("strict read accepted an invalid legacy EOF fragment")
			}
			if err := s.Sweep(); err != nil {
				t.Fatal(err)
			}
			if after, err := os.ReadFile(old); err != nil || !bytes.Equal(after, want) {
				t.Errorf("maintenance rewrote valid original bytes or kept an invalid tail: got=%d want=%d error=%v", len(after), len(want), err)
			}
			reopened := New(s.dir)
			reopened.now = s.now // Keep the synthetic receipt timeline after reopening.
			cold, err := reopened.ReadUnified(ctx, filter, 10, "")
			if err != nil || len(cold.Entries) != len(wantedEvents) {
				t.Errorf("cold historical query lost or duplicated rows: rows=%d want=%d error=%v", len(cold.Entries), len(wantedEvents), err)
			}
			files := projectionFixtureFiles(t, s.dir)
			if len(files) != 1 {
				t.Fatalf("want one derived legacy segment, got %d", len(files))
			}
			for name, rows := range files {
				if !strings.HasPrefix(name, browserDir+"/h"+receiptKey("device", meta.DeviceID)+"/migrated_") ||
					len(rows) != len(wantedEvents) || !reflect.DeepEqual(rows, cold.Entries) {
					t.Fatal("projected rows did not preserve the cold historical scope")
				}
				for i, row := range rows {
					if row.Event != wantedEvents[i] || row.UserID != owner || row.Mode != ModeBrowser ||
						row.DeviceID != maskedDiagnosticID(receiptKey("device", meta.DeviceID)) ||
						row.BrowserID != maskedDiagnosticID(receiptKey("browser", meta.BrowserID)) || row.LaunchID != meta.LaunchID {
						t.Fatal("legacy projection changed event order, mode, device, browser or launch")
					}
				}
				projected, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(name)))
				if err != nil || !bytes.HasSuffix(projected, []byte("\n")) {
					t.Fatal("derived JSONL is missing a final line separator", err)
				}
			}
		})
	}
}

func TestReceiptProjectionProductionSegmentBoundary(t *testing.T) {
	const segmentCap = 4 << 20
	const owner = 42
	const shortEvent, longEvent = "sync.failed", "sync.success" // valid events one byte apart
	s := New(privateTempDir(t))
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	if s.segmentBytes != segmentCap {
		t.Fatalf("production segment limit = %d; want %d", s.segmentBytes, segmentCap)
	}
	meta := receiptFixtureMeta()
	projectedMeta := meta
	projectedMeta.DeviceID = maskedDiagnosticID(receiptKey("device", meta.DeviceID))
	start := now.Add(-12 * time.Hour)
	base := DiagnosticReceiptRow{Session: projectedMeta, UserID: owner, Level: "info", Event: shortEvent,
		Time: start.Format(time.RFC3339Nano), ReceivedAt: now.Format(time.RFC3339Nano)}
	lineSize := func(row DiagnosticReceiptRow) int {
		t.Helper()
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		return len(raw) + 1 // include the JSONL newline
	}
	// With whole-second times the timestamp fields have fixed widths. Fit
	// short rows first, then lengthen one event for each remaining byte.
	// Source sequence 1 sorts last by event time, after the full first part.
	firstRows, used := 0, 0
	for {
		row := base
		row.Seq = int64(firstRows + 2)
		n := lineSize(row)
		if used+n > segmentCap {
			break
		}
		used += n
		firstRows++
	}
	extra := segmentCap - used
	if extra > firstRows {
		t.Fatalf("residual %d bytes cannot fit in %d rows", extra, firstRows)
	}
	source := filepath.Join(s.dir, legacyDir, filepath.Base(meta.key(owner).segmentName(now.UnixNano())))
	if err := os.Mkdir(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	var original bytes.Buffer
	enc := json.NewEncoder(&original)
	for seq := 1; seq <= firstRows+1; seq++ {
		pos := firstRows + 1 - seq
		event := shortEvent
		if pos < extra {
			event = longEvent
		}
		entry := Entry{Time: start.Add(time.Duration(pos) * time.Second), Level: base.Level, Event: event}
		if err := enc.Encode(Record{Entry: entry, Session: meta, ReceivedAt: now, UserID: owner, Seq: int64(seq)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(source, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	originalHash := sha256.Sum256(original.Bytes())
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	files := projectionFixtureFiles(t, s.dir)
	if len(files) != 2 {
		t.Fatalf("projection wrote %d JSONL files, want 2", len(files))
	}
	var names [2]string
	for name := range files {
		for part, suffix := range []string{"_p00000001.jsonl", "_p00000002.jsonl"} {
			if strings.HasPrefix(name, plainDir+"/migrated_") && strings.HasSuffix(name, suffix) {
				names[part] = name
			}
		}
	}
	tail := base
	tail.Seq = 1
	var parts [2][]byte
	for part, name := range names {
		wantRows, wantBytes := firstRows, segmentCap
		if part == 1 {
			wantRows, wantBytes = 1, lineSize(tail)
		}
		path := filepath.Join(s.dir, filepath.FromSlash(name))
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(files[name]) != wantRows || len(raw) != wantBytes || raw[len(raw)-1] != '\n' {
			t.Fatalf("part %d: %d rows, %d bytes; want %d rows, %d bytes and final newline",
				part+1, len(files[name]), len(raw), wantRows, wantBytes)
		}
		parts[part] = raw
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	cold := New(s.dir)
	cold.now = s.now
	rows, _, err := cold.selectUnified(context.Background(), Filter{UserID: owner, Mode: ModeExtension, DeviceID: meta.DeviceID, LaunchID: meta.LaunchID},
		firstRows+2, "", true, nil)
	if err != nil || len(rows) != firstRows+1 {
		t.Fatalf("canonical rows without projected files = %d, want %d; err: %v", len(rows), firstRows+1, err)
	}
	for pos, projected := range append(files[names[0]], files[names[1]]...) {
		want := base
		want.Seq = int64(firstRows + 1 - pos)
		want.Time = start.Add(time.Duration(pos) * time.Second).Format(time.RFC3339Nano)
		if pos < extra {
			want.Event = longEvent
		}
		if projected != want || rows[pos].row != want {
			t.Fatalf("row %d differs: projection=%+v canonical=%+v want=%+v", pos, projected, rows[pos].row, want)
		}
	}

	if err := cold.Sweep(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(cold.dir, plainDir)); err != nil || len(entries) != len(names) {
		t.Fatalf("cold sweep produced %d directory entries, want %d: %v", len(entries), len(names), err)
	}
	for i, name := range names {
		repaired, err := os.ReadFile(filepath.Join(cold.dir, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(repaired, parts[i]) {
			t.Fatalf("cold sweep did not reconstruct part %d byte-for-byte: %v", i+1, err)
		}
	}
	if kept, err := os.ReadFile(source); err != nil || sha256.Sum256(kept) != originalHash {
		t.Fatalf("flat legacy source was changed: %v", err)
	}
	t.Logf("legacy source %x unchanged; %d+1 rows projected as %d+%d bytes and cold repaired",
		originalHash, firstRows, len(parts[0]), len(parts[1]))
}

func TestClockRegressionUsesOnlyRetainedReceiveWindow(t *testing.T) {
	ctx := context.Background()
	s := New(privateTempDir(t))
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	now := start
	s.now = func() time.Time { return now }
	p := Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}
	meta := receiptFixtureMeta()
	meta.Mode, meta.BrowserID = ModeBrowser, "retained-clock-fixture"
	const owner = 42
	fixtures := []struct {
		eventHour time.Duration
		regressed bool
	}{
		{11, false}, // expires at the cutoff; initially the greatest event time
		{8, false},  // only the expired source could mark this row
		{9, false},  // same, independently of event order
		{8, true},   // regresses relative to the still-retained third event
	}
	for i, f := range fixtures {
		now = start.Add(time.Duration(i) * time.Hour)
		e := receiptFixtureEvent(int64(i+1), journalTime(start.Add(f.eventHour*time.Hour).UnixMilli()))
		if proof, err := s.AppendReceipt(ctx, owner, meta, receiptFixtureBatch(int64(800+i), e)); err != nil || proof.Stored != 1 {
			t.Fatalf("seeding receipt %d: stored=%d err=%v", i+1, proof.Stored, err)
		}
	}
	now = start.Add(7 * 24 * time.Hour)
	j := s.receiptJournal(p)
	f := Filter{UserID: owner, Mode: meta.Mode, DeviceID: meta.DeviceID, BrowserID: meta.BrowserID, LaunchID: meta.LaunchID}
	unlimited := *j
	unlimited.opts.MaxAge = 0
	first, err := unlimited.Read(ctx, f, 10, nil)
	if err != nil || len(first.Entries) != len(fixtures) || first.Entries[0].Seq != 2 || !first.Entries[0].ClockRegressed {
		t.Fatalf("unlimited typed read must include and use the older predecessor: %+v err=%v", first.Entries, err)
	}

	check := func(surface string, i int, seq int64, event, receive string, flag bool) {
		t.Helper()
		// Chronological order interleaves sequence; timestamps are never replaced.
		wantSeq := []int64{2, 4, 3}[i]
		expected := fixtures[wantSeq-1]
		wantEvent := journalTime(start.Add(expected.eventHour * time.Hour).UnixMilli())
		wantReceive := journalTime(start.Add(time.Duration(wantSeq-1) * time.Hour).UnixMilli())
		if seq != wantSeq || event != wantEvent || receive != wantReceive || flag != expected.regressed {
			t.Errorf("%s row %d got seq=%d time=%s received=%s clock_regressed=%v; want seq=%d time=%s received=%s clock_regressed=%v",
				surface, i, seq, event, receive, flag, wantSeq, wantEvent, wantReceive, expected.regressed)
		}
	}
	snapshot := func(phase string) ([]DiagnosticReceiptRow, []ReceiptRecord, string, []byte) {
		t.Helper()
		page, err := s.ReadUnified(ctx, f, 10, "")
		if err != nil || len(page.Entries) != 3 || page.Next != "" {
			t.Fatalf("%s unified page rows=%d next=%q err=%v", phase, len(page.Entries), page.Next, err)
		}
		for i, row := range page.Entries {
			check(phase+" unified", i, row.Seq, row.Time, row.ReceivedAt, row.ClockRegressed)
		}
		export, err := s.ExportReceipts(ctx, f, page.Snapshot)
		if err != nil || !reflect.DeepEqual(export, page.Entries) {
			t.Fatalf("%s snapshot export differs from its page: err=%v", phase, err)
		}
		typed, err := j.Read(ctx, f, 10, nil)
		if err != nil || len(typed.Entries) != 3 || typed.Next != nil {
			t.Fatalf("%s typed rows=%d err=%v", phase, len(typed.Entries), err)
		}
		for i, row := range typed.Entries {
			check(phase+" typed", i, row.Seq, row.Time, row.ReceivedAt, row.ClockRegressed)
		}
		files := projectionFixtureFiles(t, s.dir)
		if len(files) != 1 {
			t.Fatalf("%s expected one projected file, got %d", phase, len(files))
		}
		for path, rows := range files {
			if len(rows) != 3 {
				t.Fatalf("%s projection rows=%d", phase, len(rows))
			}
			for i, row := range rows {
				check(phase+" projection", i, row.Seq, row.Time, row.ReceivedAt, row.ClockRegressed)
			}
			raw, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(path)))
			if err != nil {
				t.Fatal(err)
			}
			return page.Entries, typed.Entries, path, raw
		}
		panic("unreachable after verifying one projection")
	}

	// Materialize the eligible view without removing the expired SQLite
	// predecessor. Scoped refresh must derive the same bytes as a full view.
	if err := s.syncReceiptProjection(ctx, p, now, nil); err != nil {
		t.Fatal(err)
	}
	before, beforeTyped, name, firstFile := snapshot("before physical sweep")
	scope := receiptScope(owner, meta)
	if err := s.syncReceiptProjection(ctx, p, now, &scope); err != nil {
		t.Fatal(err)
	}
	if scoped, err := os.ReadFile(filepath.Join(s.dir, filepath.FromSlash(name))); err != nil || !bytes.Equal(scoped, firstFile) {
		t.Fatalf("scoped projection did not match the full pre-sweep file: %v", err)
	}
	if err := s.Sweep(); err != nil {
		t.Fatal(err)
	}
	last, err := unlimited.Read(ctx, f, 10, nil)
	if err != nil || len(last.Entries) != 3 {
		t.Fatalf("private sweep did not remove the old predecessor: %+v err=%v", last.Entries, err)
	}
	after, afterTyped, afterName, afterFile := snapshot("after physical sweep")
	if !reflect.DeepEqual(after, before) || !reflect.DeepEqual(afterTyped, beforeTyped) || afterName != name || !bytes.Equal(afterFile, firstFile) {
		t.Error("physical cleanup alone changed visible rows or derived JSONL bytes")
	}
	if !t.Failed() {
		t.Logf("clock flags stable before/after expiry sweep: active seqs [2 4 3] flags [false true false], %d identical JSONL bytes", len(afterFile))
	}
}
