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

func TestScriptShortAuthorizationHTTPUsesExplicitOwnerGrantOnly(t *testing.T) {
	db := newSearchControllerTestDB(t)
	owner := seedControllerUser(t, db, 0, "short-http-owner", "user")
	admin := seedControllerUser(t, db, 0, "short-http-admin", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 40, "phone": "13800000000", "wechat_id": "short-http"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{Domains: []string{"*.muioi.com", "muioi.com/*"}}); err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "short-http-v1", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: "short-http", VersionID: version.ID, BaseDomain: "a.muioi.com"})
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	actor := &owner
	router := gin.New()
	router.Use(ScriptPublicHostMiddleware)
	router.PUT("/api/scripts/:id/short-authorization", func(c *gin.Context) { c.Set("user", actor) }, ConfigureScriptShortAuthorization)
	router.POST("/api/scripts/:id/replace-link", func(c *gin.Context) { c.Set("user", actor) }, ReplaceScriptLink)
	router.NoRoute(func(c *gin.Context) {
		if !ScriptPublicPath(c) {
			c.Status(http.StatusNotFound)
		}
	})
	call := func(method, host, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://"+host+path, strings.NewReader(body))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		if method == http.MethodGet && path == "/" {
			req.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	path := fmt.Sprintf("/api/scripts/%d/short-authorization", script.ID)
	if res := call("GET", "a.muioi.com", "/", ""); res.Code != http.StatusNotFound {
		t.Fatalf("default public root accepted: %d", res.Code)
	}
	actor = &admin
	if res := call("PUT", "console.test", path, `{"enabled":true,"address":"a.muioi.com","durationMinutes":5,"maxUses":1}`); res.Code != http.StatusNotFound {
		t.Fatalf("admin minted owner's short grant: %d", res.Code)
	}
	actor = &owner
	res := call("PUT", "console.test", path, `{"enabled":true,"address":"a.muioi.com","durationMinutes":5,"maxUses":1}`)
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("owner grant failed: %d %s", res.Code, res.Body.String())
	}
	var grant service.ScriptShortAuthorizationView
	if err := json.Unmarshal(res.Body.Bytes(), &grant); err != nil || grant.Address != "https://a.muioi.com" {
		t.Fatalf("grant address incorrect: %v", err)
	}
	for range 2 {
		res = call("GET", "a.muioi.com", "/", "")
		if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(res.Body.String(), `"protocol":2`) || !strings.Contains(res.Body.String(), service.ScriptStartHeader) || strings.Contains(res.Body.String(), "X-Script-Token") ||
			strings.Contains(res.Body.String(), script.AccessKey) {
			t.Fatalf("GET should only return the tokenless v2 discovery JSON: %d %s", res.Code, res.Body.String())
		}
	}
	var tickets int64
	if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", script.ID).Count(&tickets).Error; err != nil || tickets != 0 {
		t.Fatalf("opening the link created %d tickets: %v", tickets, err)
	}
	t.Run("owner can restore exhausted address with current count and revision", func(t *testing.T) {
		_, issued, err := service.IssueScriptShortExchangeTokenWithDB(db, "a.muioi.com", "/")
		if err != nil {
			t.Fatal(err)
		}
		ticket, err := service.ExchangeScriptTokenWithDB(db, issued.ShortCode, issued.Token)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = service.ActivateScriptRunSessionWithDB(db, issued.ShortCode, ticket.ActivationToken, "short-http"); err != nil {
			t.Fatal(err)
		}
		submit := func(fields map[string]any, want int) service.ScriptShortAuthorizationView {
			t.Helper()
			body, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			resp := call(http.MethodPut, "console.test", path, string(body))
			if resp.Code != want {
				t.Fatalf("PUT short authorization got %d, want %d", resp.Code, want)
			}
			if want != http.StatusOK {
				var failure struct{ Code, Message string }
				if err := json.Unmarshal(resp.Body.Bytes(), &failure); err != nil || failure.Message == "" ||
					(want == http.StatusConflict && failure.Code != "SCRIPT_AUTHORIZATION_CONFLICT") {
					t.Fatalf("unexpected authorization error %d: %s", resp.Code, resp.Body.String())
				}
				return service.ScriptShortAuthorizationView{}
			}
			var result service.ScriptShortAuthorizationView
			if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		input := map[string]any{"enabled": true, "address": grant.Address, "remainingUses": 3, "unlimited": false, "preserveSchedule": true}
		submit(input, http.StatusConflict)
		input["expectedUsedCount"] = 1
		submit(input, http.StatusConflict)
		delete(input, "expectedUsedCount")
		input["revision"] = grant.LinkRevision
		submit(input, http.StatusConflict)
		input["expectedUsedCount"] = 0
		submit(input, http.StatusConflict)
		input["expectedUsedCount"] = 1
		for field, value := range map[string]any{
			"durationMinutes": 1, "startsAt": "2026-12-28T02:00:00Z", "expiresAt": "2026-12-28T03:00:00Z",
			"windows": []any{}, "domainFormat": "*.muioi.com", "maxUses": 3,
		} {
			input[field] = value
			submit(input, http.StatusBadRequest)
			delete(input, field)
		}
		input["remainingUses"] = -1
		submit(input, http.StatusBadRequest)
		input["remainingUses"] = 3
		updated := submit(input, http.StatusOK)
		if updated.UsedCount != 1 || updated.MaxUses != 4 || updated.Status != "active" || updated.Address != grant.Address ||
			updated.Command != grant.Command || updated.HTACommand != grant.HTACommand || updated.LinkRevision == grant.LinkRevision ||
			updated.ExpiresAt == nil || grant.ExpiresAt == nil || !updated.ExpiresAt.Equal(*grant.ExpiresAt) {
			t.Fatal("wrong address, times or counters after updating remaining uses")
		}
		submit(input, http.StatusConflict)
	})

	t.Run("replace and reconfigure release previous short address so a -> aa -> a succeeds over HTTP", func(t *testing.T) {
		var current entity.UserScript
		if err := db.First(&current, script.ID).Error; err != nil {
			t.Fatal(err)
		}
		replacePath := fmt.Sprintf("/api/scripts/%d/replace-link", script.ID)
		// Refresh via PUT to get a clean linkRevision and active a.muioi.com entry.
		res := call(http.MethodPut, "console.test", path, `{"enabled":true,"address":"a.muioi.com","durationMinutes":10,"maxUses":2}`)
		if res.Code != http.StatusOK {
			t.Fatalf("reset to a.muioi.com failed: %d %s", res.Code, res.Body.String())
		}
		var first service.ScriptShortAuthorizationView
		if err := json.Unmarshal(res.Body.Bytes(), &first); err != nil {
			t.Fatal(err)
		}
		res = call(http.MethodPost, "console.test", replacePath, fmt.Sprintf(`{"kind":"short","revision":%q,"address":"aa.muioi.com"}`, first.LinkRevision))
		if res.Code != http.StatusOK {
			t.Fatalf("replace a -> aa failed: %d %s", res.Code, res.Body.String())
		}
		var moved service.ScriptListItem
		if err := json.Unmarshal(res.Body.Bytes(), &moved); err != nil || moved.ShortAuthorization == nil || moved.ShortAuthorization.Address != "https://aa.muioi.com" {
			t.Fatalf("unexpected moved item: %+v err=%v", moved, err)
		}
		if probe := call(http.MethodGet, "a.muioi.com", "/", ""); probe.Code != http.StatusNotFound {
			t.Fatalf("released a.muioi.com still answered %d", probe.Code)
		}
		res = call(http.MethodPost, "console.test", replacePath, fmt.Sprintf(`{"kind":"short","revision":%q,"address":"a.muioi.com"}`, moved.LinkRevision))
		if res.Code != http.StatusOK {
			t.Fatalf("replace aa -> a failed: %d %s", res.Code, res.Body.String())
		}
		var back service.ScriptListItem
		if err := json.Unmarshal(res.Body.Bytes(), &back); err != nil || back.ShortAuthorization == nil || back.ShortAuthorization.Address != "https://a.muioi.com" {
			t.Fatalf("unexpected restored item: %+v err=%v", back, err)
		}
		if probe := call(http.MethodGet, "aa.muioi.com", "/", ""); probe.Code != http.StatusNotFound {
			t.Fatalf("released aa.muioi.com still answered %d", probe.Code)
		}
		if probe := call(http.MethodGet, "a.muioi.com", "/", ""); probe.Code != http.StatusOK {
			t.Fatalf("restored a.muioi.com answered %d", probe.Code)
		}
	})
}
