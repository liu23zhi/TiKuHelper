package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestAgreementStartupIncludesEditableDefaultV1Draft(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	var drafts []entity.AgreementDraft
	if err := db.Find(&drafts).Error; err != nil || len(drafts) != 1 {
		t.Fatalf("startup draft count=%d err=%v; want one", len(drafts), err)
	}
	d := drafts[0]
	if d.ID == 0 || d.Revision != 1 || d.AgreementContent != service.ApprovedDiagnosticAgreementTemplate() {
		t.Fatal("startup draft must have the exact approved v1.0 template")
	}
	for path, want := range map[string]int{"/api/agreements/current": 404, "/api/agreements/contacts": 200, "/api/admin/agreements/drafts": 401} {
		q := httptest.NewRecorder()
		r.ServeHTTP(q, httptest.NewRequest("GET", path, nil))
		if q.Code != want {
			t.Fatalf("%s code=%d want=%d", path, q.Code, want)
		}
		if path == "/api/agreements/contacts" {
			var got service.AgreementContacts
			if json.Unmarshal(q.Body.Bytes(), &got) != nil || got.Channels == nil || len(got.Channels) != 0 {
				t.Fatal("startup must not prefill contacts")
			}
		}
	}
	s := service.AgreementStore{DB: db}
	d.Body += "\n自有测试：草稿可修改。"
	edit, err := s.SaveDraft(d.ID, d.Revision, d.AgreementContent)
	if err != nil || edit.Revision != 2 || edit.Body != d.Body {
		t.Fatal("unable to edit default as a draft", err)
	}
	if err := s.DeleteDraft(d.ID); err != nil {
		t.Fatal("unable to delete default draft", err)
	}
}
