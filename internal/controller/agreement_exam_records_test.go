package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestExamAgreementRecordsEndpointAndLegacyShape(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "agreement-records.sqlite")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&entity.Log{}, &entity.User{}, &entity.UserScript{}, &entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := registry.EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	fixtures := []entity.UserScript{
		{UserID: 11, VersionID: 1, AgreementReleaseID: &release.ID, ShortCode: "fixture-active", Enabled: true, CreatedAt: now.Add(-time.Hour)},
		{UserID: 11, VersionID: 1, AgreementReleaseID: &release.ID, ShortCode: "fixture-deleted", DeletedAt: &now, CreatedAt: now.Add(-time.Hour)},
		{UserID: 11, VersionID: 1, AgreementReleaseID: &release.ID, ShortCode: "fixture-spent", Enabled: true, CreatedAt: now.Add(-time.Hour), LauncherMaxUses: 1, LauncherUsedCount: 1},
	}
	if err := db.Create(&fixtures).Error; err != nil {
		t.Fatal(err)
	}
	previousDB := agreementDB
	agreementDB = func() *gorm.DB { return db }
	t.Cleanup(func() { agreementDB = previousDB })
	router := gin.New()
	role := "admin"
	router.Use(func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 9, Username: "fixture-admin", Role: role})
		c.Next()
	})
	const path = "/api/admin/agreements/records"
	router.GET(path, AgreementAuditRecords)
	call := func(query string, status int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "https://fixture.invalid"+path+"?"+query, nil)
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("GET %q = %d, want %d: %s", query, w.Code, status, w.Body)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("GET %q JSON: %v", query, err)
			}
		}
	}
	const exam = "scope=exam_client"
	var legacy []service.AgreementRecord
	call(exam, http.StatusOK, &legacy)
	if len(legacy) != 3 || !legacy[1].Accepted || legacy[1].ScriptID == nil || *legacy[1].ScriptID != fixtures[1].ID {
		t.Fatalf("legacy rows lost signing evidence: %+v", legacy)
	}
	var page service.ExamAgreementRecordPage
	call(exam+"&scriptState=available", http.StatusOK, &page)
	if len(page.Items) != 1 || page.Items[0].ScriptID != fixtures[0].ID || page.Items[0].State != "available" || page.NextCursor != "" {
		t.Fatalf("available = %+v", page)
	}
	call(exam+"&scriptState=unavailable&scriptReason=deleted", http.StatusOK, &page)
	if len(page.Items) != 1 || page.Items[0].ScriptID != fixtures[1].ID || page.Items[0].Reason != "deleted" || page.Items[0].DeletedAt == nil {
		t.Fatalf("deleted = %+v", page)
	}
	for _, query := range []string{
		exam + "&scriptReason=deleted", exam + "&cursor=1.2",
		exam + "&scriptState=available&scriptState=unavailable", exam + "&scriptState=available&scriptReason=deleted",
		exam + "&scriptState=unavailable&scriptReason=", exam + "&scriptState=unavailable&cursor=",
		exam + "&scriptState=unavailable&cursor=not-a-cursor", exam + "&scriptState=unavailable&offset=1", "scope=webui&scriptState=available",
	} {
		call(query, http.StatusBadRequest, nil)
	}
	role = "user"
	call(exam+"&scriptState=available", http.StatusForbidden, nil)
	var audits int64
	if err := db.Model(&entity.Log{}).Count(&audits).Error; err != nil || audits != 3 {
		t.Fatalf("only successful admin reads should be audited, got %d: %v", audits, err)
	}
}
