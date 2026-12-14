package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func requireBuiltInAgreementRelease(t *testing.T, db *gorm.DB) entity.AgreementRelease {
	t.Helper()
	want := service.ApprovedDiagnosticAgreementTemplate()
	release, err := (service.AgreementStore{DB: db}).Current()
	if err != nil || release.ID == 0 || release.Revision != 1 ||
		release.Version != "v1.2-retention" || release.Version != want.Version || release.Summary != want.Summary || release.Body != want.Body ||
		release.PublishedAt.IsZero() {
		t.Fatalf("startup should publish the exact retention notice: id=%d version=%q err=%v", release.ID, release.Version, err)
	}
	return release
}

func TestAgreementStartupPublishesBuiltInRetentionNotice(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	current := requireBuiltInAgreementRelease(t, db)
	for _, model := range []any{&entity.AgreementDraft{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}, &entity.AgreementWebConsent{}} {
		var count int64
		if err := db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("startup must not leave a draft or create consent in %T: count=%d err=%v", model, count, err)
		}
	}
	for path, want := range map[string]int{
		"/api/agreements/current": http.StatusOK, "/api/agreements/contacts": http.StatusOK, "/api/admin/agreements/drafts": http.StatusUnauthorized,
	} {
		q := httptest.NewRecorder()
		r.ServeHTTP(q, httptest.NewRequest(http.MethodGet, path, nil))
		if q.Code != want {
			t.Fatalf("%s code=%d want=%d", path, q.Code, want)
		}
		switch path {
		case "/api/agreements/current":
			var got struct {
				entity.AgreementRelease
				ContentHash string `json:"content_hash"`
			}
			if json.Unmarshal(q.Body.Bytes(), &got) != nil || got.Version != current.Version ||
				got.Summary != current.Summary || got.Body != current.Body || !got.PublishedAt.Equal(current.PublishedAt) ||
				got.ContentHash != service.AgreementContentHash(current.Body) {
				t.Fatal("public route did not expose the newly published built-in version and hash")
			}
		case "/api/agreements/contacts":
			var got service.AgreementContacts
			if json.Unmarshal(q.Body.Bytes(), &got) != nil || got.Channels == nil || len(got.Channels) != 0 {
				t.Fatal("startup must not prefill contacts")
			}
		}
	}
}

func createSignedScriptFixture(t *testing.T, db *gorm.DB, owner entity.User, input service.CreateUserScriptInput) (service.ScriptListItem, error) {
	t.Helper()
	release := requireBuiltInAgreementRelease(t, db)
	input.Agreement = &service.ScriptAgreementAcceptance{Accepted: true, Version: release.Version, ContentHash: service.AgreementContentHash(release.Body)}
	return service.CreateUserScriptWithDB(db, owner, input)
}
