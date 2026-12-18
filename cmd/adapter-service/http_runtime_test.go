package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/proxysource"
	"gorm.io/gorm"
)

func TestHTTPRuntimeListenDefaultsAndValidation(t *testing.T) {
	for _, tt := range []struct {
		name, address, gateway, want string
		invalid                      bool
	}{
		{name: "standalone", want: ":8060"},
		{name: "standalone custom", address: "127.0.0.1:9999", want: "127.0.0.1:9999"},
		{name: "gateway", gateway: "1", want: "127.0.0.1:8061"},
		{name: "gateway ipv6", gateway: "true", address: "[::1]:9999", want: "[::1]:9999"},
		{name: "gateway refuses public listener", gateway: "1", address: "0.0.0.0:8061", invalid: true},
		{name: "gateway refuses hostname", gateway: "1", address: "localhost:8061", invalid: true},
		{name: "invalid port", address: "127.0.0.1:70000", invalid: true},
		{name: "zero port", address: "127.0.0.1:0", invalid: true},
		{name: "url", address: "http://127.0.0.1:8060", invalid: true},
		{name: "invalid flag", gateway: "maybe", invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TIKU_LISTEN_ADDRESS", tt.address)
			t.Setenv("TIKU_INTERNAL_GATEWAY", tt.gateway)
			t.Setenv("TIKU_APP_MODE", "production")
			config, err := loadHTTPRuntime()
			if tt.invalid {
				if err == nil {
					t.Fatalf("accepted invalid listener %q, gateway %q", tt.address, tt.gateway)
				}
				return
			}
			if err != nil || config.Address != tt.want {
				t.Fatalf("address=%q error=%v, want %q", config.Address, err, tt.want)
			}
		})
	}
}

func TestHTTPRuntimeGatewayTrustsOnlyLocalNginx(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("TIKU_LISTEN_ADDRESS", "")
	t.Setenv("TIKU_INTERNAL_GATEWAY", "1")
	local := []string{"127.0.0.1/32", "::1/128"}
	policy := newIngressPolicy(nil, true, "", local, local)
	router := gin.New()
	router.TrustedPlatform = resolvedClientHeader
	_ = router.SetTrustedProxies(nil)
	router.Use(policy.https)
	router.GET("/", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ip": c.ClientIP(), "https": c.GetBool("script_proxy_https")})
	})
	for _, tt := range []struct {
		peer, wantIP string
		wantHTTPS    bool
	}{
		{"127.0.0.1:5555", "203.0.113.9", true},
		{"[::1]:5555", "203.0.113.9", true},
		{"198.51.100.1:5555", "198.51.100.1", false},
		{"172.18.0.1:5555", "172.18.0.1", false},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tt.peer
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		req.Header.Set("X-Forwarded-Proto", "https")
		response := httptest.NewRecorder()
		withIngress(router, func() *ingressPolicy { return policy }).ServeHTTP(response, req)
		want := `"https":false`
		if tt.wantHTTPS {
			want = `"https":true`
		}
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"ip":"`+tt.wantIP+`"`) || !strings.Contains(response.Body.String(), want) {
			t.Fatalf("peer %s: %s", tt.peer, response.Body.String())
		}
	}
}

func TestDirectPolicyRefreshFailurePreservesSnapshot(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	policy := new(directPolicies)
	request := httptest.NewRequest("GET", "/", nil)
	request.RemoteAddr = "192.0.2.9:2321"
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	if policy.refresh(db) == nil || policy.current.Load().clientIP(request) != "192.0.2.9" {
		t.Fatal("cold start trusted external headers")
	}
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if policy.refresh(db) != nil || policy.current.Load().clientIP(request) != "203.0.113.9" {
		t.Fatal("empty settings rejected XFF")
	}
	prev := policy.current.Load()
	row := entity.SystemSetting{Key: proxysource.SettingKey, Value: `["198.51.100.1"]`}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if policy.refresh(db) != nil || policy.current.Load().clientIP(request) != "192.0.2.9" || prev.clientIP(request) != "203.0.113.9" {
		t.Fatal("new policy not isolated")
	}
	row.Value = "broken"
	if err := db.Save(&row).Error; err != nil {
		t.Fatal(err)
	}
	if policy.refresh(db) == nil || policy.current.Load().clientIP(request) != "192.0.2.9" || proxysource.Status(nil) != "failed" {
		t.Fatal("failure broadened trust")
	}
}
