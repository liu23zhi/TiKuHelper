package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestConsoleListPageQueryBounds(t *testing.T) {
	for _, tc := range []struct {
		query      string
		page, size int
		paginated  bool
		invalid    bool
	}{
		{"?scope=all", 1, 20, false, false},
		{"?page=3", 3, 20, true, false},
		{"?pageSize=1234", 1, 100, true, false},
		{"?pageSize=0", 0, 0, true, true},
		{"?pageSize=", 0, 0, true, true},
		{"?page=-1", 0, 0, true, true},
		{fmt.Sprintf("?page=%d&pageSize=100", math.MaxInt), 0, 0, true, true},
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/access-tokens"+tc.query, nil)
		page, size, paginated, err := parseConsoleListPage(ctx)
		if (err != nil) != tc.invalid || paginated != tc.paginated || (err == nil && (page != tc.page || size != tc.size)) {
			t.Fatalf("%s got page %d size %d paginated %t error %v", tc.query, page, size, paginated, err)
		}
	}
}

func TestAccessTokenListPageAndSummaryHandlersDoNotAcceptOtherUserScope(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err = db.AutoMigrate(&entity.AccessToken{}); err != nil {
		t.Fatal(err)
	}
	rows := []entity.AccessToken{
		{UserID: 1, Name: "mine", TokenHash: "mine-hash", TokenValue: "mine-synthetic", TotalAmountUsed: 1.234567},
		{UserID: 2, Name: "other", TokenHash: "other-hash", TokenValue: "other-synthetic", TotalAmountUsed: 8},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	old := accessTokenListDB
	accessTokenListDB = func() *gorm.DB { return db }
	t.Cleanup(func() { accessTokenListDB = old })
	request := func(path string, action gin.HandlerFunc) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
		ctx.Set("user", &entity.User{ID: 1, Role: "user"})
		action(ctx)
		return recorder
	}
	recorder := request("/api/access-tokens?scope=all&userId=2&pageSize=1", AccessTokenList)
	var page service.ConsoleListPage[service.AccessTokenPageItem]
	if err = json.Unmarshal(recorder.Body.Bytes(), &page); err != nil || recorder.Code != http.StatusOK || recorder.Header().Get("Cache-Control") != "no-store" || len(page.Items) != 1 || page.Items[0].Name != "mine" || page.HasNext {
		t.Fatalf("unexpected token page (status %d): %+v %v", recorder.Code, page, err)
	}
	recorder = request("/api/access-tokens/summary?scope=all&userId=2", AccessTokenSummary)
	var summary service.AccessTokenListSummary
	if err = json.Unmarshal(recorder.Body.Bytes(), &summary); err != nil || recorder.Code != http.StatusOK || summary.Total != 1 || summary.TotalAmountUsed != 1.234567 {
		t.Fatalf("unexpected token summary (status %d): %+v %v", recorder.Code, summary, err)
	}
}

func TestGetQuestionsRejectsUnboundedOrOverflowingPage(t *testing.T) {
	for _, body := range []string{
		`{"pageNo":0,"pageSize":-1}`, `{"pageNo":0,"pageSize":0}`, `{"pageNo":-1,"pageSize":10}`,
		fmt.Sprintf(`{"pageNo":%d,"pageSize":100}`, math.MaxInt),
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/questions/search", bytes.NewBufferString(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		// Bounds must be checked before consulting the database or writing audit logs.
		GetQuestions(ctx)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("case %s got %d %s", body, recorder.Code, recorder.Body.String())
		}
	}
}
