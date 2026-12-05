package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestScriptVersionUploadRouteRepublishesIdenticalHistoricalEXE(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	if db.Dialector.Name() != "sqlite" {
		t.Fatal("refusing to upload fixture into non-SQLite database")
	}
	admin := entity.User{ID: 331, Role: "admin", Status: "enabled", Username: "script-release-admin", Password: "fixture-version", RegisterSource: "system"}
	archived := entity.User{ID: 332, Role: "admin", Status: "enabled", Username: "script-release-archive", Password: "fixture-version", RegisterSource: "system"}
	if err := db.Create([]entity.User{admin, archived}).Error; err != nil {
		t.Fatal(err)
	}
	const path = "/api/script-versions/upload"
	upload := func(label, filename, file string, native bool, want int) (entity.ScriptVersion, string) {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if err := writer.WriteField("version", label); err != nil {
			t.Fatal(err)
		}
		if native {
			if err := writer.WriteField("nativeLeaseProtocol", "true"); err != nil {
				t.Fatal(err)
			}
		}
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(file)); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: util.GenerateJwtForUser(admin.ID, admin.Password)})
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("upload %q native=%t: got HTTP %d, want %d: %s", label, native, out.Code, want, out.Body.String())
		}
		var release struct {
			entity.ScriptVersion
			Code string `json:"code"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &release); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return release.ScriptVersion, release.Code
	}

	// Direct seed simulates a short version uploaded before numeric labels
	// were normalized, with its original uploader, filename and upload time.
	const rawEXE = "MZolder-numeric-label"
	sum := sha256.Sum256([]byte(rawEXE))
	oldShort := entity.ScriptVersion{Version: "5.0", Filename: "original-5.exe", SHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(rawEXE)),
		Data: []byte(rawEXE), NativeLeaseProtocol: true, CreatedBy: archived.ID, CreatedAt: time.Unix(1000, 0).UTC()}
	if err := db.Create(&oldShort).Error; err != nil {
		t.Fatal(err)
	}
	legacy, _ := upload("3.0", "legacy.exe", "MZlegacy", false, http.StatusOK)
	upload("9", "higher.exe", "MZhighest", true, http.StatusOK)
	lower, _ := upload("6.0", "original-6.exe", "MZlower", true, http.StatusOK)
	higher, _ := upload("8.0.0", "current.exe", "MZcurrent", true, http.StatusOK)
	scripts := []entity.UserScript{
		{UserID: admin.ID, VersionID: higher.ID, Name: "managed", ShortCode: "fixture-managed", BillingMode: entity.ScriptBillingModeEscrow, Enabled: true},
		{UserID: admin.ID, VersionID: legacy.ID, Name: "legacy", ShortCode: "fixture-legacy", Enabled: true},
	}
	if err := db.Create(&scripts).Error; err != nil {
		t.Fatal(err)
	}
	assertCurrent := func(current entity.ScriptVersion) {
		t.Helper()
		var active []entity.ScriptVersion
		if err := db.Select("id").Where("is_current = ?", true).Order("id").Find(&active).Error; err != nil {
			t.Fatal(err)
		}
		if len(active) != 2 ||
			!((active[0].ID == legacy.ID && active[1].ID == current.ID) || (active[0].ID == current.ID && active[1].ID == legacy.ID)) {
			t.Fatalf("unexpected active releases: %+v", active)
		}
		var managed, unmanaged entity.UserScript
		if err := db.First(&managed, scripts[0].ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&unmanaged, scripts[1].ID).Error; err != nil {
			t.Fatal(err)
		}
		if managed.VersionID != current.ID || unmanaged.VersionID != legacy.ID {
			t.Fatalf("unexpected managed=%d legacy=%d release", managed.VersionID, unmanaged.VersionID)
		}
		var count int64
		if err := db.Model(&entity.ScriptVersion{}).Count(&count).Error; err != nil || count != 5 {
			t.Fatalf("historical reactivation must not append any upload row: count=%d err=%v", count, err)
		}
	}
	republished, _ := upload("6", "renamed.exe", "MZlower", true, http.StatusOK)
	if republished.ID != lower.ID || republished.Version != "6.0.0" || republished.Filename != lower.Filename || !republished.IsCurrent {
		t.Fatalf("same package did not reuse immutable historical release: %+v", republished)
	}
	assertCurrent(lower)
	reusedShort, _ := upload("5.0.0", "renamed-5.exe", rawEXE, true, http.StatusOK)
	if reusedShort.ID != oldShort.ID || reusedShort.Version != "5.0" || reusedShort.CreatedBy != archived.ID ||
		reusedShort.Filename != oldShort.Filename || !reusedShort.CreatedAt.Equal(oldShort.CreatedAt) || !reusedShort.IsCurrent {
		t.Fatalf("short legacy label did not reuse the historical record: %+v", reusedShort)
	}
	t.Logf("reactivated label %s, and legacy label %s, with original upload metadata", republished.Version, reusedShort.Version)
	if _, code := upload("6.0", "changed.exe", "MZnot-the-same", true, http.StatusConflict); code != "SCRIPT_VERSION_CONFLICT" {
		t.Fatalf("unexpected file conflict code: %s", code)
	}
	if _, code := upload("6.0", "wrong-lane.exe", "MZlower", false, http.StatusConflict); code != "SCRIPT_VERSION_CONFLICT" {
		t.Fatalf("unexpected compatibility conflict code: %s", code)
	}
	assertCurrent(oldShort)

	// Simulate a catalog where a shorter historical alias and its canonical
	// spelling already coexist. A different artifact at the shorter label
	// must not silently win over the canonical version requested by the admin.
	shadowed := oldShort
	shadowed.ID, shadowed.Version, shadowed.IsCurrent = 0, "6.0", false
	if err := db.Create(&shadowed).Error; err != nil {
		t.Fatal(err)
	}
	if _, code := upload("6.0", "shadowed.exe", rawEXE, true, http.StatusConflict); code != "SCRIPT_VERSION_CONFLICT" {
		t.Fatalf("unexpected shadowed legacy conflict code: %s", code)
	}
	var stillCurrent entity.ScriptVersion
	if err := db.First(&stillCurrent, oldShort.ID).Error; err != nil || !stillCurrent.IsCurrent {
		t.Fatalf("legacy alias conflict switched the current release: err=%v", err)
	}
	var stored entity.ScriptVersion
	if err := db.First(&stored, higher.ID).Error; err != nil || string(stored.Data) != "MZcurrent" || stored.SHA256 != higher.SHA256 {
		t.Fatalf("the previously current package was changed: err=%v", err)
	}
}
