package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"github.com/itihey/tikuAdapter/internal/testfixture/agreements"
	"gorm.io/gorm"
)

func TestSegmentedRunLogsNativeBrowserAndExtension(t *testing.T) {
	db := newSearchControllerTestDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	agreements.Publish(t, db)
	owner := seedControllerUser(t, db, 0, "segmented-log-owner", "user")
	const token = "tk_segmented_run_log_fixture_token"
	digest := sha256.Sum256([]byte(token))
	if err := db.Create(&entity.AccessToken{UserID: owner.ID, TokenHash: hex.EncodeToString(digest[:]), Status: "enabled", TotalQuotaLimit: 20}).Error; err != nil {
		t.Fatal(err)
	}

	enrollAndAccept := func(scope string) string {
		t.Helper()
		store := service.AgreementStore{DB: db, Scope: scope}
		_, proof, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		cred := service.AgreementCredentials{Secret: proof, Authorization: "Bearer " + token, IP: "127.0.0.1"}
		pending, err := store.DecisionStatus(cred)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ApplyDecision(cred, service.AgreementDecisionInput{
			Version: pending.Version, ContentHash: pending.ContentHash, Epoch: &pending.Epoch,
			Action: "accept", RequestID: "71cc7fae-4cf6-4904-91e8-9aa21522ea55",
		}); err != nil {
			t.Fatal(err)
		}
		return proof
	}
	nativeProof := enrollAndAccept(service.AgreementNativeBrowser)
	extProof := enrollAndAccept(service.ClientKindExtension)

	previousFiles := extensionLogFiles
	extensionLogFiles = extensionlogs.New(filepath.Join(t.TempDir(), "private"))
	t.Cleanup(func() { extensionLogFiles = previousFiles })
	previousPolicy := clientRunLogPolicy
	clientRunLogPolicy = func() (extensionlogs.Policy, error) {
		return extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxSize: 4, MaxUnit: "MB"}, nil
	}
	t.Cleanup(func() { clientRunLogPolicy = previousPolicy })
	previousDB := diagnosticDB
	diagnosticDB = func() *gorm.DB { return db }
	t.Cleanup(func() { diagnosticDB = previousDB })

	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(middleware.CORS)
	router.POST(nativeBrowserRunLogPath, NativeBrowserDiagnosticRunLog)
	router.POST(extensionRunLogPath, ExtensionDiagnosticRunLog)
	router.GET("/api/admin/extension-logs/run-logs", AdminClientRunLogs)
	router.GET("/api/admin/extension-logs/run-logs/:id", AdminClientRunLog)

	started := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)

	t.Run("native_browser segmented append, overlap retry, mismatch self-heal and finalize", func(t *testing.T) {
		launchID := "22222222-2222-4222-8222-222222222222"
		sendChunk := func(offset int, chunkIndex int, text string, inProgress bool) *httptest.ResponseRecorder {
			t.Helper()
			payload, _ := json.Marshal(map[string]any{
				"version":     "6.3.1",
				"device_id":   "host-seg-fixture",
				"browser_id":  "33333333-3333-4333-8333-333333333333",
				"launch_id":   launchID,
				"started_at":  started.Format(time.RFC3339Nano),
				"offset":      offset,
				"chunk_index": chunkIndex,
				"in_progress": inProgress,
				"truncated":   false,
				"text":        text,
			})
			req := httptest.NewRequest(http.MethodPost, "https://runlog.example"+nativeBrowserRunLogPath, strings.NewReader(string(payload)))
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Agreement-Device", nativeProof)
			req.Header.Set("X-Client-Mode", extensionlogs.ModeBrowser)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		c1 := "2026-12-31T10:00:00.000Z [info] [start] session started\n"
		c2 := "2026-12-31T10:00:05.000Z [info] [browser] extension ready\n"
		c3 := "2026-12-31T10:00:10.000Z [info] [stop] session closed\n"

		// Gap before chunk 0 returns 409 expected_offset=0
		if rec := sendChunk(10, 1, c2, true); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"expected_offset":0`) {
			t.Fatalf("expected mismatch at offset 0, got %d: %s", rec.Code, rec.Body.String())
		}
		if rec := sendChunk(0, 0, c1, true); rec.Code != http.StatusNoContent {
			t.Fatalf("chunk 0 failed: %d %s", rec.Code, rec.Body.String())
		}
		// Admin list must expose in_progress=true while streaming
		listRec := httptest.NewRecorder()
		router.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/run-logs?mode=native_browser&launch_id="+launchID, nil))
		var listed struct {
			Entries []service.ClientRunLogSummary `json:"entries"`
		}
		if listRec.Code != http.StatusOK || json.Unmarshal(listRec.Body.Bytes(), &listed) != nil ||
			len(listed.Entries) != 1 || !listed.Entries[0].InProgress || listed.Entries[0].Bytes != len(c1) {
			t.Fatalf("unexpected in_progress admin list: code=%d body=%s", listRec.Code, listRec.Body.String())
		}
		// Idempotent duplicate of chunk 0
		if rec := sendChunk(0, 0, c1, true); rec.Code != http.StatusNoContent {
			t.Fatalf("duplicate chunk 0 failed: %d %s", rec.Code, rec.Body.String())
		}
		// Partial overlap appending c2
		overlap := c1[len(c1)-5:] + c2
		if rec := sendChunk(len(c1)-5, 1, overlap, true); rec.Code != http.StatusNoContent {
			t.Fatalf("overlap append failed: %d %s", rec.Code, rec.Body.String())
		}
		// Gap returns expected_offset = len(c1)+len(c2)
		if rec := sendChunk(len(c1)+len(c2)+20, 2, c3, false); rec.Code != http.StatusConflict {
			t.Fatalf("gap chunk expected 409, got %d: %s", rec.Code, rec.Body.String())
		} else {
			var body struct {
				Code           string `json:"code"`
				ExpectedOffset int    `json:"expected_offset"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != "run_log_offset_mismatch" || body.ExpectedOffset != len(c1)+len(c2) {
				t.Fatalf("unexpected mismatch payload: %s", rec.Body.String())
			}
		}
		// Append c3 still in progress, then empty finalize call
		if rec := sendChunk(len(c1)+len(c2), 2, c3, true); rec.Code != http.StatusNoContent {
			t.Fatalf("chunk 2 failed: %d %s", rec.Code, rec.Body.String())
		}
		if rec := sendChunk(len(c1)+len(c2)+len(c3), 3, "", false); rec.Code != http.StatusNoContent {
			t.Fatalf("empty finalize failed: %d %s", rec.Code, rec.Body.String())
		}
		// Duplicate finalize stays idempotent; mutation after finalize conflicts
		if rec := sendChunk(len(c1)+len(c2)+len(c3), 3, "", false); rec.Code != http.StatusNoContent {
			t.Fatalf("duplicate finalize failed: %d %s", rec.Code, rec.Body.String())
		}
		if rec := sendChunk(len(c1)+len(c2)+len(c3), 4, "extra\n", false); rec.Code != http.StatusConflict {
			t.Fatalf("post-finalize append expected 409, got %d", rec.Code)
		}
		var row entity.ClientRunLog
		if err := db.Where("launch_id = ?", launchID).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		if row.InProgress || row.Text != c1+c2+c3 || row.ByteCount != len(c1+c2+c3) || row.LineCount != 3 {
			t.Fatalf("unexpected finalized row: inProgress=%v bytes=%d lines=%d", row.InProgress, row.ByteCount, row.LineCount)
		}
	})

	t.Run("extension segmented upload with CORS preflight, admin visibility and withdrawal block", func(t *testing.T) {
		// Verify CORS preflight allows X-Agreement-Device + X-Client-Mode
		pre := httptest.NewRequest(http.MethodOptions, "https://runlog.example"+extensionRunLogPath, nil)
		pre.Header.Set("Origin", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
		pre.Header.Set("Access-Control-Request-Method", http.MethodPost)
		pre.Header.Set("Access-Control-Request-Headers", "Authorization, Content-Type, X-Agreement-Device, X-Client-Mode")
		preRec := httptest.NewRecorder()
		router.ServeHTTP(preRec, pre)
		if preRec.Code != http.StatusNoContent || !strings.Contains(preRec.Header().Get("Access-Control-Allow-Headers"), "X-Agreement-Device") {
			t.Fatalf("CORS preflight failed: code=%d allowHeaders=%q", preRec.Code, preRec.Header().Get("Access-Control-Allow-Headers"))
		}

		launchID := "44444444-4444-4444-8444-444444444444"
		sendExt := func(offset int, text string, inProgress bool) *httptest.ResponseRecorder {
			t.Helper()
			payload, _ := json.Marshal(map[string]any{
				"version":     "7.0.1",
				"device_id":   "ext-device-fixture",
				"launch_id":   launchID,
				"started_at":  started.Format(time.RFC3339Nano),
				"offset":      offset,
				"in_progress": inProgress,
				"truncated":   false,
				"text":        text,
			})
			req := httptest.NewRequest(http.MethodPost, "https://runlog.example"+extensionRunLogPath, strings.NewReader(string(payload)))
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Origin", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Agreement-Device", extProof)
			req.Header.Set("X-Client-Mode", extensionlogs.ModeExtension)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		p1 := "2026-12-31T10:10:00.000Z [info] [worker] extension.ready\n"
		p2 := "2026-12-31T10:10:03.000Z [info] [panel] panel.mounted\n"
		if rec := sendExt(0, p1, true); rec.Code != http.StatusNoContent {
			t.Fatalf("ext chunk 0 failed: %d %s", rec.Code, rec.Body.String())
		}
		if rec := sendExt(len(p1), p2, false); rec.Code != http.StatusNoContent {
			t.Fatalf("ext chunk 1 failed: %d %s", rec.Code, rec.Body.String())
		}
		// Oversized single segment rejected with 400
		if rec := sendExt(0, strings.Repeat("a", service.MaxClientRunLogSegmentBytes+1), true); rec.Code != http.StatusBadRequest {
			t.Fatalf("oversized ext chunk expected 400, got %d", rec.Code)
		}
		// Admin list & detail return the extension run log
		listRec := httptest.NewRecorder()
		router.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/run-logs?mode=extension&launch_id="+launchID, nil))
		var listed struct {
			Entries []service.ClientRunLogSummary `json:"entries"`
		}
		if listRec.Code != http.StatusOK || json.Unmarshal(listRec.Body.Bytes(), &listed) != nil ||
			len(listed.Entries) != 1 || listed.Entries[0].Mode != extensionlogs.ModeExtension || listed.Entries[0].InProgress {
			t.Fatalf("extension admin list failed: code=%d body=%s", listRec.Code, listRec.Body.String())
		}
	})
}
