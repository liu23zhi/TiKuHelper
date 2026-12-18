package controller

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
	"gorm.io/gorm"
)

func withEscrowTestPersistenceDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	previous := *dao.Q
	log, tiku, user := dao.Log, dao.Tiku, dao.User
	dao.SetDefault(db)
	t.Cleanup(func() {
		*dao.Q = previous
		dao.Log, dao.Tiku, dao.User = log, tiku, user
	})
}

func loadEscrowWork(t *testing.T, db *gorm.DB, scriptID int32, requestID string) entity.ScriptEscrowWork {
	t.Helper()
	var row entity.ScriptEscrowWork
	if err := db.Where("script_id = ? AND request_id = ?", scriptID, requestID).Take(&row).Error; err != nil {
		t.Fatalf("load work: %v", err)
	}
	return row
}

func TestEscrowExecutionSearchClaimsBeforeCallingProvider(t *testing.T) {
	for _, async := range []bool{false, true} {
		mode := "sync"
		if async {
			mode = "async"
		}
		t.Run(mode, func(t *testing.T) {
			db := newSearchControllerTestDB(t)
			if err := db.AutoMigrate(&entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
				t.Fatal(err)
			}
			user := seedControllerUser(t, db, 0, "escrow-work-owner", "user")
			admin := seedControllerUser(t, db, 0, "escrow-work-admin", "admin")
			if err := db.Model(&user).Updates(map[string]any{"balance": 100, "phone": "13800000000", "wechat_id": "fixture-escrow-work"}).Error; err != nil {
				t.Fatal(err)
			}
			version, err := service.UploadScriptVersionWithDB(db, admin, "fixture-escrow-work", "fixture.exe", []byte("MZfixture"), true)
			if err != nil {
				t.Fatal(err)
			}
			script, err := createSignedScriptFixture(t, db, user, service.CreateUserScriptInput{
				Name: "fixture", VersionID: version.ID, BaseDomain: "fixture.test", BillingMode: entity.ScriptBillingModeEscrow,
			})
			if err != nil {
				t.Fatal(err)
			}
			ticket, err := service.IssueScriptExchangeTokenWithDB(db, user, script.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			exchange, err := service.ExchangeScriptTokenWithDB(db, script.ShortCode, ticket.Token)
			if err != nil {
				t.Fatal(err)
			}
			identity := strings.Repeat("ab", 32)
			run, err := service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, exchange.ActivationToken, identity, "127.0.0.1", 0)
			if err != nil {
				t.Fatal(err)
			}
			seedControllerDefaultSearchProviderConfig(t, db, "icodef", 2.5)
			var requestID string
			withStubSearchDependencies(t, (&stubSearchClient{}).SearchAnswer,
				func(string, string, url.Values) (resolvedSearchRequestContext, error) {
					t.Error("script must use its authenticated resolver")
					return resolvedSearchRequestContext{}, service.ErrInvalidAccessTokenAuthorization
				},
				func(resolvedSearchRequestContext, string) []func(model.SearchRequest) ([][]string, error) {
					return []func(model.SearchRequest) ([][]string, error){func(req model.SearchRequest) ([][]string, error) {
						requestID = req.RequestID
						var work entity.ScriptEscrowWork
						err := db.Where("script_id = ? AND request_id = ?", script.ID, requestID).Take(&work).Error
						if err != nil || work.DoneAt != nil {
							t.Errorf("provider invoked without a pending durable claim: %+v %v", work, err)
						}
						return [][]string{{"A"}}, nil
					}}
				}, nil, func() {
					req := httptest.NewRequest(http.MethodPost, "/api/search?use=icodef&noRecord=1",
						strings.NewReader(`{"question":"fixture","options":["A","B"],"skipCache":true}`))
					req.RemoteAddr = "127.0.0.1:1234"
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Authorization", "Bearer "+run.Token)
					req.Header.Set("X-Script-Identity", identity)
					if async {
						resp, err := executeSearchTask(req)
						if err != nil || resp.Error != nil {
							t.Fatalf("async search failed: %+v %v", resp.Error, err)
						}
					} else {
						rec := httptest.NewRecorder()
						r := gin.New()
						r.POST("/api/search", Search)
						r.ServeHTTP(rec, req)
						if rec.Code != http.StatusOK {
							t.Fatalf("sync search status: %d", rec.Code)
						}
					}
				})
			if requestID == "" || loadEscrowWork(t, db, script.ID, requestID).DoneAt == nil {
				t.Fatal("a successful paid execution did not settle its work")
			}
			var escrow entity.ScriptEscrow
			if err := db.First(&escrow, "script_id = ?", script.ID).Error; err != nil || escrow.AvailableMicros != 77_500_000 {
				t.Fatalf("expected settled escrow 77500000, got %d (%v)", escrow.AvailableMicros, err)
			}
		})
	}
}

func TestEscrowExecutionAIClaimsAndDistinguishesUncertainResults(t *testing.T) {
	for _, async := range []bool{false, true} {
		mode := "sync"
		if async {
			mode = "async"
		}
		t.Run(mode, func(t *testing.T) {
			db, user, token, session := newScriptRuntimeBillingFixture(t, entity.ScriptBillingModeEscrow, 1)
			if err := db.AutoMigrate(&entity.ScriptEscrowWork{}, &entity.Log{}); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&entity.UserScript{}).Where("id = ?", session.ScriptID).Update("escrow_work_tracked", true).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&entity.ScriptEscrow{ScriptID: session.ScriptID, UserID: user.ID, AvailableMicros: 80_000_000, Revision: 1}).Error; err != nil {
				t.Fatal(err)
			}
			withEscrowTestPersistenceDB(t, db)
			originalAI, originalStore := runAIFallbackService, defaultAIFallbackTaskStore
			defaultAIFallbackTaskStore = newAIFallbackTaskStore(time.Minute, time.Now)
			t.Cleanup(func() { runAIFallbackService, defaultAIFallbackTaskStore = originalAI, originalStore })
			called := make(chan string, 2)
			runAIFallbackService = func(req model.SearchRequest) service.AIFallbackResult {
				var work entity.ScriptEscrowWork
				err := db.Where("script_id = ? AND request_id = ?", session.ScriptID, req.RequestID).Take(&work).Error
				if err != nil || work.DoneAt != nil {
					t.Errorf("AI provider invoked without a pending claim: %+v %v", work, err)
				}
				called <- req.RequestID
				if req.Question == "uncertain" {
					return service.AIFallbackResult{Error: &service.AIFallbackError{Code: service.AIFallbackErrorCodeUpstreamError}}
				}
				return service.BuildAIFallbackUnavailableResult()
			}
			for _, question := range []string{"known", "uncertain"} {
				rec := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(rec)
				ctx.Set("user", &user)
				ctx.Set("access_token", &token)
				ctx.Set("script_session", session)
				ctx.Request = httptest.NewRequest(http.MethodPost, "/api/ai-fallback",
					strings.NewReader(`{"question":"`+question+`","type":0,"skipCache":true}`))
				ctx.Request.Header.Set("Content-Type", "application/json")
				if async {
					CreateAIFallbackTask(ctx)
					var created aiFallbackTaskResponse
					if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.TaskID == "" {
						t.Fatalf("async AI admission: %d %v", rec.Code, err)
					}
					eventuallyAIFallbackTaskStatus(t, defaultAIFallbackTaskStore, created.TaskID, user.ID, aiFallbackTaskStatusFailed)
				} else {
					AIFallback(ctx)
					if rec.Code != http.StatusOK {
						t.Fatalf("sync AI status: %d", rec.Code)
					}
				}
				select {
				case id := <-called:
					work := loadEscrowWork(t, db, session.ScriptID, id)
					if (work.DoneAt == nil) != (question == "uncertain") {
						t.Fatalf("outcome %s did not correctly gate release", question)
					}
				default:
					t.Fatal("provider not reached")
				}
			}
		})
	}
}

func TestEscrowExecutionUncertainKnownChargesCompletesWorkAndReleasesOnClose(t *testing.T) {
	db, user, token, session := newScriptRuntimeBillingFixture(t, entity.ScriptBillingModeEscrow, 0)
	if err := db.AutoMigrate(&entity.ScriptEscrowWork{}, &entity.ScriptAddressReservation{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", session.ScriptID).Update("escrow_work_tracked", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.ScriptEscrow{ScriptID: session.ScriptID, UserID: user.ID, AvailableMicros: 80_000_000, Revision: 1}).Error; err != nil {
		t.Fatal(err)
	}
	ctx, err := loadAIFallbackBillingContextWithDB(db, user.ID, token.ID, session)
	if err != nil {
		t.Fatal(err)
	}
	ctx.escrowWorkTracked, ctx.RequestID = true, "fixture-uncertain-known-charge"
	ctx.escrowWorkUncertain = true
	if err := service.BeginScriptEscrowWorkWithDB(db, session.ScriptID, ctx.RequestID, session.ID); err != nil {
		t.Fatal(err)
	}
	charges := []searchBillingCharge{{Provider: "ai", Amount: 0.5, Snapshot: "provider=ai"}}
	if err := persistSearchBillingRecordsWithDB(db, ctx, charges); err != nil {
		t.Fatal(err)
	}
	if loadEscrowWork(t, db, session.ScriptID, ctx.RequestID).DoneAt == nil {
		t.Fatal("a committed billing transaction must complete the work row even when the provider outcome was uncertain")
	}
	var escrowBefore entity.ScriptEscrow
	if err := db.Where("script_id = ?", session.ScriptID).Take(&escrowBefore).Error; err != nil {
		t.Fatal(err)
	}
	if escrowBefore.AvailableMicros <= 0 || escrowBefore.AvailableMicros >= 80_000_000 {
		t.Fatalf("expected known charge to reduce escrow, got %d", escrowBefore.AvailableMicros)
	}
	closeResult, err := service.CloseUserScriptWithDB(db, user, session.ScriptID, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if closeResult.Status != service.ScriptCloseStatusRefunded || closeResult.RefundedMicros != escrowBefore.AvailableMicros {
		t.Fatalf("close did not release residual escrow: %+v (want refund %d)", closeResult, escrowBefore.AvailableMicros)
	}
	var escrowAfter entity.ScriptEscrow
	if err := db.Where("script_id = ?", session.ScriptID).Take(&escrowAfter).Error; err != nil {
		t.Fatal(err)
	}
	var wallet entity.User
	if err := db.Take(&wallet, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if escrowAfter.AvailableMicros != 0 || wallet.Balance != service.ScriptEscrowYuan(escrowBefore.AvailableMicros) {
		t.Fatalf("escrow/wallet mismatch after close: escrow=%d wallet=%.6f", escrowAfter.AvailableMicros, wallet.Balance)
	}
}

func TestEscrowAIConfigFailureSettlesBeforeAnyProviderDispatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		async      bool
		configFail bool
		status     int
		unknown    bool
		toolUsed   bool
	}{
		{name: "sync local config failure", configFail: true},
		{name: "async local config failure", async: true, configFail: true},
		{name: "sync rejected before inference", status: http.StatusBadRequest},
		{name: "async rate limited", async: true, status: http.StatusTooManyRequests},
		{name: "sync request timeout", status: http.StatusRequestTimeout},
		{name: "async AI gateway timeout", async: true, status: http.StatusGatewayTimeout},
		{name: "sync timeout after paid tool", status: http.StatusGatewayTimeout, toolUsed: true},
		{name: "async timeout after paid tool", async: true, status: http.StatusGatewayTimeout, toolUsed: true},
		{name: "dispatched outcome unknown", status: http.StatusServiceUnavailable, unknown: true},
		{name: "async dispatched outcome unknown", async: true, status: http.StatusServiceUnavailable, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// This isolated provider is intentionally loopback; no service
			// configuration outside this subtest is touched.
			t.Setenv("TIKU_ALLOW_PRIVATE_OUTBOUND", "true")
			db, user, token, session := newScriptRuntimeBillingFixture(t, entity.ScriptBillingModeEscrow, 1)
			if err := db.AutoMigrate(&entity.AISearchConfig{}, &entity.ScriptEscrowWork{}, &entity.ScriptAddressReservation{}, &entity.Log{}); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&entity.UserScript{}).Where("id = ?", session.ScriptID).Update("escrow_work_tracked", true).Error; err != nil {
				t.Fatal(err)
			}
			const reserved = 80_000_000
			var requests, configFaults atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				http.Error(w, "synthetic response", tc.status)
			}))
			t.Cleanup(provider.Close)
			for _, row := range []any{
				&entity.ScriptEscrow{ScriptID: session.ScriptID, UserID: user.ID, AvailableMicros: reserved, Revision: 1},
				&entity.ScriptEscrowEntry{ScriptID: session.ScriptID, UserID: user.ID, Kind: "freeze",
					OperationHash: strings.Repeat("9", 64), AmountMicros: reserved, EscrowAfterMicros: reserved,
					WalletBeforeMicros: reserved + 1_000_000, WalletAfterMicros: 1_000_000},
				&entity.AISearchConfig{Provider: "ai", Enabled: true, BaseURL: provider.URL + "/v1", APIKey: "fixture-key", Model: "fixture-model"},
				&entity.SystemSetting{Key: service.MaxAISearchRetriesSettingKey, Value: "1"},
			} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			const fault = "synthetic precise AI config database failure"
			if tc.configFail {
				if err := db.Callback().Query().Before("gorm:query").Register("fixture:fail-just-ai-config-read", func(tx *gorm.DB) {
					if tx.Statement.Table == entity.TableNameAISearchConfig {
						configFaults.Add(1)
						_ = tx.AddError(errors.New(fault))
					}
				}); err != nil {
					t.Fatal(err)
				}
			}

			withEscrowTestPersistenceDB(t, db)
			oldService, oldStore := runAIFallbackService, defaultAIFallbackTaskStore
			defaultAIFallbackTaskStore = newAIFallbackTaskStore(time.Minute, time.Now)
			t.Cleanup(func() { runAIFallbackService, defaultAIFallbackTaskStore = oldService, oldStore })
			called := make(chan string, 1)
			runAIFallbackService = func(req model.SearchRequest) service.AIFallbackResult {
				called <- req.RequestID
				result := service.SearchAIFallbackWithDB(db, req)
				if tc.toolUsed {
					result.Usage.TikuSearchCalls = []search.AITikuSearchCallUsage{{Status: "success", Provider: "local", Delivered: 1, UnitPrice: .01}}
				}
				return result
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set("user", &user)
			c.Set("access_token", &token)
			c.Set("script_session", session)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/ai-fallback",
				strings.NewReader(`{"question":"owned synthetic question","type":0,"skipCache":true}`))
			c.Request.Header.Set("Content-Type", "application/json")
			var failure *service.AIFallbackError
			if tc.async {
				CreateAIFallbackTask(c)
				var created aiFallbackTaskResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusAccepted || created.TaskID == "" {
					t.Fatalf("async admission: HTTP %d %s", rec.Code, rec.Body)
				}
				eventuallyAIFallbackTaskStatus(t, defaultAIFallbackTaskStore, created.TaskID, user.ID, aiFallbackTaskStatusFailed)
				finished, err := defaultAIFallbackTaskStore.get(created.TaskID, user.ID)
				if err != nil {
					t.Fatal(err)
				}
				failure = buildAIFallbackTaskResponse(finished).Error
			} else {
				AIFallback(c)
				var result service.AIFallbackResult
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK {
					t.Fatalf("sync response: HTTP %d %s", rec.Code, rec.Body)
				}
				failure = result.Error
			}
			if failure == nil || failure.Code != service.AIFallbackErrorCodeUpstreamError || failure.Message != pkgerrors.PublicSearchFailureMessage {
				t.Fatalf("expected unchanged public upstream error, got %+v", failure)
			}
			var requestID string
			select {
			case requestID = <-called:
			default:
				t.Fatal("fixture did not reach the real AI service")
			}
			if tc.configFail && (configFaults.Load() != 1 || requests.Load() != 0) {
				t.Fatalf("expected only the local configuration failure; config faults=%d provider calls=%d", configFaults.Load(), requests.Load())
			}
			if !tc.configFail && requests.Load() == 0 {
				t.Fatal("negative control must actually reach the loopback mock provider")
			}
			work := loadEscrowWork(t, db, session.ScriptID, requestID)
			wantState := entity.EscrowWorkDone
			if tc.unknown {
				wantState = entity.EscrowWorkUnknown
			}
			if work.State != wantState {
				t.Fatalf("work state=%q want %q", work.State, wantState)
			}
			if (work.DoneAt == nil) != tc.unknown {
				t.Fatalf("work done=%v after %d local config faults and %d provider calls", work.DoneAt != nil, configFaults.Load(), requests.Load())
			}
			var charges, wantCharges, paidMicros int64
			if tc.toolUsed {
				wantCharges, paidMicros = 1, 10_000
			}
			if err := db.Model(&entity.BillingRecord{}).Count(&charges).Error; err != nil || charges != wantCharges {
				t.Fatalf("committed bills=%d want=%d err=%v", charges, wantCharges, err)
			}
			closeResult, err := service.CloseUserScriptWithDB(db, user, session.ScriptID, session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.unknown && closeResult.Status != service.ScriptCloseStatusSettling {
				t.Fatalf("an unverified upstream outcome must block close, got %+v", closeResult)
			}
			if !tc.unknown && closeResult.Status != service.ScriptCloseStatusSettling &&
				(closeResult.Status != service.ScriptCloseStatusRefunded || closeResult.RefundedMicros != reserved-paidMicros) {
				t.Fatalf("expected closing or immediate confirmed full refund, got %+v", closeResult)
			}
			for i := 0; i < 2; i++ {
				if err := service.FinalizeClosingScriptEscrowsWithDB(db, 16); err != nil {
					t.Fatal(err)
				}
			}
			var escrow entity.ScriptEscrow
			if err := db.Where("script_id = ?", session.ScriptID).Take(&escrow).Error; err != nil {
				t.Fatal(err)
			}
			wantBalance := int64(reserved)
			if !tc.unknown {
				wantBalance = 0
			}
			if escrow.AvailableMicros != wantBalance {
				t.Fatalf("after real close sweep escrow=%d, want %d", escrow.AvailableMicros, wantBalance)
			}
			var wallet entity.User
			if err := db.Take(&wallet, user.ID).Error; err != nil {
				t.Fatal(err)
			}
			if wallet.Balance != 1+service.ScriptEscrowYuan(reserved-wantBalance-paidMicros) {
				t.Fatalf("close sweep moved wallet by the wrong amount: %v", wallet.Balance)
			}
			t.Logf("config faults=%d; provider calls=%d; bills=%d; work done=%t; close=%s; escrow=%d; wallet=%.2f",
				configFaults.Load(), requests.Load(), charges, work.DoneAt != nil, closeResult.Status, escrow.AvailableMicros, wallet.Balance)
		})
	}
}

func TestEscrowExecutionBillingRetryCompletesWorkAtomically(t *testing.T) {
	db, user, token, session := newScriptRuntimeBillingFixture(t, entity.ScriptBillingModeEscrow, 1)
	if err := db.AutoMigrate(&entity.ScriptEscrowWork{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", session.ScriptID).Update("escrow_work_tracked", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.ScriptEscrow{ScriptID: session.ScriptID, UserID: user.ID, AvailableMicros: 80_000_000, Revision: 1}).Error; err != nil {
		t.Fatal(err)
	}
	ctx, err := loadAIFallbackBillingContextWithDB(db, user.ID, token.ID, session)
	if err != nil {
		t.Fatal(err)
	}
	ctx.escrowWorkTracked, ctx.RequestID = true, "fixture-retry-work"
	if err := service.BeginScriptEscrowWorkWithDB(db, session.ScriptID, ctx.RequestID, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&session).Update("revoked_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&token).Update("status", "disabled").Error; err != nil {
		t.Fatal(err)
	}
	if err := service.BeginScriptEscrowWorkWithDB(db, session.ScriptID, "must-not-admit", session.ID); !errors.Is(err, service.ErrScriptEscrowWorkDenied) {
		t.Fatalf("revoked run admitted a replacement work: %v", err)
	}
	failOnce := true
	if err := db.Callback().Update().Before("gorm:update").Register("fixture:fail-first-work-completion", func(tx *gorm.DB) {
		if tx.Statement.Table == (&entity.ScriptEscrowWork{}).TableName() && failOnce {
			failOnce = false
			tx.AddError(driver.ErrBadConn)
		}
	}); err != nil {
		t.Fatal(err)
	}
	queue := newSearchBillingRetryQueue()
	charges := []searchBillingCharge{{Provider: "fixture", Amount: 0.5}}
	if queued, err := persistSearchBillingRecordsWithRetry(db, ctx, charges, queue); !queued || !errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("transient work write must retain pending retry: %t %v", queued, err)
	}
	var bills int64
	if err := db.Model(&entity.BillingRecord{}).Count(&bills).Error; err != nil || bills != 0 || loadEscrowWork(t, db, session.ScriptID, ctx.RequestID).DoneAt != nil {
		t.Fatalf("work write failure must roll back billing: bills=%d %v", bills, err)
	}
	if !queue.processDue(context.Background(), time.Now().Add(time.Minute)) || queue.pendingCount() != 0 {
		t.Fatal("retry did not finish")
	}
	if err := db.Model(&entity.BillingRecord{}).Count(&bills).Error; err != nil || bills != 1 ||
		loadEscrowWork(t, db, session.ScriptID, ctx.RequestID).DoneAt == nil {
		t.Fatalf("retry must persist exactly one bill and complete work: bills=%d %v", bills, err)
	}
}
