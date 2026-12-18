package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture/agreements"
	"gorm.io/gorm"
)

func TestEscrowCloseAndListSharePendingState(t *testing.T) {
	for _, tc := range []struct {
		name, state, display string
		review               bool
	}{
		{"live", "running", "running", false},
		{"long running", "running", "unknown", true},
		{"queued", "retry", "retry", false},
		{"uncertain", "unknown", "unknown", true},
		{"rejected", "rejected", "rejected", true},
		{"conflicting", "conflict", "conflict", true},
		{"old untracked", "", "legacy", true},
		{"no old evidence", "", "unknown", true},
		{"several outcomes", "retry", "conflict", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, owner, session, batch := admittedEscrowRequest(t)
			agreements.Publish(t, db)
			if err := db.AutoMigrate(&entity.ScriptVersion{}); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&entity.UserScript{}).Where("id=?", session.ScriptID).UpdateColumn("escrow_work_tracked", tc.name != "old untracked").Error; err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			work := entity.ScriptEscrowWork{ScriptID: session.ScriptID, SessionID: session.ID, RequestID: batch.RequestID, State: tc.state, CreatedAt: now}
			if tc.name == "long running" {
				work.CreatedAt = now.Add(-time.Hour)
			}
			if tc.state == entity.EscrowWorkRetry {
				work.RetryPayload = "SYNTHETIC_PRIVATE_PAYLOAD"
				work.NextAttemptAt = &now
			}
			if err := db.Model(&entity.ScriptEscrowWork{}).Where("script_id=? AND request_id=?", session.ScriptID, batch.RequestID).
				UpdateColumns(map[string]any{"state": tc.state, "created_at": work.CreatedAt, "next_attempt_at": work.NextAttemptAt, "retry_payload": work.RetryPayload}).Error; err != nil {
				t.Fatal(err)
			}
			if tc.name == "several outcomes" {
				other := entity.ScriptEscrowWork{ScriptID: session.ScriptID, SessionID: session.ID, RequestID: "conflicting", State: entity.EscrowWorkConflict}
				if err := db.Create(&other).Error; err != nil {
					t.Fatal(err)
				}
			}
			prev := scriptDB
			scriptDB = func() *gorm.DB { return db }
			t.Cleanup(func() { scriptDB = prev })
			r := gin.New()
			r.DELETE("/api/scripts/:id", func(c *gin.Context) { c.Set("user", &owner) }, DeleteScript)
			out := httptest.NewRecorder()
			r.ServeHTTP(out, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/api/scripts/%d?confirmActiveSessionId=%d", session.ScriptID, session.ID), nil))
			var status struct {
				State string `json:"escrowSettlementState"`
				Needs bool   `json:"needsReconciliation"`
			}
			if err := json.Unmarshal(out.Body.Bytes(), &status); err != nil || out.Code != http.StatusAccepted || status.State != tc.display || status.Needs != tc.review || strings.Contains(out.Body.String(), "SYNTHETIC_PRIVATE_PAYLOAD") {
				t.Fatalf("unexpected HTTP close: %d %s", out.Code, out.Body)
			}
			if err := service.FinalizeClosingScriptEscrowsWithDB(db, 32); err != nil {
				t.Fatal(err)
			}
			rows, err := service.ListUserScriptsWithDB(db, owner, false)
			if err != nil || len(rows) != 1 || rows[0].EscrowSettlementState != tc.display || rows[0].EscrowNeedsReconciliation != tc.review {
				t.Fatalf("list and close disagree, rows=%d err=%v", len(rows), err)
			}
			encoded, err := json.Marshal(rows)
			if err != nil || strings.Contains(string(encoded), "SYNTHETIC_PRIVATE_PAYLOAD") || !strings.Contains(string(encoded), `"escrowSettlementState":"`+tc.display+`"`) {
				t.Fatal("invalid list wire state")
			}
			actual := loadEscrowWork(t, db, session.ScriptID, work.RequestID)
			if actual.DoneAt != nil || actual.RetryPayload != work.RetryPayload || tc.state != "" && actual.State != tc.state {
				t.Fatal("close changed an active or unresolved work row")
			}
			if tc.name == "long running" {
				// A review hint does not revoke a still-running producer's
				// ability to commit its final result.
				if err := service.CompleteScriptEscrowWorkWithDB(db, session.ScriptID, work.RequestID); err != nil {
					t.Fatal(err)
				}
				if err := service.FinalizeClosingScriptEscrowsWithDB(db, 32); err != nil {
					t.Fatal(err)
				}
				if err := db.First(&owner, owner.ID).Error; err != nil || owner.Balance != 80 {
					t.Fatalf("late result did not release held funds: %v", err)
				}
			}
		})
	}
}

func TestEscrowCloseRepairsCommittedControllerBatchWithoutRebilling(t *testing.T) {
	for _, state := range []string{"", entity.EscrowWorkDone} {
		t.Run("missing marker "+state, func(t *testing.T) {
			db, owner, run, ctx := admittedEscrowRequest(t)
			ctx.escrowWorkUncertain = true
			ctx.ScriptBilling.multiplierMicros = 1_000_000
			charges := []searchBillingCharge{{Provider: "ai", Amount: .01, Snapshot: "provider=ai"}, {Provider: "tiku_search", Amount: .001322, Snapshot: "provider=tiku_search"}}
			if err := persistSearchBillingRecordsWithDB(db, ctx, charges); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&entity.ScriptEscrowWork{}).Where("script_id=?", run.ScriptID).UpdateColumns(map[string]any{"state": state, "done_at": nil}).Error; err != nil {
				t.Fatal(err)
			}
			for range 2 {
				result, err := service.CloseUserScriptWithDB(db, owner, run.ScriptID, run.ID)
				if err != nil || result.Status != service.ScriptCloseStatusRefunded || result.RefundedMicros != 79_988_678 {
					t.Fatalf("bad release %+v: %v", result, err)
				}
			}
			var bills int64
			if err := db.Model(&entity.BillingRecord{}).Count(&bills).Error; err != nil || bills != 2 {
				t.Fatalf("re-billed %d, %v", bills, err)
			}
			var key entity.AccessToken
			if err := db.First(&key, ctx.AccessTokenID).Error; err != nil || key.TotalAmountUsed != .011322 {
				t.Fatalf("quota changed %v, %v", key.TotalAmountUsed, err)
			}
			if err := db.First(&owner, owner.ID).Error; err != nil || owner.Balance != 79.988678 {
				t.Fatalf("wallet changed %v, %v", owner.Balance, err)
			}
		})
	}
}
