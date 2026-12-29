package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// 远程自毁路由接线（2026-12-06）。与 service 层钉子不同，这里钉的是
// 「实现层」之外的「接线层」：路由确实挂上、Auth 确实拦人、心跳应答
// 的 JSON 形状确实是客户端约定的形状 —— 任何一环断了 service 全绿也不会生效。
func TestScriptRemoteDestructRoutes(t *testing.T) {
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)

	password := "pw-" + t.Name()
	// 电话/微信全局唯一：用纳秒时间戳防其它并行测试占用同号。
	stamp := fmt.Sprint(time.Now().UnixNano())
	ownerPhone, ownerWechat := "137"+stamp[len(stamp)-8:], "destruct-route-owner-wechat-"+stamp
	adminPhone, adminWechat := "138"+stamp[len(stamp)-8:], "destruct-route-admin-wechat-"+stamp
	bound := time.Now()
	owner := entity.User{Username: "destruct-route-owner-" + stamp, Password: password, Role: "user", Status: "enabled", RegisterSource: "public", Balance: 300,
		Phone: &ownerPhone, WechatID: &ownerWechat, PhoneBoundAt: &bound, WechatBoundAt: &bound}
	admin := entity.User{Username: "destruct-route-admin-" + stamp, Password: password, Role: "admin", Status: "enabled", RegisterSource: "public", Balance: 300,
		Phone: &adminPhone, WechatID: &adminWechat, PhoneBoundAt: &bound, WechatBoundAt: &bound}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "destruct-route-"+fmt.Sprint(time.Now().UnixNano()), "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	jwtOwner, jwtAdmin := util.GenerateJwtForUser(owner.ID, password), util.GenerateJwtForUser(admin.ID, password)
	signWebUIForTest(t, router, owner.ID, jwtOwner)
	signWebUIForTest(t, router, admin.ID, jwtAdmin)
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	createScriptWithAuth := func(t *testing.T, token, name string) service.ScriptListItem {
		t.Helper()
		req := httptest.NewRequest("POST", "https://console.example/api/scripts", strings.NewReader(fmt.Sprintf(
			`{"name":%q,"versionId":%d,"baseDomain":"destruct.example","agreement":{"accepted":true,"version":%q,"content_hash":%q}}`, name, version.ID, release.Version, service.AgreementContentHash(release.Body))))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("create script: HTTP %d body=%s", w.Code, w.Body.String())
		}
		var item service.ScriptListItem
		if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
			t.Fatal(err)
		}
		return item
	}

	t.Run("单脚本销毁 + 心跳带回指令", func(t *testing.T) {
		item := createScriptWithAuth(t, jwtOwner, "route-destruct-one")
		ticket := "destruct-route-ticket-one" + stamp
		if err := db.Create(&entity.ScriptExchangeToken{ScriptID: item.ID, VersionID: item.VersionID,
			Purpose: "activation", TokenHash: service.HashForTest(ticket), ExpiresAt: time.Now().Add(time.Minute)}).Error; err != nil {
			t.Fatal(err)
		}
		grant, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ticket,
			fmt.Sprintf("%064x", 11), "127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}

		// 未登录直接 401（Auth 挂在销毁路由上，而不是被 proxy 边界放空）。
		req := httptest.NewRequest("POST", "https://console.example/api/scripts/"+fmt.Sprint(item.ID)+"/destroy-clients", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated destroy: HTTP %d", w.Code)
		}

		req = httptest.NewRequest("POST", "https://console.example/api/scripts/"+fmt.Sprint(item.ID)+"/destroy-clients", nil)
		req.Header.Set("Authorization", "Bearer "+jwtOwner)
		w = httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("owner destroy: HTTP %d body=%s", w.Code, w.Body.String())
		}
		var result struct {
			Scope     string `json:"scope"`
			Destroyed int64  `json:"destroyed"`
			Pending   int64  `json:"pending"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Scope != entity.ScriptDestructScopeScript || result.Destroyed != 1 || result.Pending != 1 {
			t.Fatalf("unexpected destroy result: %+v", result)
		}
		if strings.Contains(w.Body.String(), "将在下一次心跳时删除") {
			t.Fatalf("response must not promise deletion it cannot confirm: %s", w.Body.String())
		}

		// 客户端约定的应答形状：destroy=true + expiresAt 同心跳。
		heartbeat := httptest.NewRequest("POST", "https://destruct.example/api/script-command/"+item.ShortCode+"/heartbeat", nil)
		heartbeat.Header.Set("Authorization", "Bearer "+grant.Token)
		heartbeat.Header.Set("X-Script-Identity", fmt.Sprintf("%064x", 11))
		w = httptest.NewRecorder()
		router.ServeHTTP(w, heartbeat)
		if w.Code != http.StatusOK {
			t.Fatalf("post-revoke heartbeat: HTTP %d body=%s", w.Code, w.Body.String())
		}
		var ack map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil {
			t.Fatal(err)
		}
		if ack["destroy"] != true {
			t.Fatalf("heartbeat ack must carry destroy=true, got %s", w.Body.String())
		}
	})

	t.Run("一键范围销毁的权限与参数门禁", func(t *testing.T) {
		ownerItem := createScriptWithAuth(t, jwtOwner, "route-destruct-two")
		adminItem := createScriptWithAuth(t, jwtAdmin, "route-destruct-three")
		for i, entry := range []struct {
			script ScriptLike
			ticket string
		}{{ownerItem, "destruct-route-ticket-two" + stamp}, {adminItem, "destruct-route-ticket-three" + stamp}} {
			if err := db.Create(&entity.ScriptExchangeToken{ScriptID: entry.script.ID, VersionID: entry.script.VersionID,
				Purpose: "activation", TokenHash: service.HashForTest(entry.ticket), ExpiresAt: time.Now().Add(time.Minute)}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := service.ActivateLeasedScriptRunSessionWithDB(db, entry.script.ShortCode, entry.ticket,
				fmt.Sprintf("%064x", 21+i), "127.0.0.1", 0); err != nil {
				t.Fatal(err)
			}
		}

		call := func(t *testing.T, token, body string, want int) *httptest.ResponseRecorder {
			t.Helper()
			req := httptest.NewRequest("POST", "https://console.example/api/scripts/destroy-clients", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("HTTP %d want %d body=%s", w.Code, want, w.Body.String())
			}
			return w
		}

		// 缺 scope：400；account 是合法默认之外的显式值。
		call(t, jwtOwner, `{}`, http.StatusBadRequest)
		// 未知 scope：400。
		call(t, jwtOwner, `{"scope":"everyone"}`, http.StatusBadRequest)
		// 普通用户用 all：403。
		call(t, jwtOwner, `{"scope":"all"}`, http.StatusForbidden)
		// account：只销毁自己名下（1 个），管理员的脚本不动。
		w := call(t, jwtOwner, `{"scope":"account"}`, http.StatusOK)
		var result struct {
			Destroyed int64 `json:"destroyed"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Destroyed != 1 {
			t.Fatalf("account scope should destroy exactly the owner's client: %+v", result)
		}
		// 管理员 all：销毁剩下那个（跨属主）。
		w = call(t, jwtAdmin, `{"scope":"all"}`, http.StatusOK)
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Destroyed != 1 {
			t.Fatalf("all scope should destroy the remaining foreign client: %+v", result)
		}
	})
}

type ScriptLike = service.ScriptListItem
