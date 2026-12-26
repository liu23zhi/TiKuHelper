package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

const adminRunLogs = "/api/admin/extension-logs/run-logs"

func runLogAdminFixture(t *testing.T) (*gorm.DB, *gin.Engine) {
	t.Helper()
	db := diagnosticPolicyAuditFixture(t)
	old := extensionLogFiles
	extensionLogFiles = extensionlogs.New(filepath.Join(t.TempDir(), "private"))
	t.Cleanup(func() { extensionLogFiles = old })
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("user", &entity.User{ID: 9, Username: "test admin", Role: "admin"}) }, middleware.RequireAdmin)
	r.PUT("/api/admin/extension-logs/settings", SetExtensionLogPolicy)
	r.GET(adminRunLogs, AdminClientRunLogs)
	r.GET(adminRunLogs+"/:id", AdminClientRunLog)
	return db, r
}

func addRunLog(t *testing.T, db *gorm.DB, mode string, size int, at time.Time) int64 {
	t.Helper()
	row := entity.ClientRunLog{UserID: 12, Mode: mode, LaunchID: fmt.Sprintf("11111111-1111-4111-8111-%012d", size),
		Text: strings.Repeat("x", size), ByteCount: size, ReceivedAt: at, StartedAt: at.Add(-48 * time.Hour)}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.ID
}

func TestClientRunLogRetentionReadOnlyAndPolicyUpdate(t *testing.T) {
	db, r := runLogAdminFixture(t)
	received := time.Now().UTC().Truncate(time.Second)
	stale := addRunLog(t, db, extensionlogs.ModeExam, 120, received.Add(-48*time.Hour))
	old := addRunLog(t, db, extensionlogs.ModeBrowser, 550, received.Add(-time.Hour))
	newest := addRunLog(t, db, extensionlogs.ModeExam, 600, received)
	assertRows := func(want int64) {
		t.Helper()
		var actual int64
		if err := db.Model(&entity.ClientRunLog{}).Count(&actual).Error; err != nil || actual != want {
			t.Fatalf("rows=%d want=%d err=%v", actual, want, err)
		}
	}
	change := func(body string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/admin/extension-logs/settings", strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("set retention=%d want=%d response=%s", rec.Code, want, rec.Body)
		}
	}
	get := func(path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Fatalf("read %s=%d want=%d", path, rec.Code, want)
		}
		return rec
	}
	change("{\"enabled\":false,\"retention_days\":0,\"max_size\":0,\"max_unit\":\"KB\"}", 200)
	assertRows(3)
	if err := db.Exec("CREATE TRIGGER reject_run_log_cleanup BEFORE DELETE ON client_run_logs BEGIN SELECT RAISE(ABORT, 'fixture prune failed'); END").Error; err != nil {
		t.Fatal(err)
	}
	const tighter = "{\"enabled\":false,\"retention_days\":1,\"max_size\":1,\"max_unit\":\"KB\"}"
	change(tighter, 503)
	assertRows(3)
	// Policy persistence cannot be undone by a later DB failure. Both GETs
	// must honor it without relying on a mutating best-effort cleanup.
	if err := db.Exec("PRAGMA query_only = ON").Error; err != nil {
		t.Fatal(err)
	}
	var reply struct{ Entries []service.ClientRunLogSummary }
	list := get(adminRunLogs, 200)
	if err := json.Unmarshal(list.Body.Bytes(), &reply); err != nil || len(reply.Entries) != 1 || reply.Entries[0].ID != newest {
		t.Fatalf("visible list: %v %v", reply, err)
	}
	get(fmt.Sprintf("%s/%d", adminRunLogs, old), 404)
	get(fmt.Sprintf("%s/%d", adminRunLogs, stale), 404)
	get(fmt.Sprintf("%s/%d", adminRunLogs, newest), 200)
	if err := db.Exec("PRAGMA query_only = OFF").Error; err != nil {
		t.Fatal(err)
	}
	assertRows(3)
	if err := db.Exec("DROP TRIGGER reject_run_log_cleanup").Error; err != nil {
		t.Fatal(err)
	}
	change(tighter, 200)
	assertRows(1)
	prior := clientRunLogPolicy
	t.Cleanup(func() { clientRunLogPolicy = prior })
	clientRunLogPolicy = func() (extensionlogs.Policy, error) { return extensionlogs.Policy{}, extensionlogs.ErrPolicy }
	get(adminRunLogs, 503)
	get(fmt.Sprintf("%s/%d", adminRunLogs, newest), 503)
	assertRows(1)
}

func TestClientRunLogRetentionSharesReceiptStorage(t *testing.T) {
	db, r := runLogAdminFixture(t)
	ctx := context.Background()
	policy := extensionlogs.Policy{Enabled: true, MaxSize: 256, MaxUnit: "KB"}
	if err := extensionLogFiles.SetPolicy(policy); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	old := addRunLog(t, db, extensionlogs.ModeExam, 254000, now.Add(-time.Hour))
	recent := addRunLog(t, db, extensionlogs.ModeBrowser, 2000, now)
	// The journal grows after the two SQL rows were received.
	meta := extensionlogs.Session{Mode: extensionlogs.ModeExtension, Version: "dev", DeviceID: "owned-run-log", LaunchID: "11111111-1111-4111-8111-111111111111"}
	batch := extensionlogs.ReceiptBatch{BatchID: "11111111-1111-4111-8111-111111111112",
		Entries: []extensionlogs.ReceiptEvent{{EventID: "11111111-1111-4111-8111-111111111113", EventSeq: 1,
			Time: now.Format("2006-01-02T15:04:05.000Z"), Level: "info", Event: "sync.success"}}}
	proof, err := extensionLogFiles.AppendReceipt(ctx, 12, meta, batch)
	if err != nil || proof.Stored != 1 {
		t.Fatalf("receipt seed: %v %v", proof, err)
	}
	limits, err := extensionLogFiles.RunLogLimits(policy)
	if err != nil || limits.RemainingBytes >= 256000 || limits.RemainingBytes < 2000 {
		t.Fatalf("remaining=%+v err=%v", limits, err)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s/%d", adminRunLogs, old), nil))
	if rec.Code != 404 {
		t.Fatalf("receipt growth did not reduce visible SQL budget: %d", rec.Code)
	}
	if err := CleanupClientRunLogs(ctx); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	if err := db.Model(&entity.ClientRunLog{}).Pluck("id", &ids).Error; err != nil || len(ids) != 1 || ids[0] != recent {
		t.Fatalf("scheduled cleanup: ids=%v err=%v", ids, err)
	}
	replay, err := extensionLogFiles.AppendReceipt(ctx, 12, meta, batch)
	if err != nil || replay.BatchID != proof.BatchID || len(replay.AcceptedEventIDs) != 1 || replay.AcceptedEventIDs[0] != batch.Entries[0].EventID {
		t.Fatalf("SQL cleanup invalidated receipt: %v", err)
	}

	// A protected journal can consume a newly lowered budget entirely.
	// Zero remaining space must not be mistaken for unlimited capacity.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/admin/extension-logs/settings",
		strings.NewReader(`{"enabled":true,"retention_days":0,"max_size":1,"max_unit":"KB"}`)))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "diagnostic_capacity") {
		t.Fatalf("protected journal must report capacity conflict, got %d %s", rec.Code, rec.Body)
	}
	var count int64
	if err := db.Model(&entity.ClientRunLog{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("exhausted shared budget retained %d run logs: %v", count, err)
	}
	replay, err = extensionLogFiles.AppendReceipt(ctx, 12, meta, batch)
	if err != nil || replay.BatchID != proof.BatchID || len(replay.AcceptedEventIDs) != 1 || replay.AcceptedEventIDs[0] != batch.Entries[0].EventID {
		t.Fatalf("lost receipt proof under capacity pressure: %v", err)
	}
}
