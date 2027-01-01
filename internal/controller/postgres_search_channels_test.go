package controller

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Use the production PostgreSQL schema and callback verifier. All funds,
// payment signatures, AI streams and question-bank responses are synthetic.
func TestPostgresSearchChannelBilling(t *testing.T) {
	withPostgresController(t, runPGSearchBilling)
}

func withPostgresController(t *testing.T, run func(*testing.T, *gorm.DB, *url.URL)) {
	t.Helper()
	raw := os.Getenv("TIKU_TEST_POSTGRES_DSN")
	if raw == "" {
		t.Skip("TIKU_TEST_POSTGRES_DSN is unset")
	}
	if schema := os.Getenv("TIKU_PG_SEARCH_SCHEMA"); schema != "" {
		db, u := postgresControllerDB(t, schema)
		defer registry.CloseDB()
		run(t, db, u)
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("invalid PostgreSQL test URL")
	}
	root, err := gorm.Open(postgres.Open(raw), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("cannot connect to PostgreSQL test server")
	}
	pool, err := root.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	schema := "test_search_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	q := u.Query()
	q.Set("search_path", schema)
	q.Set("TimeZone", "UTC")
	u.RawQuery = q.Encode()
	// Registry, DAO, model prices and result caches are process globals.
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.timeout=90s")
	child.Dir = t.TempDir()
	child.Env = append(os.Environ(), "SQL_DSN="+u.String(), "TIKU_PG_SEARCH_SCHEMA="+schema)
	out, err := child.CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "_test.go:") || strings.Contains(line, "SQLSTATE") {
			t.Log(line)
		}
	}
	if err != nil {
		t.Fatal("PostgreSQL controller test failed", err)
	}
}

func postgresControllerDB(t *testing.T, schema string) (*gorm.DB, *url.URL) {
	t.Helper()
	cfg, err := registry.ConfigWithError()
	if err != nil || cfg.Database.Driver != "postgres" {
		t.Fatal("test schema configuration missing")
	}
	u, err := url.Parse(cfg.Database.DSN)
	if err != nil || !strings.HasPrefix(schema, "test_search_") || u.Query().Get("search_path") != schema {
		t.Fatal("test schema mismatch")
	}
	if _, err := uuid.Parse(strings.TrimPrefix(schema, "test_search_")); err != nil {
		t.Fatal("invalid schema nonce")
	}
	db, err := registry.RegisterDBWithError(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var current string
	if err := db.Raw("SELECT current_schema()").Scan(&current).Error; err != nil || current != schema {
		t.Fatal("not using the private schema")
	}
	dao.SetDefault(db)
	return db, u
}

func runPGSearchBilling(t *testing.T, db *gorm.DB, u *url.URL) {
	owner := seedControllerUser(t, db, 0, "pg-channel-user", "user")
	token := seedControllerTokenForUser(t, db, owner, "channel-owner", 0)
	signatureKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := x509.MarshalPKIXPublicKey(&signatureKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		service.EPayPartnerIDSettingKey:         "10001",
		service.EPayPlatformPublicKeySettingKey: base64.StdEncoding.EncodeToString(publicKey),
	} {
		if err := db.Where(map[string]any{"key": key}).Assign(entity.SystemSetting{Value: value}).FirstOrCreate(&entity.SystemSetting{Key: key}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.ReplaceRechargePromotionTierRulesWithDB(db, []service.RechargePromotionTierInput{{Threshold: 1, Rate: .018}}); err != nil {
		t.Fatal(err)
	}
	order := entity.RechargeOrder{UserID: owner.ID, OrderNo: "pg_search_order", Amount: 1, PaymentProvider: service.DefaultPaymentProvider, Status: "pending"}
	if err := db.Create(&order).Error; err != nil {
		t.Fatal(err)
	}
	notify := url.Values{"money": {"1.00"}, "out_trade_no": {order.OrderNo}, "pid": {"10001"}, "trade_no": {"pg_search_trade"}, "trade_status": {"TRADE_SUCCESS"}, "type": {"alipay"}}
	hash := sha256.Sum256([]byte(notify.Encode()))
	signature, err := rsa.SignPKCS1v15(rand.Reader, signatureKey, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	notify.Set("sign_type", "RSA")
	notify.Set("sign", base64.StdEncoding.EncodeToString(signature))
	for i := 0; i < 2; i++ {
		if ack, err := service.HandleRechargePaymentNotifyWithDB(db, notify); err != nil || !ack {
			t.Fatalf("callback %d: ack=%t err=%v", i, ack, err)
		}
	}
	for _, table := range []any{&entity.PaymentEvent{}, &entity.RechargePromotionGrant{}} {
		var count int64
		if err := db.Model(table).Where("user_id = ?", owner.ID).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("expected one %T, got %d, %v", table, count, err)
		}
	}
	if err := db.First(&owner, owner.ID).Error; err != nil || owner.Balance != 1 || owner.GiftBalance != .018 {
		t.Fatalf("credit principal=%v gift=%v err=%v", owner.Balance, owner.GiftBalance, err)
	}
	t.Log("signed synthetic payment callback replay yielded one payment event, principal 1.000 and gift 0.018")
	exerciseMixedChannelBilling(t, db, token, owner.Balance, owner.GiftBalance)
	if err := db.First(&owner, owner.ID).Error; err != nil || owner.Balance != .980 || owner.GiftBalance != 0 {
		t.Fatalf("after local lookup principal=%v gift=%v err=%v", owner.Balance, owner.GiftBalance, err)
	}
	refund, err := service.RefundablePrincipalWithDB(db, owner.ID, 1_000_000)
	if err != nil || refund.GiftConsumedMicros != 18_000 || refund.RefundableMicros != 962_000 {
		t.Fatalf("unexpected refundable principal: %+v, err=%v", refund, err)
	}
	billing, err := service.ListBillingRecordsWithDB(db, owner, service.BillingRecordListQuery{Type: searchBillingRecordTypeNormal}, 1, 10)
	if err != nil || billing.Total != 2 || len(billing.Data) != 2 || billing.Summary.CurrentPageAmount != .038 || len(billing.Data[1].FeeDetails) != 3 {
		t.Fatalf("unexpected grouped statement rows=%d sum=%v err=%v", billing.Total, billing.Summary.CurrentPageAmount, err)
	}
	t.Log("grouped statement total 0.038, refundable principal 0.962")
	// A separate wallet verifies an actual typed PostgreSQL lock timeout,
	// followed by exactly one settlement when the blocked batch is retried.
	retryToken := seedControllerAccessToken(t, db, "channel-retry")
	opts := u.Query()
	opts.Set("lock_timeout", "100ms")
	u.RawQuery = opts.Encode()
	retryDB, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("cannot open private lock timeout session")
	}
	retryPool, err := retryDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer retryPool.Close()
	locker := db.Begin()
	if locker.Error != nil {
		t.Fatal(locker.Error)
	}
	defer locker.Rollback()
	var locked int32
	if err := locker.Raw("SELECT id FROM access_tokens WHERE id = ? FOR UPDATE", retryToken.ID).Scan(&locked).Error; err != nil || locked != retryToken.ID {
		t.Fatalf("cannot lock synthetic token: %v", err)
	}
	charges := []searchBillingCharge{{Provider: "icodef", Amount: .01}, {Provider: "tiku_search", Amount: .005}}
	bctx := searchBillingContext{AccessTokenID: retryToken.ID, UserID: retryToken.UserID, RequestID: "pg_locked_channel", Billable: true}
	queue := newSearchBillingRetryQueue()
	queued, err := persistSearchBillingRecordsWithRetry(retryDB, bctx, charges, queue)
	var pgErr *pgconn.PgError
	if !queued || !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("expected lock timeout to be queued: %t %v", queued, err)
	}
	if err := locker.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	if !queue.processDue(t.Context(), time.Now().Add(2*time.Second)) || queue.pendingCount() != 0 {
		t.Fatal("retry did not complete")
	}
	if err := db.First(&retryToken, retryToken.ID).Error; err != nil || retryToken.TotalAmountUsed != .015 {
		t.Fatalf("retry settlement used=%v err=%v", retryToken.TotalAmountUsed, err)
	}
	t.Log("PostgreSQL lock timeout 55P03 queued, released and settled 0.015 once")
}
