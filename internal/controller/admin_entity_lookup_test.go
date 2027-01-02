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
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func newEntityLookupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:entity-lookup-%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := db.AutoMigrate(
		&entity.User{},
		&entity.UserBan{},
		&entity.UserLevel{},
		&entity.AccountDeviceBinding{},
		&entity.Ticket{},
		&entity.BillingRecord{},
		&entity.AccessToken{},
		&entity.Tiku{},
		&entity.Log{},
	); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	dao.SetDefault(db)
	return db
}

func TestAdminUserSummaryActiveArchivedAndAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newEntityLookupTestDB(t)

	now := time.Now()
	future := now.Add(24 * time.Hour)
	if err := db.Create(&entity.User{
		ID: 10, Username: "alice", Password: "SECRET_HASH_MUST_NOT_LEAK", Nickname: "Alice",
		Role: "user", Status: "enabled", Balance: 12.5, GiftBalance: 3.25,
		RegisterSource: "public", RegisterIP: "1.2.3.4", LastLoginIP: "5.6.7.8",
	}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := db.Create(&entity.UserBan{
		UserID: 10, Reason: "异常风控", BannedAt: now, ExpiresAt: &future, BannedBy: 1,
	}).Error; err != nil {
		t.Fatalf("create ban: %v", err)
	}
	if err := db.Create(&entity.AccountDeviceBinding{
		UserID: 10, DeviceID: "dev-1", DeviceLabel: "Laptop", OwnerKind: entity.DeviceBindingOwnerKindLogin,
		FirstSeenAt: now, LastSeenAt: now,
	}).Error; err != nil {
		t.Fatalf("create device: %v", err)
	}
	if err := db.Create(&entity.Ticket{
		UserID: 10, Subject: "Help", Status: entity.TicketStatusOpen,
	}).Error; err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	if err := db.Create(&entity.BillingRecord{
		UserID: 10, Type: "normal_search", Provider: "ai", Amount: 0.05, RequestID: "req-10",
	}).Error; err != nil {
		t.Fatalf("create billing: %v", err)
	}
	// Soft-deleted (archived) user
	if err := db.Create(&entity.User{
		ID: 11, Username: "archived-bob", Password: "SECRET_ARCHIVED_HASH", Role: "user", Status: "disabled",
	}).Error; err != nil {
		t.Fatalf("create archived user: %v", err)
	}
	if err := db.Delete(&entity.User{}, 11).Error; err != nil {
		t.Fatalf("soft delete user: %v", err)
	}

	r := gin.New()
	r.GET("/api/admin/users/:id/summary", func(c *gin.Context) {
		role := c.GetHeader("X-Test-Role")
		c.Set("user", &entity.User{ID: 1, Username: "root", Role: role})
		AdminUserSummary(c)
	})

	// Non-admin rejected
	reqForbidden := httptest.NewRequest(http.MethodGet, "/api/admin/users/10/summary", nil)
	reqForbidden.Header.Set("X-Test-Role", "user")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, reqForbidden)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rec.Code)
	}

	// Admin reads active user summary
	reqOK := httptest.NewRequest(http.MethodGet, "/api/admin/users/10/summary", nil)
	reqOK.Header.Set("X-Test-Role", "admin")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, reqOK)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SECRET_HASH_MUST_NOT_LEAK") {
		t.Fatalf("response leaked password hash")
	}
	var got adminUserSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if got.Username != "alice" || !got.Banned || got.Status != "banned" || got.BanReason != "异常风控" {
		t.Fatalf("unexpected user status/ban: %+v", got)
	}
	if got.TotalBalance != 15.75 || got.ActiveDeviceCount != 1 || got.OpenTicketCount != 1 || got.BillingCount != 1 {
		t.Fatalf("unexpected aggregated counts/balance: %+v", got)
	}

	// Admin reads soft-deleted archived user
	reqArch := httptest.NewRequest(http.MethodGet, "/api/admin/users/11/summary", nil)
	reqArch.Header.Set("X-Test-Role", "admin")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, reqArch)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for archived user, got %d body=%s", rec.Code, rec.Body.String())
	}
	var gotArch adminUserSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &gotArch); err != nil {
		t.Fatalf("unmarshal archived response: %v", err)
	}
	if !gotArch.Archived || gotArch.Username != "archived-bob" {
		t.Fatalf("expected archived=true for user 11, got %+v", gotArch)
	}
}

func TestGetQuestionByIDAndBillingDetailAndLogRequestIDFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newEntityLookupTestDB(t)

	if err := db.Create(&entity.User{ID: 20, Username: "bob", Role: "user", Status: "enabled"}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := db.Create(&entity.Tiku{
		ID: 88, Type: 0, Question: "1+1=?", Options: `["1","2"]`, Answer: `["2"]`, Hash: "h88", CourseName: "Math", SourceName: "人工导入",
	}).Error; err != nil {
		t.Fatalf("create question: %v", err)
	}
	if err := db.Create(&entity.BillingRecord{
		ID: 501, UserID: 20, Type: "normal_search", Provider: "ai", ModelName: "gpt-5.4",
		Amount: 0.03, QuestionText: "1+1=?", RequestID: "req-trace-88", SearchMode: "deep",
	}).Error; err != nil {
		t.Fatalf("create billing: %v", err)
	}
	if err := db.Create(&entity.Log{
		ID: 901, Qid: 88, UserID: 20, Username: "bob", Module: "search", Action: 3,
		Description: "搜题成功 requestId=req-trace-88", CorrelationID: "req-trace-88", CreateTime: time.Now(),
	}).Error; err != nil {
		t.Fatalf("create log 901: %v", err)
	}
	if err := db.Create(&entity.Log{
		ID: 902, Qid: 0, UserID: 20, Username: "bob", Module: "search", Action: 3,
		Description: "搜题成功 requestId=req-other-99", CorrelationID: "req-other-99", CreateTime: time.Now(),
	}).Error; err != nil {
		t.Fatalf("create log 902: %v", err)
	}

	origBillingByID := getBillingRecordByID
	defer func() { getBillingRecordByID = origBillingByID }()
	getBillingRecordByID = func(user entity.User, id int32) (*service.BillingRecordListItem, error) {
		return service.GetBillingRecordByIDWithDB(db, user, id)
	}

	r := gin.New()
	setAdmin := func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 1, Username: "admin", Role: "admin"})
	}
	r.GET("/api/questions/:id", setAdmin, GetQuestionByID)
	r.GET("/api/billing-records/:id", setAdmin, BillingRecordDetail)
	r.GET("/api/logs", setAdmin, LogList)

	// 1) Question by ID
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/questions/88", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"question":"1+1=?"`) {
		t.Fatalf("unexpected question detail: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2) Billing detail by ID
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/billing-records/501", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"referenceNo":"req-trace-88"`) {
		t.Fatalf("unexpected billing detail: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3) LogList exact requestId filter
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logs?requestId=req-trace-88", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected log requestId filter: code=%d body=%s", rec.Code, rec.Body.String())
	}
	var logResp struct {
		Data  []map[string]any `json:"data"`
		Total int64            `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logResp); err != nil {
		t.Fatalf("unmarshal log response: %v", err)
	}
	if logResp.Total != 1 || len(logResp.Data) != 1 || int(logResp.Data[0]["id"].(float64)) != 901 {
		t.Fatalf("expected only log 901 for req-trace-88, got total=%d rows=%v", logResp.Total, logResp.Data)
	}
}

func TestAdminUserSummaryLegacyBannedDisabledMigratedAndExpired(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newEntityLookupTestDB(t)
	now := time.Now().UTC()
	expired := now.Add(-time.Hour)

	users := []entity.User{
		{ID: 301, Username: "pure-legacy-banned", Role: "user", Status: "banned"},
		{ID: 302, Username: "disabled-migrated", Role: "user", Status: "disabled"},
		{ID: 303, Username: "expired-temp-ban", Role: "user", Status: "banned"},
	}
	for i := range users {
		if err := db.Create(&users[i]).Error; err != nil {
			t.Fatalf("seed user %d: %v", users[i].ID, err)
		}
	}
	bans := []entity.UserBan{
		{UserID: 302, Reason: service.LegacyDisabledBanMigrationReason, BannedAt: now.Add(-time.Hour), ExpiresAt: nil, BannedBy: 0},
		{UserID: 303, Reason: "临时封禁已过期", BannedAt: now.Add(-2 * time.Hour), ExpiresAt: &expired, BannedBy: 1},
	}
	for i := range bans {
		if err := db.Create(&bans[i]).Error; err != nil {
			t.Fatalf("seed ban %d: %v", i, err)
		}
	}

	r := gin.New()
	r.GET("/api/admin/users/:id/summary", func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 1, Username: "root", Role: "admin"})
		AdminUserSummary(c)
	})

	fetch := func(id int) adminUserSummaryResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/admin/users/%d/summary", id), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("summary %d: HTTP %d body=%s", id, rec.Code, rec.Body.String())
		}
		var out adminUserSummaryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal %d: %v", id, err)
		}
		return out
	}

	got301 := fetch(301)
	if !got301.Banned || got301.Status != "banned" || got301.BanSource != service.UserBanSourceLegacyStatus || got301.BanHistoryCount != 0 {
		t.Fatalf("pure legacy banned user inverted: %+v", got301)
	}
	got302 := fetch(302)
	if !got302.Banned || got302.Status != "disabled" || got302.RawStatus != "disabled" || got302.BanSource != service.UserBanSourceActiveRecord ||
		got302.BanReason != service.LegacyDisabledBanMigrationReason || got302.BanHistoryCount != 1 {
		t.Fatalf("disabled migrated user mismatch: %+v", got302)
	}
	got303 := fetch(303)
	if got303.Banned || got303.Status != "enabled" || got303.BanSource != service.UserBanSourceNone || got303.BanHistoryCount != 1 {
		t.Fatalf("expired temp ban user mismatch: %+v", got303)
	}
}
