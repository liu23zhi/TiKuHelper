package controller

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func scriptAgreementFixture(t *testing.T, db *gorm.DB) string {
	t.Helper()
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementRelease{}); err != nil {
		t.Fatal(err)
	}
	release := entity.AgreementRelease{ID: 36, Version: "v-test", Body: "fixture terms"}
	if err := db.Create(&release).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Save(&entity.AgreementHead{ID: 1, ReleaseID: release.ID}).Error; err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`,"agreement":{"accepted":true,"version":%q,"content_hash":%q}`, release.Version, service.AgreementContentHash(release.Body))
}

func TestCreateScriptGeneratesOnlyAnAuthenticatedLauncher(t *testing.T) {
	cases := []struct {
		name, rule, host, suffix, portMode string
	}{
		{name: "wildcard", rule: "*.a.com", host: "console.test", suffix: ".a.com"},
		{name: "wildcard-alias", rule: "*a.com", host: "console.test", suffix: ".a.com"},
		{name: "path", rule: "a.com/*", host: "console.test", suffix: "a.com"},
		{name: "path-with-port", rule: "guangzhou.zelly.cn:10086/*", host: "console.test", suffix: "guangzhou.zelly.cn:10086", portMode: "nondefault"},
		{name: "path-with-default-port", rule: "a.com:00443/*", host: "console.test", suffix: "a.com", portMode: "default"},
		{name: "unrestricted", host: "console.test:8443", suffix: "console.test:8443"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			db := newSearchControllerTestDB(t)
			if err := db.AutoMigrate(&entity.IdempotencyRecord{}, &entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
				t.Fatal(err)
			}
			owner := seedControllerUser(t, db, 0, "launcher-owner", "user")
			admin := seedControllerUser(t, db, 0, "launcher-uploader", "admin")
			if err := db.Model(&owner).Updates(map[string]any{"balance": 250, "phone": "13800000000", "wechat_id": "launcher-owner"}).Error; err != nil {
				t.Fatal(err)
			}
			version, err := service.UploadScriptVersionWithDB(db, admin, "fixture", "fixture.exe", []byte("MZfixture"), true)
			if err != nil {
				t.Fatal(err)
			}
			previous := scriptDB
			scriptDB = func() *gorm.DB { return db }
			t.Cleanup(func() { scriptDB = previous })
			router := gin.New()
			router.Use(ScriptProxyHTTPS([]string{"192.0.2.2/32", "0.0.0.0/0"}))
			router.POST("/api/scripts", func(c *gin.Context) { c.Set("user", &owner) }, CreateScript)
			const settingsPath, formatsPath = "/api/script-domain-settings", "/api/script-domain-formats"
			router.PUT(settingsPath, func(c *gin.Context) { c.Set("user", &admin) }, UpdateScriptDomainSettings)
			router.GET(formatsPath, func(c *gin.Context) { c.Set("user", &owner) }, ScriptDomainFormats)
			put := httptest.NewRequest(http.MethodPut, settingsPath, strings.NewReader(fmt.Sprintf(`{"domains":[%q]}`, tt.rule)))
			put.Header.Set("Content-Type", "application/json")
			settings := httptest.NewRecorder()
			router.ServeHTTP(settings, put)
			if settings.Code != http.StatusOK {
				t.Fatalf("configuration %q returned %d: %s", tt.rule, settings.Code, settings.Body.String())
			}
			if tt.portMode != "" {
				t.Logf("configuration %q returned %d: %s", tt.rule, settings.Code, settings.Body.String())
				formats := httptest.NewRecorder()
				router.ServeHTTP(formats, httptest.NewRequest(http.MethodGet, formatsPath, nil))
				if formats.Code != http.StatusOK || !strings.Contains(formats.Body.String(), fmt.Sprintf(`"raw":%q`, tt.suffix+"/*")) ||
					!strings.Contains(formats.Body.String(), fmt.Sprintf(`"host":%q`, tt.suffix)) {
					t.Fatalf("GET formats lost the canonical path authority: %d %s", formats.Code, formats.Body.String())
				}
			}
			agreement := scriptAgreementFixture(t, db)
			create := func(bodySuffix string) service.ScriptListItem {
				t.Helper()
				body := fmt.Sprintf(`{"name":"fixture","versionId":%d%s}`, version.ID, bodySuffix+agreement)
				req := httptest.NewRequest(http.MethodPost, "https://"+tt.host+"/api/scripts", strings.NewReader(body))
				if tt.rule == "" {
					req.TLS = nil
					req.RemoteAddr = "192.0.2.2:1234"
					req.Header.Set("X-Forwarded-Proto", "https")
				}
				req.Host = tt.host
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", "launcher-create")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("create returned %d: %s", rec.Code, rec.Body.String())
				}
				var item service.ScriptListItem
				if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
					t.Fatal(err)
				}
				return item
			}
			item := create(`,"baseDomain":"external.test","scheme":"http","description":"injected"`)
			addr, err := url.Parse(item.DownloadURL)
			if err != nil || addr.Scheme != "https" {
				t.Fatalf("want a generated HTTPS URL, got %q (%v)", item.DownloadURL, err)
			}
			locator := strings.TrimPrefix(addr.Path, "/")
			if strings.HasPrefix(tt.suffix, ".") {
				if !strings.HasSuffix(addr.Host, tt.suffix) || addr.Path != "" {
					t.Fatalf("want a wildcard host URL, got %q", item.DownloadURL)
				}
				locator = strings.TrimSuffix(addr.Host, tt.suffix)
			} else if addr.Host != tt.suffix {
				t.Fatalf("want a path on %s, got %q", tt.suffix, item.DownloadURL)
			}
			parsed, err := uuid.Parse(locator)
			if err != nil || parsed.Version() != 4 || locator != parsed.String() {
				t.Fatalf("want a UUIDv4 locator, got %q", locator)
			}
			if item.Command == "" || item.ShortAuthorization != nil || item.LauncherAuthorization == nil || item.LauncherAuthorization.ExpiresAt != nil || item.LauncherAuthorization.MaxUses != 0 {
				t.Fatal("new scripts must have only the full launcher with its default authorization")
			}
			resolved, err := service.ResolvePublicScriptWithDB(db, addr.Host, addr.Path)
			if err != nil || resolved.ID != item.ID {
				t.Fatalf("resolve generated locator = %d, %v", resolved.ID, err)
			}
			if _, _, err := service.IssueScriptShortExchangeTokenWithDB(db, addr.Host, addr.Path); err == nil {
				t.Fatal("generated locator also opened a short grant")
			}
			shortInput := service.ConfigureScriptShortAuthorizationInput{Enabled: true, Address: item.DownloadURL, RequestHost: tt.host, DurationMinutes: 5, MaxUses: 1}
			if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, shortInput); !errors.Is(err, service.ErrScriptShortAddressInUse) {
				t.Fatalf("long launcher address accepted as a short grant: %v", err)
			}
			replay := create(`,"baseDomain":"external.test","scheme":"http","description":"injected"`)
			if replay.ID != item.ID || replay.DownloadURL != item.DownloadURL || replay.Description != "" {
				t.Fatal("retry did not keep its original generated locator and creation data")
			}
			if tt.portMode != "" {
				otherAuthority := addr.Hostname() + ":10087"
				for _, host := range []string{otherAuthority, "other." + addr.Host} {
					if _, err := service.ResolvePublicScriptWithDB(db, host, addr.Path); !errors.Is(err, service.ErrScriptNotFound) {
						t.Fatalf("long command resolved for %s: %v", host, err)
					}
				}
				if _, err := service.ResolvePublicScriptWithDB(db, addr.Host, "/"); !errors.Is(err, service.ErrScriptNotFound) {
					t.Fatalf("path rule resolved a long command on /: %v", err)
				}
				explicit := shortInput
				for _, address := range []string{"https://" + otherAuthority + "/custom", "https://" + addr.Host + "/"} {
					explicit.Address = address
					if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, explicit); !errors.Is(err, service.ErrScriptShortAddressInvalid) {
						t.Fatalf("mismatched short address %s: %v", address, err)
					}
				}
				if tt.portMode == "nondefault" {
					if _, err := service.ResolvePublicScriptWithDB(db, addr.Hostname(), addr.Path); !errors.Is(err, service.ErrScriptNotFound) {
						t.Fatalf("long command resolved on the default port: %v", err)
					}
					explicit.Address = "https://" + addr.Hostname() + "/custom"
					if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, explicit); !errors.Is(err, service.ErrScriptShortAddressInvalid) {
						t.Fatalf("short address accepted the default port: %v", err)
					}
				} else if _, err := service.ResolvePublicScriptWithDB(db, addr.Host+":443", addr.Path); err != nil {
					t.Fatalf("explicit default HTTPS port failed to resolve: %v", err)
				}
				explicit.Address = "https://" + addr.Host + "/custom"
				if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, explicit); err != nil {
					t.Fatalf("configured port did not allow the explicit short path: %v", err)
				}
				shortInput.Address, shortInput.DomainFormat = "", tt.rule
				view, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, shortInput)
				if err != nil {
					t.Fatalf("generate short address: %v", err)
				}
				shortURL, err := url.Parse(view.Address)
				if err != nil || shortURL.Scheme != "https" || shortURL.Host != addr.Host || !strings.HasPrefix(shortURL.Path, "/s-") {
					t.Fatalf("wrong generated short address %q: %v", view.Address, err)
				}
				if _, _, err := service.IssueScriptShortExchangeTokenWithDB(db, otherAuthority, shortURL.Path); !errors.Is(err, service.ErrScriptNotFound) {
					t.Fatalf("generated short address on a different port: %v", err)
				}
				_, grant, err := service.IssueScriptShortExchangeTokenWithDB(db, shortURL.Host, shortURL.Path)
				if err != nil {
					t.Fatalf("generated short address could not be consumed: %v", err)
				}
				launch, err := service.ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
				if err != nil || launch.LaunchOrigin != "https://"+addr.Host {
					t.Fatalf("short command lost the configured origin: %q (%v)", launch.LaunchOrigin, err)
				}
				t.Logf("long and short HTTPS addresses retained %s; wrong ports and root rejected", addr.Host)
			}
			if tt.rule == "" {
				before := entity.User{}
				if err := db.First(&before, owner.ID).Error; err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(http.MethodPost, "http://console.test:8680/api/scripts", strings.NewReader(fmt.Sprintf(`{"name":"insecure","versionId":%d}`, version.ID)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Forwarded-Proto", "https")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "SCRIPT_LAUNCHER_HTTPS_REQUIRED") {
					t.Fatalf("HTTP-only origin returned %d %s", rec.Code, rec.Body.String())
				}
				var after entity.User
				var count int64
				if err := db.First(&after, owner.ID).Error; err != nil || before.Balance != after.Balance {
					t.Fatalf("HTTP failure changed the wallet: %v", err)
				}
				if err := db.Model(&entity.UserScript{}).Count(&count).Error; err != nil || count != 1 {
					t.Fatalf("HTTP failure left a script: count=%d %v", count, err)
				}
				shortInput.Address = "https://other.test/quick"
				if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, shortInput); !errors.Is(err, service.ErrScriptShortAddressInvalid) {
					t.Fatalf("short grant outside the console host: %v", err)
				}
				shortInput.Address = "https://" + tt.host + "/quick"
				view, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, shortInput)
				if err != nil || view.Address != shortInput.Address || view.MaxUses != 1 {
					t.Fatalf("console short grant failed: %v", err)
				}
				_, grant, err := service.IssueScriptShortExchangeTokenWithDB(db, tt.host, "/quick")
				if err != nil {
					t.Fatal(err)
				}
				launch, err := service.ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
				if err != nil || launch.LaunchOrigin != "https://"+tt.host {
					t.Fatalf("exchange short grant origin = %q, %v", launch.LaunchOrigin, err)
				}
			}
		})
	}
}

func TestCreateScriptReplaysLegacyReceiptWithoutSecondDebit(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}, &entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "legacy-script-owner", "user")
	admin := seedControllerUser(t, db, 0, "legacy-script-admin", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "phone": "13800000003", "wechat_id": "legacy-script-owner"}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "legacy-fixture", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	wildcard := true
	legacyInput := service.CreateUserScriptInput{IdempotencyKey: "legacy-create", Name: "legacy", VersionID: version.ID, BaseDomain: "fixture.test", Scheme: "https", Description: "原说明", UseWildcardDomain: &wildcard, BillingMode: entity.ScriptBillingModeEscrow}
	legacy, err := createSignedScriptFixture(t, db, owner, legacyInput)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-upgrade completed claim whose request had no agreement.
	raw, err := json.Marshal(legacyInput)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&entity.UserScript{}).Where("id=?", legacy.ID).UpdateColumn("agreement_release_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	err = db.Model(&entity.IdempotencyRecord{}).Where("operation = ?", "script-create").UpdateColumn("request_hash", fmt.Sprintf("%x", sha256.Sum256(raw))).Error
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	actor := &owner
	router := gin.New()
	router.POST("/api/scripts", func(c *gin.Context) { c.Set("user", actor) }, CreateScript)
	call := func(name string) *httptest.ResponseRecorder {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"versionId":%d,"baseDomain":"fixture.test","scheme":"https","description":"原说明","useWildcardDomain":true}`, name, version.ID)
		req := httptest.NewRequest(http.MethodPost, "http://console.test:8680/api/scripts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "legacy-create")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	res := call("legacy")
	var item service.ScriptListItem
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &item) != nil || item.ID != legacy.ID || item.DownloadURL != legacy.DownloadURL || item.Description != legacy.Description {
		t.Fatalf("legacy retry returned %d %s", res.Code, res.Body.String())
	}
	if res := call("changed"); res.Code != http.StatusConflict {
		t.Fatalf("changed replay returned %d", res.Code)
	}
	actor = &admin
	if res := call("legacy"); res.Code == http.StatusOK {
		t.Fatal("another actor replayed the legacy receipt")
	}
	var count int64
	if err := db.Model(&entity.ScriptEscrowEntry{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("legacy replay repeated the debit: count=%d %v", count, err)
	}
}

func TestCreateScriptRequiresBindingWithStableHTTPError(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "script-binding-fixture", "user")
	admin := seedControllerUser(t, db, 0, "script-binding-uploader", "admin")
	phone, wechat := "13800000000", "synthetic-script-wechat"
	if err := db.Model(&owner).Updates(map[string]any{"balance": 50, "phone": phone}).Error; err != nil {
		t.Fatal(err)
	}
	// The login projection is stale: both bindings are asserted by the caller
	// context, but the transaction's current account only has its phone.
	owner.Phone, owner.WechatID = &phone, &wechat
	version, err := service.UploadScriptVersionWithDB(db, admin, "fixture", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	router := gin.New()
	router.POST("/api/scripts", func(c *gin.Context) { c.Set("user", &owner) }, CreateScript)
	req := httptest.NewRequest(http.MethodPost, "/api/scripts", strings.NewReader(fmt.Sprintf(
		`{"name":"fixture","baseDomain":"fixture.test","versionId":%d}`, version.ID)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "fixture-binding-create")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	var payload map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil ||
		len(payload) != 2 || payload["code"] != "SCRIPT_BINDINGS_REQUIRED" || payload["message"] != "创建脚本前请绑定手机号和微信" {
		t.Error("want only the stable business code and generic message")
	}
}

// ─────────────────────── 管理员手动跳过绑定门槛（2026-11-17） ───────────────────────

// TestCreateScriptAdminSkipBindingGate 钉住「仅管理员可手动跳过绑定门槛」。
//
// # 用户口径
//
//	「请添加一个按钮，在我的脚本里面，该按钮为仅管理员可见，用于跳过这一限制」
//
// # 改动前的现状
//
// 唯一放行条件是 `isAdminUser && c.Query("scope") == "all"` —— 管理员切到
// 「显示全部脚本」时才跳过。在「我的脚本」（scope=self）里创建自己的脚本
// 仍然被 403。本轮把这个手动开关交给管理员：加一个请求字段。
//
// # 为什么用请求字段而不是 query 参数
//
// 前端按钮点击是明确的一次性意图，塞在 body 里与其它表单字段同源；
// query 参数容易被「分享链接」之类路径意外带上，变成隐式放行。
//
// # 三条判据（第 2、3 条是对照组，缺了就漏掉两类错误实现）
//
//  1. 管理员显式 skip → 放行（功能）
//  2. **非管理员**显式 skip → 仍然 403（越权；否则任何人都能自己解禁）
//  3. 管理员**不传** → 仍然 403（不是「管理员一律放行」，那等于把门槛删了）
func TestCreateScriptAdminSkipBindingGate(t *testing.T) {
	// newBindingGateFixture 造一套「用户已绑手机但没绑微信」的场景 ——
	// 这正是现状下会被拦的形态（缺一边就够了）。
	newBindingGateFixture := func(t *testing.T) (*gorm.DB, entity.User, entity.User, int32) {
		t.Helper()
		db := newSearchControllerTestDB(t)
		if err := db.AutoMigrate(&entity.IdempotencyRecord{}); err != nil {
			t.Fatal(err)
		}
		owner := seedControllerUser(t, db, 0, "gate-owner", "user")
		admin := seedControllerUser(t, db, 0, "gate-admin", "admin")
		phone := "13800000001"
		if err := db.Model(&owner).Updates(map[string]any{"balance": 50, "phone": phone}).Error; err != nil {
			t.Fatal(err)
		}
		// 关键：只设 phone，WechatID 保持 nil —— 缺一边就会被门槛拦。
		owner.Phone = &phone
		owner.WechatID = nil
		version, err := service.UploadScriptVersionWithDB(db, admin, "gate", "gate.exe", []byte("MZgate"))
		if err != nil {
			t.Fatal(err)
		}
		previous := scriptDB
		scriptDB = func() *gorm.DB { return db }
		t.Cleanup(func() { scriptDB = previous })
		return db, owner, admin, version.ID
	}

	doCreate := func(t *testing.T, actor entity.User, body string, query string) *httptest.ResponseRecorder {
		t.Helper()
		router := gin.New()
		path := "/api/scripts"
		if query != "" {
			path += "?" + query
		}
		router.POST("/api/scripts", func(c *gin.Context) { c.Set("user", &actor) }, CreateScript)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "gate-"+actor.Username)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("管理员显式 skip → 放行", func(t *testing.T) {
		_, _, admin, versionID := newBindingGateFixture(t)
		rec := doCreate(t, admin, fmt.Sprintf(
			`{"name":"gate","baseDomain":"gate.test","versionId":%d,"skipBindingCheck":true}`, versionID), "")
		if rec.Code == http.StatusForbidden {
			t.Fatalf("管理员显式跳过绑定门槛仍被 403：body=%s。"+
				"这正是本次要修的行为 —— 按钮点了却没用", rec.Body.String())
		}
	})

	t.Run("非管理员显式 skip → 仍然 403（越权对照组）", func(t *testing.T) {
		_, owner, _, versionID := newBindingGateFixture(t)
		rec := doCreate(t, owner, fmt.Sprintf(
			`{"name":"gate","baseDomain":"gate.test","versionId":%d,"skipBindingCheck":true}`, versionID), "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("普通用户传 skipBindingCheck=true 必须仍然 403（否则任何人可自行解禁），实际 %d body=%s",
				rec.Code, rec.Body.String())
		}
	})

	t.Run("管理员不传 → 仍然 403（不是一律放行）", func(t *testing.T) {
		_, _, admin, versionID := newBindingGateFixture(t)
		rec := doCreate(t, admin, fmt.Sprintf(
			`{"name":"gate","baseDomain":"gate.test","versionId":%d}`, versionID), "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("管理员不显式跳过时必须仍然被拦（门槛还在，只是可手动跳过），实际 %d body=%s",
				rec.Code, rec.Body.String())
		}
	})
}

func TestCreateScriptUsesCurrentEXEAfterPublishWithOrWithoutStaleVersion(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}, &entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
		t.Fatal(err)
	}
	admin := seedControllerUser(t, db, 0, "current-exe-admin", "admin")
	owner := seedControllerUser(t, db, 0, "current-exe-owner", "user")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 250, "phone": "13800000006", "wechat_id": "current-exe-owner"}).Error; err != nil {
		t.Fatal(err)
	}
	publish := func(label string, native bool) entity.ScriptVersion {
		t.Helper()
		release, err := service.UploadScriptVersionWithDB(db, admin, label, "fixture.exe", []byte("MZ"+label), native)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	old := publish("old", true)
	current := publish("current", true)
	publish("legacy", false)
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	router := gin.New()
	router.POST("/api/scripts", func(c *gin.Context) { c.Set("user", &owner) }, CreateScript)
	agreement := scriptAgreementFixture(t, db)
	for _, suffix := range []string{"", strings.Replace(agreement, "true", "false", 1), strings.Replace(agreement, "v-test", "stale", 1), strings.Replace(agreement, service.AgreementContentHash("fixture terms"), strings.Repeat("a", 64), 1)} {
		req := httptest.NewRequest("POST", "https://fixture.test/api/scripts", strings.NewReader(`{"name":"without-selection"`+suffix+"}"))
		req.Header.Set("Idempotency-Key", "without-selection")
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != 409 || !strings.Contains(out.Body.String(), "SCRIPT_AGREEMENT_REQUIRED") {
			t.Fatalf("unsigned/stale create got %d %s", out.Code, out.Body)
		}
	}
	call := func(name, versionField string, want entity.ScriptVersion) service.ScriptListItem {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q%s}`, name, versionField+agreement)
		req := httptest.NewRequest(http.MethodPost, "https://fixture.test/api/scripts", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", name)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		var result service.ScriptListItem
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &result) != nil || result.VersionID != want.ID || result.VersionSHA256 != want.SHA256 {
			t.Errorf("%s: got %d %s; want HTTP 200 on release %d", name, out.Code, out.Body.String(), want.ID)
		}
		return result
	}
	first := call("without-selection", "", current)
	var signed int64
	if err := db.Model(&entity.UserScript{}).Where("id = ?", first.ID).Select("agreement_release_id").Scan(&signed).Error; err != nil || signed != 36 {
		t.Fatalf("wrong creation receipt %d %v", signed, err)
	}
	stale := fmt.Sprintf(`,"versionId":%d`, old.ID)
	compat := call("stale-client", stale, current)
	current = publish("updated-again", true)
	if replay := call("without-selection", "", current); replay.ID != first.ID || replay.DownloadURL != first.DownloadURL {
		t.Fatal("retry created a second script after another publication")
	}
	if replay := call("stale-client", stale, current); replay.ID != compat.ID || replay.DownloadURL != compat.DownloadURL {
		t.Fatal("old-client retry created a second script after another publication")
	}
	var count int64
	if err := db.Model(&entity.ScriptEscrowEntry{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("want one debit per script, got %d; %v", count, err)
	}
}

func createSignedScriptFixture(t *testing.T, db *gorm.DB, owner entity.User, input service.CreateUserScriptInput) (service.ScriptListItem, error) {
	t.Helper()
	if !db.Migrator().HasTable(&entity.AgreementHead{}) {
		if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementRelease{}); err != nil {
			t.Fatal(err)
		}
		release := entity.AgreementRelease{Version: "v-test", Body: "fixture terms"}
		if err := db.Create(&release).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&entity.AgreementHead{ID: 1, ReleaseID: release.ID}).Error; err != nil {
			t.Fatal(err)
		}
	}
	release, err := (service.AgreementStore{DB: db}).Current()
	if err != nil {
		t.Fatal(err)
	}
	input.Agreement = &service.ScriptAgreementAcceptance{Accepted: true, Version: release.Version, ContentHash: service.AgreementContentHash(release.Body)}
	return service.CreateUserScriptWithDB(db, owner, input)
}
