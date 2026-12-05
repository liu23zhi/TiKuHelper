package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestAdminUserScriptEscrowTransferHTTPContract(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}, &entity.Log{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "escrow-http-owner", "user")
	admin := seedControllerUser(t, db, 0, "escrow-http-admin", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "phone": "13800000001", "wechat_id": "fixture-admin-escrow-wechat"}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "admin-escrow-fixture", "fixture.exe", []byte("MZsynthetic"), true)
	if err != nil {
		t.Fatal(err)
	}
	script, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "fixture", BaseDomain: "fixture.invalid", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
	})
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	r := gin.New()
	var actor *entity.User
	attachActor := func(c *gin.Context) {
		if actor != nil {
			c.Set("user", actor)
		}
	}
	r.GET("/api/user/:id/script-escrows", attachActor, AdminUserScriptEscrows)
	r.POST("/api/user/:id/script-escrows/:scriptId/transfer", attachActor, AdminTransferUserScriptEscrow)
	invoke := func(method, target, payload, key string, status int) *httptest.ResponseRecorder {
		t.Helper()
		out := httptest.NewRecorder()
		req := httptest.NewRequest(method, target, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		r.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("%s %s got %d: %s; want %d", method, target, out.Code, out.Body, status)
		}
		return out
	}
	list := fmt.Sprintf("/api/user/%d/script-escrows", owner.ID)
	transfer := fmt.Sprintf("%s/%d/transfer", list, script.ID)
	body := `{"direction":"release","amount":"1.000001","revision":1,"reason":"synthetic check"}`
	invoke(http.MethodGet, list, "", "", http.StatusUnauthorized)
	actor = &owner
	invoke(http.MethodGet, list, "", "", http.StatusForbidden)
	invoke(http.MethodPost, transfer, body, "nonadmin", http.StatusForbidden)
	actor = &admin
	preview := invoke(http.MethodGet, list, "", "", http.StatusOK)
	if preview.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("financial preview must not be cached")
	}
	var picker struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &picker); err != nil || len(picker.Items) != 1 || len(picker.Items[0]) != 5 ||
		picker.Items[0]["scriptId"] != float64(script.ID) || picker.Items[0]["balance"] != "80.000000" || picker.Items[0]["modifiable"] != true {
		t.Fatalf("invalid preview: %s (%v)", preview.Body, err)
	}
	invoke(http.MethodPost, fmt.Sprintf("/api/user/%d/script-escrows/%d/transfer", admin.ID, script.ID), body, "wrong-owner", http.StatusNotFound)
	invoke(http.MethodPost, transfer, body, "", http.StatusBadRequest)
	invoke(http.MethodPost, transfer, strings.Replace(body, `"1.000001"`, `1.000001`, 1), "numeric-field", http.StatusBadRequest)
	for range 2 {
		out := invoke(http.MethodPost, transfer, body, "release-a", http.StatusOK)
		if out.Header().Get("Cache-Control") != "no-store" ||
			out.Body.String() != fmt.Sprintf(`{"scriptId":%d,"balance":"78.999999","revision":2}`, script.ID) {
			t.Fatalf("unexpected transfer readback: %s", out.Body)
		}
	}
	invoke(http.MethodPost, transfer, body, "stale", http.StatusConflict)
}
