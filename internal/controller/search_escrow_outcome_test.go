package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
	"gorm.io/gorm"
)

// Keep admission, response classification, billing and close on the same
// isolated database. The synthetic provider errors never reach the network.
func TestEscrowSearchOutcomeMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, use        string
		aiErr            error
		directErr        error
		price            float64
		measuredModelFee bool
		unknown          bool
	}{
		{name: "AI timeout", use: "ai", aiErr: context.DeadlineExceeded},
		{name: "AI timeout after a billed model round", use: "ai", aiErr: context.DeadlineExceeded, measuredModelFee: true},
		{name: "AI timeout plus free hit", use: "ai,icodef", aiErr: context.DeadlineExceeded},
		{name: "AI timeout plus paid hit", use: "ai,icodef", aiErr: context.DeadlineExceeded, price: .02},
		{name: "AI disconnected", use: "ai", aiErr: io.ErrUnexpectedEOF, unknown: true},
		{name: "AI disconnected plus free hit", use: "ai,icodef", aiErr: io.ErrUnexpectedEOF, unknown: true},
		{name: "AI disconnected plus paid hit", use: "ai,icodef", aiErr: io.ErrUnexpectedEOF, price: .02},
		{name: "direct timeout", use: "icodef", directErr: context.DeadlineExceeded, unknown: true},
		{name: "direct rate limit", use: "icodef", directErr: pkgerrors.ErrTargetAPIFlow},
		{name: "local SQL error", use: "local"},
		{name: "invalid rendered header", use: "custom_invalid"},
	} {
		for _, async := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/async=%t", tc.name, async), func(t *testing.T) {
				db, user, token, session := newScriptRuntimeBillingFixture(t, entity.ScriptBillingModeEscrow, 0)
				must := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				must(db.AutoMigrate(&entity.ScriptEscrowWork{}, &entity.ScriptAddressReservation{}, &entity.Log{}, &entity.Announcement{}, &entity.Tiku{}))
				must(db.Model(&entity.UserScript{}).Where("id=?", session.ScriptID).Update("escrow_work_tracked", true).Error)
				const reserved = 80_000_000
				must(db.Create(&entity.ScriptEscrow{ScriptID: session.ScriptID, UserID: user.ID, AvailableMicros: reserved, Revision: 1}).Error)
				must(db.Create(&entity.ScriptEscrowEntry{ScriptID: session.ScriptID, UserID: user.ID, Kind: "freeze", OperationHash: strings.Repeat("b", 64), AmountMicros: reserved, EscrowAfterMicros: reserved, WalletBeforeMicros: reserved}).Error)
				must(db.Create(&entity.SystemSetting{Key: "record_empty_answer", Value: "true"}).Error)
				withEscrowTestPersistenceDB(t, db)
				if tc.measuredModelFee {
					must(db.AutoMigrate(&entity.AIModelPrice{}))
					must(service.EnsureDefaultAIModelPricesWithDB(db))
				}
				billing, err := loadAIFallbackBillingContextWithDB(db, user.ID, token.ID, session)
				must(err)
				oldResolve, oldAI, oldBindings := resolveSearchRequestContext, searchAIAnswer, buildSearchClientBindings
				t.Cleanup(func() {
					resolveSearchRequestContext, searchAIAnswer, buildSearchClientBindings = oldResolve, oldAI, oldBindings
					invalidateSearchResultCaches("")
				})
				const requestID = "fixture-escrow-outcome"
				resolveSearchRequestContext = func(_ context.Context, _, _ string, q url.Values) (resolvedSearchRequestContext, error) {
					return resolvedSearchRequestContext{
						RequestID: requestID, UserID: user.ID, AccessTokenID: token.ID, ScriptID: session.ScriptID, ScriptSessionID: session.ID, ScriptBilling: billing.ScriptBilling,
						SearchMode: detectSearchMode(q), UsedDefaultAI: true, AIConfig: service.AISearchRequestConfig{BaseURL: "https://fixture.invalid", APIKey: "synthetic", Model: "gpt-4o-mini"},
						EnabledSearchProviders: []string{"local", "icodef", "custom_invalid"}, Tokens: map[string]string{"icodef": "synthetic"},
						Channels: []service.SearchAccountConfigView{{Provider: "local"}, {Provider: "icodef", FlatPrice: tc.price}, {Provider: "custom_invalid"}, {Provider: "ai"}},
					}, nil
				}
				if tc.use == "local" {
					must(db.Callback().Query().Before("gorm:query").Register("fixture:local_read_error", func(tx *gorm.DB) {
						if tx.Statement.Table == "tiku" {
							_ = tx.AddError(errors.New("local query unavailable"))
						}
					}))
				}
				buildSearchClientBindings = func(resolvedSearchRequestContext, string) []searchClientBinding {
					if tc.use == "custom_invalid" {
						template := &search.API{Method: "GET", URL: "http://127.0.0.1:8060", Answer: "rows", Headers: []search.KV{{Key: "X-Input", Value: "${question}"}}}
						return []searchClientBinding{{Provider: "custom_invalid", Search: search.RemoteChannel("custom_invalid", "", template, "")}}
					}
					return []searchClientBinding{{Provider: "icodef", Search: func(model.SearchRequest) ([][]string, error) {
						if tc.directErr != nil {
							return nil, tc.directErr
						}
						return [][]string{{"答案"}}, nil
					}}}
				}
				searchAIAnswer = func(resolvedSearchRequestContext, model.SearchRequest) ([][]string, search.AISearchUsage, error) {
					var usage search.AISearchUsage
					if tc.measuredModelFee {
						usage.InputTokens = 100000
						usage.TotalTokens = 100000
					}
					return nil, usage, tc.aiErr
				}
				uri := "/api/search?use=" + tc.use
				const body = `{"question":"fixture\nmultiline","type":4,"skipCache":true}`
				var response model.SearchResponse
				if async {
					req := httptest.NewRequest(http.MethodPost, uri, strings.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					response, err = executeSearchTask(req)
					must(err)
				} else {
					response = performSearchRequest(t, uri, body, "Basic synthetic")
				}
				if tc.use == "local" {
					must(db.Callback().Query().Remove("fixture:local_read_error"))
				}
				wantHit := selectedProvider(tc.use, "icodef") && tc.directErr == nil
				if (response.Error == nil) != wantHit || (len(response.Answer.BestAnswer) > 0) != wantHit {
					t.Fatalf("unexpected public result: %+v", response)
				}
				var bills, questions int64
				must(db.Model(&entity.BillingRecord{}).Count(&bills).Error)
				must(db.Model(&entity.Tiku{}).Count(&questions).Error)
				wantRows := int64(0)
				if wantHit {
					wantRows = 1
				}
				wantBills := wantRows
				charged := int64(tc.price * 1e6)
				if tc.measuredModelFee {
					wantBills++
					charged += 15000
				}
				if bills != wantBills || questions != wantRows {
					t.Fatalf("bills=%d want=%d questions=%d want=%d", bills, wantBills, questions, wantRows)
				}
				work := loadEscrowWork(t, db, session.ScriptID, requestID)
				wantState := entity.EscrowWorkDone
				if tc.unknown {
					wantState = entity.EscrowWorkUnknown
				}
				if work.State != wantState || (work.DoneAt == nil) != tc.unknown {
					t.Fatalf("work state=%s done=%v want=%s", work.State, work.DoneAt, wantState)
				}
				closed, err := service.CloseUserScriptWithDB(db, user, session.ScriptID, session.ID)
				must(err)
				must(service.FinalizeClosingScriptEscrowsWithDB(db, 16))
				var account entity.ScriptEscrow
				must(db.Where("script_id=?", session.ScriptID).Take(&account).Error)
				if tc.unknown {
					if closed.Status != service.ScriptCloseStatusSettling || account.AvailableMicros != reserved {
						t.Fatalf("unresolved work released: %+v", closed)
					}
				} else if account.AvailableMicros != 0 || closed.RefundedMicros != reserved-charged {
					t.Fatalf("incorrect finalization %+v", closed)
				}
			})
		}
	}
}

// Price lookup failed after the provider executed. Neither an empty result
// nor a missing cost must be treated as a confirmed zero-cost execution.
func TestEscrowUnresolvedPriceMarksConflict(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback=%t", fallback), func(t *testing.T) {
			db, _, session, ctx := admittedEscrowRequest(t)
			withEscrowTestPersistenceDB(t, db)
			if err := db.AutoMigrate(&entity.AIModelPrice{}, &entity.Log{}); err != nil {
				t.Fatal(err)
			}
			if err := service.EnsureDefaultAIModelPricesWithDB(db); err != nil {
				t.Fatal(err)
			}
			if err := db.Callback().Query().Before("gorm:query").Register("fixture:price_unavailable", func(tx *gorm.DB) {
				if tx.Statement.Table == "ai_model_prices" {
					_ = tx.AddError(errors.New("fixture price read failure"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			usage := search.AISearchUsage{InputTokens: 1000, TotalTokens: 1000}
			req := model.SearchRequest{Question: "fixture", Type: 4, RequestID: ctx.RequestID}
			if fallback {
				ctx.RequestID = ""
				_, _, err := persistAIFallbackBillingWithWarning(ctx, req.RequestID, req, service.AIFallbackResult{Model: "gpt-4o-mini", Usage: usage, Error: &service.AIFallbackError{Code: service.AIFallbackErrorCodeUpstreamError}})
				if err == nil {
					t.Fatal("unresolved price treated as a valid price")
				}
			} else {
				resolved := resolvedSearchRequestContext{UserID: ctx.UserID, AccessTokenID: ctx.AccessTokenID, RequestID: ctx.RequestID, ScriptID: session.ScriptID, ScriptSessionID: session.ID,
					ScriptBilling: ctx.ScriptBilling, SearchMode: searchModeAI, escrowWorkTracked: true, UsedDefaultAI: true, AIConfig: service.AISearchRequestConfig{Model: "gpt-4o-mini"}}
				_, _, _ = persistCompletedSearchBilling(resolved, "ai", true, req, nil, false, usage, false, "127.0.0.1", searchAuditMetadata{})
			}
			if work := loadEscrowWork(t, db, session.ScriptID, req.RequestID); work.DoneAt != nil || work.State != entity.EscrowWorkConflict {
				t.Fatalf("unresolved charge state=%q done=%v", work.State, work.DoneAt)
			}
		})
	}
}
