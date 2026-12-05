package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestScriptVersionListShowsUploaderUsernameOnlyToAdmin(t *testing.T) {
	db := newSearchControllerTestDB(t)
	reader := seedControllerUser(t, db, 0, "release-reader", "admin")
	uploader := seedControllerUser(t, db, 0, "release-uploader", "admin")
	archived := seedControllerUser(t, db, 0, "release-archived", "admin")
	member := seedControllerUser(t, db, 0, "release-member", "user")
	publish := func(user entity.User, version string) entity.ScriptVersion {
		t.Helper()
		release, err := service.UploadScriptVersionWithDB(db, user, version, "fixture.exe", []byte("MZfixture"), true)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	before := publish(archived, "2.0")
	current := publish(uploader, "1.0")
	if err := db.Delete(&archived).Error; err != nil {
		t.Fatal(err)
	}

	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	const path = "/api/script-versions"
	call := func(user *entity.User) *httptest.ResponseRecorder {
		router := gin.New()
		router.GET(path, func(c *gin.Context) { c.Set("user", user) }, ScriptVersionList)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodGet, path, nil))
		return out
	}
	mustList := func(t *testing.T, user *entity.User) []map[string]any {
		t.Helper()
		out := call(user)
		if out.Code != http.StatusOK {
			t.Fatalf("GET versions returned %d: %s", out.Code, out.Body.String())
		}
		var rows []map[string]any
		if err := json.Unmarshal(out.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
			t.Fatalf("want two version rows, got %s (%v)", out.Body.String(), err)
		}
		for i, release := range []entity.ScriptVersion{current, before} {
			wantTime, err := release.CreatedAt.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			var recordedTime string
			if err := json.Unmarshal(wantTime, &recordedTime); err != nil {
				t.Fatal(err)
			}
			if rows[i]["version"] != release.Version || rows[i]["createdBy"] != float64(release.CreatedBy) ||
				rows[i]["createdAt"] != recordedTime || rows[i]["isCurrent"] != (i == 0) {
				t.Fatalf("version row %d lost its recorded label, uploader ID, upload time or current flag: %+v", i, rows[i])
			}
		}
		return rows
	}
	t.Run("admin username and archived fallback", func(t *testing.T) {
		rows := mustList(t, &reader)
		t.Logf("admin sees uploader username %v, uploaded labels %v then %v", rows[0]["uploaderUsername"], rows[0]["version"], rows[1]["version"])
		if rows[0]["uploaderUsername"] != uploader.Username {
			t.Fatalf("admin uploader username = %v, want %q", rows[0]["uploaderUsername"], uploader.Username)
		}
		if _, exists := rows[1]["uploaderUsername"]; exists {
			t.Fatalf("archived uploader should expose only persisted ID: %+v", rows[1])
		}
		delete(rows[0], "uploaderUsername")
		if memberRows := mustList(t, &member); !reflect.DeepEqual(rows, memberRows) {
			t.Fatalf("admin metadata beyond uploader username escaped the existing contract: admin=%+v, member=%+v", rows, memberRows)
		}
	})
	t.Run("member and unauthenticated access", func(t *testing.T) {
		for _, row := range mustList(t, &member) {
			if _, exists := row["uploaderUsername"]; exists {
				t.Fatalf("member can see uploader name: %+v", row)
			}
		}
		if out := call(nil); out.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated list returned %d: %s", out.Code, out.Body.String())
		}
		t.Log("member response does not include uploaderUsername; unauthenticated status 401")
	})
	t.Run("role-dependent list is not cached", func(t *testing.T) {
		for _, user := range []*entity.User{&reader, &member, nil} {
			if got := call(user).Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
		}
	})
	t.Run("empty array", func(t *testing.T) {
		if err := db.Delete(&entity.ScriptVersion{}, "id IN ?", []int32{before.ID, current.ID}).Error; err != nil {
			t.Fatal(err)
		}
		for _, user := range []*entity.User{&reader, &member} {
			if out := call(user); out.Code != http.StatusOK || out.Body.String() != "[]" {
				t.Fatalf("empty version list returned %d: %s", out.Code, out.Body.String())
			}
		}
	})
}
