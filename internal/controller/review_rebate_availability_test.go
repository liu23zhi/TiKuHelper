package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestReviewRebateAvailabilityMatchesExistingActivityAndUserView(t *testing.T) {
	db := newReviewRebateControllerTestDB(t)
	installReviewRebateTestDB(t, db)
	member := seedReviewRebateControllerUser(t, db, 699, "availability-member", "user")
	program, _ := seedReviewRebateControllerProgram(t, db)
	setReviewRebateControllerSwitch(t, db, false)
	var actor *entity.User
	router := gin.New()
	auth := func(c *gin.Context) {
		if actor != nil {
			c.Set("user", actor)
		}
	}
	router.GET("/availability", auth, ReviewRebateAvailability)
	router.GET("/program", auth, ReviewRebateProgram)
	read := func(path string) *httptest.ResponseRecorder {
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodGet, path, nil))
		return out
	}
	if out := read("/availability"); out.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous availability: %d", out.Code)
	}
	actor = &member
	for _, enabled := range []bool{true, false, true} {
		if err := db.Model(&program).Update("enabled", enabled).Error; err != nil {
			t.Fatal(err)
		}
		// The real reported state: enabled activity plus stale legacy false.
		availability := read("/availability")
		if availability.Code != http.StatusOK || availability.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("availability: %d %s", availability.Code, availability.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(availability.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body) != 1 || body["enabled"] != enabled {
			t.Fatalf("availability leaks detail or disagrees with activity: %v", body)
		}
		detail := read("/program")
		if enabled && detail.Code != http.StatusOK {
			t.Fatalf("existing enabled activity blocked: %d %s", detail.Code, detail.Body.String())
		}
		if !enabled && detail.Code != http.StatusBadRequest {
			t.Fatalf("disabled activity open: %d", detail.Code)
		}
	}
	var legacy entity.SystemSetting
	if err := db.Where("key = ?", service.ReviewRebateEnabledSettingKey).Take(&legacy).Error; err != nil || legacy.Value != "false" {
		t.Fatalf("reads changed persisted legacy state: %+v %v", legacy, err)
	}
}

func TestReviewRebateAvailabilityExplainsClosedStateOnlyToAdmin(t *testing.T) {
	t.Setenv("EXTENSION_EDGE_ID", "")
	t.Setenv("EXTENSION_CHROME_ID", "")
	db := newReviewRebateControllerTestDB(t)
	installReviewRebateTestDB(t, db)
	program, _ := seedReviewRebateControllerProgram(t, db)
	setReviewRebateControllerSwitch(t, db, true)
	actor := entity.User{ID: 100, Role: "user", Status: "enabled"}
	router := gin.New()
	auth := func(c *gin.Context) { c.Set("user", &actor) }
	router.GET("/user/availability", auth, ReviewRebateAvailability)
	router.GET("/admin/programs", auth, AdminReviewRebatePrograms)
	type requestMarker struct{}
	probes := 0
	if err := db.Callback().Row().Before("gorm:row").Register("test:availability_probe_context", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "u.gift_balance") {
			probes++
			if tx.Statement.Context.Value(requestMarker{}) != "request" || dbqueue.PriorityFromContext(tx.Statement.Context) != dbqueue.PriorityLow {
				t.Errorf("schema probe lost its request context or low priority")
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	read := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request = request.WithContext(context.WithValue(request.Context(), requestMarker{}, "request"))
		router.ServeHTTP(w, request)
		return w
	}
	const adminPath = "/admin/programs?includeAvailability=true"
	if w := read(adminPath); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "availability") {
		t.Fatalf("member read admin diagnostics: %d %s", w.Code, w.Body)
	}
	actor.Role = "admin"
	for _, tc := range []struct {
		active, configured bool
		want               string
	}{
		{false, true, "disabled"},
		{true, false, "store_unconfigured"},
		{true, true, "open"},
		{false, false, "disabled"},
	} {
		edge := ""
		if tc.configured {
			edge = service.DefaultEdgeExtensionID
		}
		t.Setenv("EXTENSION_EDGE_ID", edge)
		if err := db.Model(&program).Update("enabled", tc.active).Error; err != nil {
			t.Fatal(err)
		}
		before := probes
		w := read("/user/availability")
		body := decodeJSONObject(t, w.Body.Bytes())
		if probes-before != 1 || w.Code != http.StatusOK || len(body) != 1 || body["enabled"] != (tc.want == "open") {
			t.Fatalf("public availability for %v: %d %v (%d probes)", tc, w.Code, body, probes-before)
		}
		w = read(adminPath)
		body = decodeJSONObject(t, w.Body.Bytes())
		details, _ := body["availability"].(map[string]any)
		if w.Code != http.StatusOK || details["reason"] != tc.want || strings.Contains(w.Body.String(), service.DefaultEdgeExtensionID) {
			t.Fatalf("admin availability for %v: %d %s", tc, w.Code, w.Body)
		}
	}
	if err := db.Migrator().DropTable(&entity.ReviewRebateRule{}); err != nil {
		t.Fatal(err)
	}
	if w := read(adminPath); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "schema_unavailable") {
		t.Fatalf("missing schema: %d %s", w.Code, w.Body)
	}
	if w := read("/user/availability"); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"enabled":false}` {
		t.Fatalf("missing schema public shape: %d %s", w.Code, w.Body)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	if w := read(adminPath); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "read_failed") || strings.Contains(w.Body.String(), "database is closed") {
		t.Fatalf("failed DB read: %d %s", w.Code, w.Body)
	}
	if w := read("/user/availability"); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "enabled") {
		t.Fatalf("failed DB must not pass as disabled: %d %s", w.Code, w.Body)
	}
}
