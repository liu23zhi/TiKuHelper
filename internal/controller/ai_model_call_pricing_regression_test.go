package controller

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	searchpkg "github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/model"
	"gorm.io/gorm"
)

func TestResolveCompletedAIBillingChargePricesDistinctModelsPerCall(t *testing.T) {
	for _, staged := range []bool{false, true} {
		name := "unstaged"
		if staged {
			name = "staged"
		}
		t.Run(name, func(t *testing.T) {
			db := newUserControllerTestDB(t)
			if err := db.AutoMigrate(&entity.AIModelPrice{}, &entity.SystemSetting{}); err != nil {
				t.Fatalf("migrate ai model price tables: %v", err)
			}
			// Mark defaults seeded so test prices are isolated and deterministic.
			if _, err := service.CreateAIModelPriceWithDB(db, service.CreateAIModelPriceInput{
				ModelName:   "model-primary",
				DisplayName: "Primary",
				InputPrice:  10,
				OutputPrice: 20,
				Multiplier:  1,
			}); err != nil {
				t.Fatalf("seed primary price: %v", err)
			}
			if _, err := service.CreateAIModelPriceWithDB(db, service.CreateAIModelPriceInput{
				ModelName:   "model-backup",
				DisplayName: "Backup",
				InputPrice:  1,
				OutputPrice: 2,
				Multiplier:  2,
			}); err != nil {
				t.Fatalf("seed backup price: %v", err)
			}
			stagedVal := "false"
			if staged {
				stagedVal = "true"
			}
			if err := db.Create(&entity.SystemSetting{
				Key:   service.AIStagedTokenBillingEnabledSettingKey,
				Value: stagedVal,
			}).Error; err != nil {
				t.Fatalf("seed staged setting: %v", err)
			}

			// Call 1: model-primary (10/M in, 20/M out, mult 1) -> 500k in + 500k out = 5 + 10 = 15.0 (1M tokens -> 0.3x when staged = 4.5)
			// Call 2: model-backup  (2/M in, 4/M out after 2x mult) -> 1000 in + 1000 out = 0.002 + 0.004 = 0.006 (2000 tokens -> 4x when staged = 0.024)
			usage := searchpkg.AISearchUsage{
				InputTokens:  501_000,
				OutputTokens: 501_000,
				TotalTokens:  1_002_000,
				ModelCalls: []searchpkg.AIModelCallUsage{
					{Index: 1, Model: "model-primary", InputTokens: 500_000, OutputTokens: 500_000, TotalTokens: 1_000_000},
					{Index: 2, Model: "model-backup", InputTokens: 1_000, OutputTokens: 1_000, TotalTokens: 2_000},
				},
				Trace: []searchpkg.AISearchTrace{
					{Stage: "model_response", Model: "model-primary", ModelCallIndex: 1, InputTokens: 500_000, OutputTokens: 500_000, TotalTokens: 1_000_000},
					{Stage: "model_response", Model: "model-backup", ModelCallIndex: 2, InputTokens: 1_000, OutputTokens: 1_000, TotalTokens: 2_000},
				},
			}
			resolved := resolvedSearchRequestContext{
				RequestID: "p1-11-" + name,
				AIConfig:  service.AISearchRequestConfig{Model: "model-primary"},
			}

			got, err := resolveCompletedAIBillingCharge(db, resolved, model.SearchRequest{Question: "q"}, usage)
			if err != nil {
				t.Fatalf("resolveCompletedAIBillingCharge: %v", err)
			}
			if got.UnpricedModel || len(got.UnpricedModels) != 0 {
				t.Fatalf("expected all executed models priced, got unpriced=%t models=%v", got.UnpricedModel, got.UnpricedModels)
			}

			wantAmount := 15.006
			if staged {
				wantAmount = 4.524 // 15.0*0.3 + 0.006*4.0
			}
			if math.Abs(got.Charge.Amount-wantAmount) > 1e-6 {
				t.Fatalf("%s: expected amount %.6f, got %.6f (calls=%+v)", name, wantAmount, got.Charge.Amount, got.StagedBilling.Calls)
			}
			if len(got.StagedBilling.Calls) != 2 {
				t.Fatalf("expected 2 call breakdowns, got %+v", got.StagedBilling.Calls)
			}
			if math.Abs(got.StagedBilling.Calls[0].BaseAmount-15.0) > 1e-6 || math.Abs(got.StagedBilling.Calls[1].BaseAmount-0.006) > 1e-6 {
				t.Fatalf("expected per-model base amounts 15.0 and 0.006, got %+v", got.StagedBilling.Calls)
			}
			if staged {
				if got.Trace[0].FinalMultiplier != 0.3 || got.Trace[1].FinalMultiplier != 8.0 {
					t.Fatalf("expected per-call final multipliers 0.3 and 8.0 (2x * 4x), got %+v", got.Trace)
				}
			}
		})
	}
}

func TestResolveCompletedAIBillingChargeWarnsPerUnpricedExecutedModel(t *testing.T) {
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.AIModelPrice{}, &entity.SystemSetting{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := service.CreateAIModelPriceWithDB(db, service.CreateAIModelPriceInput{
		ModelName:   "model-priced",
		DisplayName: "Priced",
		InputPrice:  2,
		OutputPrice: 4,
		Multiplier:  1,
	}); err != nil {
		t.Fatalf("seed price: %v", err)
	}
	if err := db.Create(&entity.SystemSetting{
		Key:   service.AIStagedTokenBillingEnabledSettingKey,
		Value: "false",
	}).Error; err != nil {
		t.Fatalf("seed staged setting: %v", err)
	}

	// Case 1: primary priced + backup unpriced -> primary is billed, backup is 0, warning names backup.
	usage := searchpkg.AISearchUsage{
		InputTokens:  1_500_000,
		OutputTokens: 500_000,
		TotalTokens:  2_000_000,
		ModelCalls: []searchpkg.AIModelCallUsage{
			{Index: 1, Model: "model-priced", InputTokens: 1_000_000, OutputTokens: 0, TotalTokens: 1_000_000},
			{Index: 2, Model: "backup-unpriced", InputTokens: 500_000, OutputTokens: 500_000, TotalTokens: 1_000_000},
		},
		Trace: []searchpkg.AISearchTrace{
			{Stage: "model_response", Model: "model-priced", ModelCallIndex: 1, InputTokens: 1_000_000, TotalTokens: 1_000_000},
			{Stage: "model_response", Model: "backup-unpriced", ModelCallIndex: 2, InputTokens: 500_000, OutputTokens: 500_000, TotalTokens: 1_000_000},
		},
	}
	resolved := resolvedSearchRequestContext{
		RequestID: "p1-11-partial-unpriced",
		AIConfig:  service.AISearchRequestConfig{Model: "model-priced"},
	}
	got, err := resolveCompletedAIBillingCharge(db, resolved, model.SearchRequest{Question: "q"}, usage)
	if err != nil {
		t.Fatalf("resolveCompletedAIBillingCharge: %v", err)
	}
	if !got.UnpricedModel || len(got.UnpricedModels) != 1 || got.UnpricedModels[0] != "backup-unpriced" {
		t.Fatalf("expected unpriced=[backup-unpriced], got flag=%t models=%v", got.UnpricedModel, got.UnpricedModels)
	}
	if math.Abs(got.Charge.Amount-2.0) > 1e-6 {
		t.Fatalf("priced call must still be billed at 2.0 while unpriced backup is 0, got %.6f", got.Charge.Amount)
	}
	if !got.Trace[0].MultiplierApplicable || got.Trace[1].MultiplierApplicable || got.Trace[1].StageBillingMode != "unpriced" {
		t.Fatalf("expected per-call trace pricing status, got %+v", got.Trace)
	}
	warn := buildUnpricedAIModelsWarning(got.UnpricedModels, got.Charge.ModelName)
	if !strings.Contains(warn, "backup-unpriced") || strings.Contains(warn, "model-priced") {
		t.Fatalf("warning must name only the unpriced executed model, got %q", warn)
	}

	// Case 2: two distinct unpriced models executed -> warning mentions both.
	bothUnpriced := searchpkg.AISearchUsage{
		InputTokens: 2000,
		TotalTokens: 2000,
		ModelCalls: []searchpkg.AIModelCallUsage{
			{Index: 1, Model: "unpriced-a", InputTokens: 1000, TotalTokens: 1000},
			{Index: 2, Model: "unpriced-b", InputTokens: 1000, TotalTokens: 1000},
		},
	}
	gotBoth, err := resolveCompletedAIBillingCharge(db, resolved, model.SearchRequest{Question: "q"}, bothUnpriced)
	if err != nil {
		t.Fatalf("resolve both unpriced: %v", err)
	}
	if !gotBoth.UnpricedModel || len(gotBoth.UnpricedModels) != 2 {
		t.Fatalf("expected 2 unpriced models, got %+v", gotBoth.UnpricedModels)
	}
	warnBoth := buildUnpricedAIModelsWarning(gotBoth.UnpricedModels, gotBoth.Charge.ModelName)
	if !strings.Contains(warnBoth, "unpriced-a") || !strings.Contains(warnBoth, "unpriced-b") {
		t.Fatalf("warning must mention every unpriced executed model, got %q", warnBoth)
	}

	// Case 3: primary unpriced never executed (failed before response), only priced backup executed.
	backupOnly := searchpkg.AISearchUsage{
		InputTokens: 1_000_000,
		TotalTokens: 1_000_000,
		ModelCalls: []searchpkg.AIModelCallUsage{
			{Index: 1, Model: "model-priced", InputTokens: 1_000_000, TotalTokens: 1_000_000},
		},
	}
	gotBackupOnly, err := resolveCompletedAIBillingCharge(db, resolvedSearchRequestContext{
		RequestID: "p1-11-backup-only",
		AIConfig:  service.AISearchRequestConfig{Model: "primary-unpriced"},
	}, model.SearchRequest{Question: "q"}, backupOnly)
	if err != nil {
		t.Fatalf("resolve backup-only: %v", err)
	}
	if gotBackupOnly.UnpricedModel || len(gotBackupOnly.UnpricedModels) != 0 {
		t.Fatalf("unexecuted primary must not trigger unpriced warning: %+v", gotBackupOnly.UnpricedModels)
	}
	if math.Abs(gotBackupOnly.Charge.Amount-2.0) > 1e-6 || gotBackupOnly.Charge.ModelName != "model-priced" {
		t.Fatalf("expected backup model billed at 2.0 with ModelName=model-priced, got amount=%v model=%q", gotBackupOnly.Charge.Amount, gotBackupOnly.Charge.ModelName)
	}
}

func TestCreateTicketRefundRoutesAllocationsWithoutOrderIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(
		&entity.RechargeOrder{},
		&entity.Ticket{},
		&entity.TicketMessage{},
		&entity.TicketRefund{},
		&entity.TicketRefundOrderLine{},
		&entity.TicketRefundLedger{},
		&entity.TicketRefundProof{},
		&entity.BillingRecord{},
	); err != nil {
		t.Fatalf("migrate refund tables: %v", err)
	}
	origDB := ticketRefundDB
	ticketRefundDB = func() *gorm.DB { return db }
	t.Cleanup(func() { ticketRefundDB = origDB })

	user := entity.User{ID: 77, Username: "alloc_user", Role: "user", Status: "enabled", Balance: 20}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	paidAt := time.Now().Add(-time.Hour)
	orders := []entity.RechargeOrder{
		{
			ID: 101, UserID: user.ID, OrderNo: "alloc-ord-1", PaymentProvider: "epay",
			Status: "paid", Amount: 10, PaidAt: &paidAt, ThirdPartyOrderNo: "tp-1",
			PaymentMethodNameSnapshot: "支付宝",
		},
		{
			ID: 102, UserID: user.ID, OrderNo: "alloc-ord-2", PaymentProvider: "epay",
			Status: "paid", Amount: 10, PaidAt: &paidAt, ThirdPartyOrderNo: "tp-2",
			PaymentMethodNameSnapshot: "支付宝",
		},
	}
	if err := db.Create(&orders).Error; err != nil {
		t.Fatal(err)
	}

	payload := `{"kind":"original","requestedCents":1000,"allocations":[{"orderId":101,"cents":750},{"orderId":102,"cents":250}],"reason":"跨单分摊退款"}`
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/ticket-refunds", bytes.NewBufferString(payload))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("user", &user)

	CreateTicketRefund(ctx)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("allocations-only CreateTicketRefund must return 201, got %d %s", recorder.Code, recorder.Body.String())
	}
	var resp struct {
		Count int                    `json:"count"`
		Items []ticketRefundResponse `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Count != 2 || len(resp.Items) != 2 {
		t.Fatalf("expected 2 created refund rows, got %+v", resp)
	}
	if resp.Items[0].RequestedCents != 750 || resp.Items[1].RequestedCents != 250 {
		t.Fatalf("expected per-order requestedCents 750 and 250, got %+v", resp.Items)
	}
}

type stubPostgresControllerDialector struct{ gorm.Dialector }

func (stubPostgresControllerDialector) Name() string { return "postgres" }

func TestControllerSearchCallersUseStrposOnPostgres(t *testing.T) {
	base := newUserControllerTestDB(t)
	cfg := *base.Config
	cfg.Dialector = stubPostgresControllerDialector{Dialector: base.Config.Dialector}
	cfg.DryRun = true
	pg := base.Session(&gorm.Session{NewDB: true, DryRun: true})
	pg.Config = &cfg

	admin := &entity.User{ID: 1, Role: "admin", Status: "enabled"}
	logSQL := buildLogListQueryWithFilter(pg.Model(&entity.Log{}), admin, logListFilter{Keyword: "alice"}).
		Find(&[]entity.Log{}).Statement.SQL.String()
	if !strings.Contains(logSQL, "STRPOS(") || strings.Contains(logSQL, "INSTR(") {
		t.Fatalf("buildLogListQueryWithFilter must emit STRPOS on postgres, got %q", logSQL)
	}

	archSQL := buildArchivedUserListQuery(pg, "", "alice", nil, nil).
		Find(&[]archivedUserRow{}).Statement.SQL.String()
	if !strings.Contains(archSQL, "STRPOS(") || strings.Contains(archSQL, "INSTR(") {
		t.Fatalf("buildArchivedUserListQuery must emit STRPOS on postgres, got %q", archSQL)
	}
}
