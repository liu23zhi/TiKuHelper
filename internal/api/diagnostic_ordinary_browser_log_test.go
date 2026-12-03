package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

const ordinaryBrowserColdChild = "T07_ORDINARY_BROWSER_COLD_CHILD"
const ordinaryBrowserViewDir = "logs/client/Browser_extensions"

var ordinaryLogUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type ordinaryBrowserPacket struct {
	extensionlogs.Session
	extensionlogs.ReceiptBatch
}

type ordinaryBrowserLogObservation struct {
	attempts           int
	lost, replay, woke bool
	failure            string
	firstBody          []byte
	firstReply         []byte
	first              ordinaryLogSnapshot
	beforeWorkerWake   ordinaryLogSnapshot
	committed          []ordinaryBrowserPacket
}

type ordinaryLogSnapshot struct {
	rows []extensionlogs.DiagnosticReceiptRow
	data []byte
	info os.FileInfo
}

func ordinaryLogFile(owner int32, row extensionlogs.DiagnosticReceiptRow) string {
	return fmt.Sprintf("receipt_u%d_mextension_dh%s_s%s_p00000001.jsonl", owner,
		strings.TrimPrefix(row.DeviceID, "h:"), row.LaunchID)
}

func readPrivateOrdinaryLogFile(name string) (os.FileInfo, []byte, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() < 1 || info.Size() > 64<<10 {
		return nil, nil, errors.New("missing, unbounded or non-private ordinary log projection")
	}
	data, err := os.ReadFile(name)
	return info, data, err
}

func browserLogSnapshot(ctx context.Context, owner int32, p ordinaryBrowserPacket, count int) (ordinaryLogSnapshot, error) {
	rows, _, err := extensionlogs.New("logs").ReadReceipts(ctx, extensionlogs.Filter{
		UserID: owner, Mode: extensionlogs.ModeExtension, DeviceID: p.DeviceID, LaunchID: p.LaunchID,
	}, 5, "")
	if err != nil || len(rows) != count {
		return ordinaryLogSnapshot{}, fmt.Errorf("expected %d durable events for the current ordinary launch", count)
	}
	info, data, err := readPrivateOrdinaryLogFile(filepath.Join(ordinaryBrowserViewDir, ordinaryLogFile(owner, rows[0])))
	return ordinaryLogSnapshot{rows: rows, data: data, info: info}, err
}

func (s ordinaryLogSnapshot) unchanged(other ordinaryLogSnapshot) bool {
	return reflect.DeepEqual(s.rows, other.rows) && bytes.Equal(s.data, other.data) &&
		os.SameFile(s.info, other.info) && s.info.ModTime().Equal(other.info.ModTime())
}

// Observe actual Gin responses without changing what the browser receives.
type ordinaryBrowserWithdrawalObservation struct {
	withdrawals   int
	badDecision   bool
	decision      service.AgreementDecisionState
	observeCold   bool
	coldDisabled  int
	badColdPolicy bool
}

func (o *ordinaryBrowserWithdrawalObservation) observeDecision(input, output []byte, status int) {
	var request service.AgreementDecisionInput
	if json.Unmarshal(input, &request) != nil {
		o.badDecision = true
		return
	}
	if request.Action != "withdraw" {
		return
	}
	o.withdrawals++
	var reply service.AgreementDecisionState
	if status != http.StatusOK || json.Unmarshal(output, &reply) != nil || reply.Accepted ||
		request.Epoch == nil || *request.Epoch < 1 || reply.Epoch != *request.Epoch+1 ||
		!ordinaryLogUUID.MatchString(reply.DeviceID) || !ordinaryLogUUID.MatchString(reply.RequestID) ||
		reply.RequestID != request.RequestID || reply.Version != request.Version ||
		reply.ContentHash != request.ContentHash || reply.DecidedAt == nil {
		o.badDecision = true
		return
	}
	o.decision = reply
}

func (o *ordinaryBrowserWithdrawalObservation) observePolicy(body []byte, status int) {
	if !o.observeCold {
		return
	}
	var result struct {
		Enabled   *bool  `json:"enabled"`
		Transport string `json:"transport"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &result) != nil || result.Transport != "receipt-v1" ||
		result.Enabled == nil || *result.Enabled {
		o.badColdPolicy = true
		return
	}
	o.coldDisabled++
}

type ordinaryWithdrawalSnapshot struct {
	projection ordinaryLogSnapshot
	journal    os.FileInfo
	digest     [sha256.Size]byte
}

func ordinaryReceiptJournalSnapshot() (os.FileInfo, [sha256.Size]byte, error) {
	path := filepath.Join("logs", "client", ".diagnostic-receipts", "journal.sqlite")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() < 1 || info.Size() > 4<<20 {
		return nil, [sha256.Size]byte{}, errors.New("missing, unbounded or non-private receipt SQLite file")
	}
	data, err := os.ReadFile(path)
	return info, sha256.Sum256(data), err
}

func snapshotOrdinaryWithdrawal(ctx context.Context, owner int32, packet ordinaryBrowserPacket, first ordinaryLogSnapshot) (ordinaryWithdrawalSnapshot, error) {
	s, err := browserLogSnapshot(ctx, owner, packet, 1)
	if err != nil || !first.unchanged(s) {
		return ordinaryWithdrawalSnapshot{}, errors.New("original one-row receipt or the private JSONL bytes, inode or mtime changed")
	}
	files, err := os.ReadDir(ordinaryBrowserViewDir)
	if err != nil || len(files) != 1 || files[0].Name() != ordinaryLogFile(owner, s.rows[0]) {
		return ordinaryWithdrawalSnapshot{}, errors.New("withdrawal fixture must retain exactly one private JSONL projection")
	}
	rows, next, err := extensionlogs.New("logs").ReadReceipts(ctx, extensionlogs.Filter{
		UserID: owner, Mode: extensionlogs.ModeExtension,
	}, 5, "")
	if err != nil || next != "" || len(rows) != 1 || !reflect.DeepEqual(s.rows, rows) {
		return ordinaryWithdrawalSnapshot{}, errors.New("expected the original single durable event across all of the owner's ordinary launches")
	}
	info, digest, err := ordinaryReceiptJournalSnapshot()
	return ordinaryWithdrawalSnapshot{projection: s, journal: info, digest: digest}, err
}

func (s ordinaryWithdrawalSnapshot) sameJournal(other ordinaryWithdrawalSnapshot) bool {
	return s.digest == other.digest && os.SameFile(s.journal, other.journal) &&
		s.journal.ModTime().Equal(other.journal.ModTime())
}

// Called after real Gin has prepared the response. Only the first accepted
// response should be discarded; the replay must not change the durable record
// or republish the unchanged JSONL segment.
func (o *ordinaryBrowserLogObservation) observe(ctx context.Context, owner int32, input, output []byte, status int) bool {
	o.attempts++
	if o.failure != "" {
		return false
	}
	var packet ordinaryBrowserPacket
	var receipt struct {
		Scope extensionlogs.Session `json:"scope"`
		Batch string                `json:"batch_id"`
		IDs   []string              `json:"accepted_event_ids"`
	}
	if status != http.StatusOK || json.Unmarshal(input, &packet) != nil || json.Unmarshal(output, &receipt) != nil ||
		packet.Mode != extensionlogs.ModeExtension || packet.BrowserID != "" || len(packet.Entries) != 1 ||
		receipt.Scope != packet.Session || receipt.Batch != packet.BatchID || len(receipt.IDs) != 1 ||
		receipt.IDs[0] != packet.Entries[0].EventID || packet.Entries[0].Event != "extension.ready" {
		o.failure = "actual Gin did not return one exact ordinary ready-event receipt"
		return false
	}
	if o.attempts == 1 {
		snapshot, err := browserLogSnapshot(ctx, owner, packet, 1)
		if err != nil {
			o.failure = err.Error()
			return false
		}
		o.first, o.firstBody, o.firstReply = snapshot, bytes.Clone(input), bytes.Clone(output)
		o.committed = append(o.committed, packet)
		return true
	}
	if o.attempts == 2 {
		snapshot, err := browserLogSnapshot(ctx, owner, packet, 1)
		if !o.lost || !bytes.Equal(o.firstBody, input) || !bytes.Equal(o.firstReply, output) || err != nil ||
			!o.first.unchanged(snapshot) {
			o.failure = "lost receipt replay did not preserve exact request, reply, event and file bytes"
			return false
		}
		o.replay = true
		return false
	}
	if o.attempts == 3 {
		snapshot, err := browserLogSnapshot(ctx, owner, packet, 2)
		if err != nil {
			o.failure = err.Error()
			return false
		}
		o.beforeWorkerWake = snapshot
	}
	o.committed = append(o.committed, packet)
	return false
}

// The browser parks here after proving an actual worker restart and doing
// only a policy inspection. A same-launch page reload has not yet happened.
func (o *ordinaryBrowserLogObservation) verifyWorkerWake(ctx context.Context, owner int32) error {
	if o.failure != "" {
		return errors.New(o.failure)
	}
	if !o.lost || !o.replay || o.woke || o.attempts != 3 || len(o.committed) != 2 {
		return errors.New("worker wake without a page event changed the ordinary batch count")
	}
	snapshot, err := browserLogSnapshot(ctx, owner, o.committed[1], 2)
	if err != nil || !o.beforeWorkerWake.unchanged(snapshot) {
		return errors.New("worker wake without a page event changed the ordinary sequence or log file")
	}
	files, err := os.ReadDir(ordinaryBrowserViewDir)
	if err != nil || len(files) != 1 || files[0].Name() != ordinaryLogFile(owner, snapshot.rows[0]) {
		return errors.New("worker wake without a page event created an unexpected ordinary log file")
	}
	o.woke = true
	return nil
}

type ordinaryBrowserColdScope struct {
	Launch string   `json:"launch"`
	Times  []string `json:"eventTimes"`
}

type ordinaryBrowserColdInput struct {
	Owner, Other    int32
	Device          string
	FirstReceivedAt string
	FirstSeq        int64
	Scopes          []ordinaryBrowserColdScope
}

func (o *ordinaryBrowserLogObservation) coldInput(owner, other int32, replacement string) (ordinaryBrowserColdInput, error) {
	var proof ordinaryBrowserColdInput
	if o.failure != "" {
		return proof, errors.New(o.failure)
	}
	if !o.lost || !o.replay || !o.woke || o.attempts != 5 || len(o.committed) != 4 {
		return proof, fmt.Errorf("expected one verified worker wake and one lost-response replay among five POSTs, leaving four events: got %d POSTs and %d commits", o.attempts, len(o.committed))
	}
	var seen = make(map[string]bool)
	for i, p := range o.committed {
		if p.DeviceID != replacement || seen[p.Entries[0].EventID] || seen[p.BatchID] ||
			p.Entries[0].EventSeq != []int64{1, 2, 3, 1}[i] {
			return proof, errors.New("new events did not retain device scope and per-launch sequence")
		}
		seen[p.Entries[0].EventID], seen[p.BatchID] = true, true
	}
	first, second, refreshed, cold := o.committed[0], o.committed[1], o.committed[2], o.committed[3]
	if first.LaunchID != second.LaunchID || first.LaunchID != refreshed.LaunchID || cold.LaunchID == first.LaunchID {
		return proof, errors.New("expected three same-launch events, including the refresh, and one cold-launch event")
	}
	proof = ordinaryBrowserColdInput{Owner: owner, Other: other, Device: replacement, FirstReceivedAt: o.first.rows[0].ReceivedAt, FirstSeq: o.first.rows[0].Seq,
		Scopes: []ordinaryBrowserColdScope{{first.LaunchID, []string{first.Entries[0].Time, second.Entries[0].Time, refreshed.Entries[0].Time}}, {cold.LaunchID, []string{cold.Entries[0].Time}}}}
	return proof, nil
}

func readOrdinaryBrowserLogsInFreshProcess(t *testing.T, input ordinaryBrowserColdInput) {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOrdinaryBrowserColdLogReader$", "-test.timeout=8s", "-test.v")
	child.Env = append(os.Environ(), ordinaryBrowserColdChild+"=1")
	child.Stdin = bytes.NewReader(payload)
	out, err := child.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("T07_ORDINARY_LOG_COLD_OK")) {
		t.Fatalf("fresh diagnostic read process failed: %v\n%s", err, out)
	}
	t.Log("T07_ORDINARY_CHROME_STAGE listener closed; fresh process read SQLite and matched two private JSONL files row for row (3+1)")
}

// A fresh read-only process after the HTTP listener closes. Never initialize
// the manager, start a network listener, or rewrite projections here.
func TestOrdinaryBrowserColdLogReader(t *testing.T) {
	if os.Getenv(ordinaryBrowserColdChild) != "1" {
		t.Skip("read-only ordinary Chrome fixture child not selected")
	}
	cwd, err := os.Getwd()
	if err != nil || cwd != os.Getenv(ordinaryBrowserDir) {
		t.Fatal("cold reader requires its private fixture directory")
	}
	config, err := os.ReadFile("config.yaml")
	if err != nil || string(config) != ordinaryBrowserConfig {
		t.Fatal("cold reader requires its fixed SQLite fixture configuration")
	}
	var expected ordinaryBrowserColdInput
	if json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&expected) != nil || expected.Owner <= 0 || expected.Other <= 0 ||
		expected.Owner == expected.Other || !ordinaryLogUUID.MatchString(expected.Device) || len(expected.Scopes) != 2 ||
		expected.Scopes[0].Launch == expected.Scopes[1].Launch || len(expected.Scopes[0].Times) != 3 || len(expected.Scopes[1].Times) != 1 {
		t.Fatal("cold reader received invalid test scope metadata")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	store := extensionlogs.New("logs")
	filter := extensionlogs.Filter{UserID: expected.Owner, Mode: extensionlogs.ModeExtension}
	all, next, err := store.ReadReceipts(ctx, filter, 10, "")
	if err != nil || len(all) != 4 || next != "" {
		t.Fatal("cold store did not retain exactly four ordinary diagnostic events")
	}
	other, _, err := store.ReadReceipts(ctx, extensionlogs.Filter{UserID: expected.Other, Mode: extensionlogs.ModeExtension}, 10, "")
	if err != nil || len(other) != 0 {
		t.Fatal("ordinary diagnostic events were attributed to the conflicting owner")
	}
	filter.DeviceID = expected.Device
	names := make(map[string]bool)
	seenSeq := make(map[int64]bool)
	for i, scope := range expected.Scopes {
		if !ordinaryLogUUID.MatchString(scope.Launch) {
			t.Fatal("invalid expected browser launch ID")
		}
		filter.LaunchID = scope.Launch
		rows, next, err := store.ReadReceipts(ctx, filter, 10, "")
		if err != nil || len(rows) != len(scope.Times) || next != "" {
			t.Fatal("cold filter did not recover the expected events by owner, mode, device and launch")
		}
		bySeq := make(map[int64]extensionlogs.DiagnosticReceiptRow)
		times := make(map[string]int)
		for _, wireTime := range scope.Times {
			times[wireTime]++
		}
		for _, row := range rows {
			_, clockErr := time.Parse(time.RFC3339Nano, row.ReceivedAt)
			if seenSeq[row.Seq] || row.Seq < 1 || times[row.Time] == 0 || clockErr != nil || row.Event != "extension.ready" ||
				row.BrowserID != "" || row.UserID != expected.Owner || !strings.HasPrefix(row.DeviceID, "h:") ||
				(row.Seq == expected.FirstSeq && row.ReceivedAt != expected.FirstReceivedAt) {
				t.Fatal("cold row lost its exact event time, stable receipt or ordinary pseudonym")
			}
			times[row.Time]--
			seenSeq[row.Seq], bySeq[row.Seq] = true, row
		}
		if i == 0 && !seenSeq[expected.FirstSeq] {
			t.Fatal("cold store lost the original committed event after its replay")
		}
		name := ordinaryLogFile(expected.Owner, rows[0])
		_, file, err := readPrivateOrdinaryLogFile(filepath.Join(ordinaryBrowserViewDir, name))
		if err != nil || !bytes.HasSuffix(file, []byte("\n")) || bytes.Contains(file, []byte(expected.Device)) {
			t.Fatal("cold projection missing, incomplete or exposes the raw device ID")
		}
		names[name] = true
		lines := bufio.NewScanner(bytes.NewReader(file))
		var previousTime string
		for lines.Scan() {
			var row extensionlogs.DiagnosticReceiptRow
			decoder := json.NewDecoder(bytes.NewReader(lines.Bytes()))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&row); err != nil || !reflect.DeepEqual(bySeq[row.Seq], row) || row.Time < previousTime {
				t.Fatal("cold JSONL differs from the private journal or its event-time order")
			}
			if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
				t.Fatal("extra content after single JSONL diagnostic row")
			}
			delete(bySeq, row.Seq)
			previousTime = row.Time
		}
		if lines.Err() != nil || len(bySeq) != 0 {
			t.Fatal("cold projection did not retain every expected event in the same launch file")
		}
	}
	files, err := os.ReadDir(ordinaryBrowserViewDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".jsonl") && !names[file.Name()] {
			t.Fatal("unexpected ordinary diagnostic segment for a fresh fixture")
		}
	}
	t.Log("T07_ORDINARY_LOG_COLD_OK")
}
