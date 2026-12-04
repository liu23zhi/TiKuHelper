package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestAgreementCopyAndPublishConsumesDraft(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := db.DB()
	raw.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = raw.Close() })
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	previous := agreementDB
	agreementDB = func() *gorm.DB { return db }
	t.Cleanup(func() { agreementDB = previous })
	store := service.AgreementStore{DB: db}
	initial, err := store.SaveDraft(0, 0, service.ApprovedDiagnosticAgreementTemplate())
	if err != nil {
		t.Fatal(err)
	}
	r1, err := store.Publish(initial.ID, initial.Revision)
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	role := "user"
	r.Use(func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 9, Username: "fixture-admin", Role: role})
		c.Next()
	})
	r.GET("/drafts", AgreementDrafts)
	r.GET("/drafts/:id", AgreementDraftPreview)
	r.PUT("/drafts/:id", EditAgreementDraft)
	r.POST("/drafts/:id/publish", PublishAgreementDraft)
	r.POST("/releases/:id/copy-to-draft", CopyAgreementReleaseToDraft)
	call := func(method, path, request string, status int, output any) string {
		t.Helper()
		req := httptest.NewRequest(method, "https://fixture.test"+path, strings.NewReader(request))
		req.RemoteAddr = "127.0.0.1:8090"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" && status != 403 {
			t.Fatalf("%s %s = %d %v %s; want %d", method, path, w.Code, w.Header(), w.Body, status)
		}
		if output != nil {
			if err := json.Unmarshal(w.Body.Bytes(), output); err != nil {
				t.Fatal(err)
			}
		}
		return w.Body.String()
	}
	copyPath := fmt.Sprintf("/releases/%d/copy-to-draft", r1.ID)
	call("POST", copyPath, "", 403, nil)
	role = "admin"
	call("POST", "/releases/999/copy-to-draft", "", 404, nil)
	call("POST", copyPath, `{"body":"forged"}`, 400, nil)
	var draft entity.AgreementDraft
	call("POST", copyPath, "", 200, &draft)
	if draft.ID <= initial.ID || draft.Revision != 1 || draft.AgreementContent != initial.AgreementContent {
		t.Fatalf("copy is not a fresh draft with exact content: %+v", draft)
	}
	var audit entity.Log
	if err := db.Where("module = ? AND action = ?", "agreement", logActionCreate).First(&audit).Error; err != nil ||
		!strings.Contains(audit.Description, fmt.Sprintf("release=%d draft=%d", r1.ID, draft.ID)) {
		t.Fatalf("missing copy source/destination audit: %+v / %v", audit, err)
	}
	draftPath := fmt.Sprintf("/drafts/%d", draft.ID)
	publish := draftPath + "/publish"
	if got := call("POST", publish, `{"revision":1}`, 409, nil); !strings.Contains(got, `"code":"version_already_published"`) {
		t.Fatal(got)
	}
	var preview struct {
		Draft entity.AgreementDraft `json:"draft"`
	}
	call("GET", draftPath, "", 200, &preview)
	if preview.Draft != draft {
		t.Fatal("rejected publication changed the copied draft")
	}
	call("PUT", draftPath, `{"version":"v1.2","summary":"新版摘要","body":"新版用户协议","revision":1}`, 200, &draft)
	call("POST", publish, `{"revision":1}`, 409, nil)
	// A failed audit must roll back the publication *and* the draft deletion.
	if err := db.Migrator().DropTable(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	call("POST", publish, `{"revision":2}`, 503, nil)
	var retained entity.AgreementDraft
	if err := db.First(&retained, draft.ID).Error; err != nil || retained != draft {
		t.Fatalf("failed publication did not retain the draft: %+v / %v", retained, err)
	}
	if current, err := store.Current(); err != nil || current.ID != r1.ID {
		t.Fatalf("failed publication changed the head: %+v / %v", current, err)
	}
	if err := db.AutoMigrate(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	var r2, replay entity.AgreementRelease
	call("POST", publish, `{"revision":2}`, 200, &r2)
	call("GET", draftPath, "", 404, nil)
	call("POST", publish, `{"revision":2}`, 200, &replay)
	if r2.ID <= r1.ID || r2.DraftID != draft.ID || r2.Version != draft.Version || r2.Body != draft.Body || r2 != replay {
		t.Fatalf("release or replay mismatch: %+v / %+v", r2, replay)
	}
	if got := call("GET", "/drafts", "", 200, nil); got != "[]" {
		t.Fatal("published draft still visible: " + got)
	}
	var original entity.AgreementRelease
	if err := db.First(&original, r1.ID).Error; err != nil || original.Body != r1.Body || original.Summary != r1.Summary || original.Version != r1.Version {
		t.Fatalf("copy or publication mutated the original release: %+v / %v", original, err)
	}
	if err := db.First(&retained, draft.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("published draft not physically removed: %v", err)
	}
}
