package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestScriptVersionUploadAndHistoryRoutesKeepReleasesIndependent(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	if db.Dialector.Name() != "sqlite" {
		t.Fatal("refusing to upload fixture into non-SQLite database")
	}
	admin := entity.User{ID: 331, Role: "admin", Status: "enabled", Username: "script-release-admin", Password: "fixture-version", RegisterSource: "system"}
	member := entity.User{ID: 332, Role: "user", Status: "enabled", Username: "script-release-member", Password: "fixture-version", RegisterSource: "system"}
	if err := db.Create([]entity.User{admin, member}).Error; err != nil {
		t.Fatal(err)
	}
	signWebUIForTest(t, router, admin.ID, util.GenerateJwtForUser(admin.ID, admin.Password))
	signWebUIForTest(t, router, member.ID, util.GenerateJwtForUser(member.ID, member.Password))
	const versions = "/api/script-versions"
	request := func(method, path string, user *entity.User, body *bytes.Buffer, contentType string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, body)
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if user != nil {
			req.AddCookie(&http.Cookie{Name: "tiku_token", Value: util.GenerateJwtForUser(user.ID, user.Password)})
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, path, out.Code, want, out.Body.String())
		}
		return out
	}
	upload := func(label *string, filename, file string, native bool) entity.ScriptVersion {
		t.Helper()
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if label != nil {
			if err := writer.WriteField("version", *label); err != nil {
				t.Fatal(err)
			}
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
		out := request(http.MethodPost, versions+"/upload", &admin, &body, writer.FormDataContentType(), http.StatusOK)
		var release entity.ScriptVersion
		if err := json.Unmarshal(out.Body.Bytes(), &release); err != nil {
			t.Fatal(err)
		}
		return release
	}
	type historyRow struct {
		entity.ScriptVersion
		UploadHistoryHidden bool `json:"uploadHistoryHidden"`
	}
	list := func() []historyRow {
		t.Helper()
		out := request(http.MethodGet, versions, &admin, &bytes.Buffer{}, "", http.StatusOK)
		var rows []historyRow
		if err := json.Unmarshal(out.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	remove := func(path string, user *entity.User, want int) {
		t.Helper()
		request(http.MethodDelete, path, user, &bytes.Buffer{}, "", want)
	}
	label := "0.1"
	nativeOld := upload(&label, "old.exe", "MZold", true)
	legacy := upload(&label, "legacy.exe", "MZlegacy", false)
	newNative := upload(&label, "new.exe", "MZnew", true)
	duplicate := upload(&label, "repeat.exe", "MZnew", true)
	if nativeOld.ID >= legacy.ID || legacy.ID >= newNative.ID || newNative.ID >= duplicate.ID ||
		nativeOld.Version != label || legacy.Version != label || newNative.Version != label || duplicate.Version != label ||
		duplicate.SHA256 != newNative.SHA256 || duplicate.Filename != "repeat.exe" {
		t.Fatal("same label across files and lanes, including identical bytes, must record separate immutable releases")
	}
	noLabel := upload(nil, "no-label.exe", "MZblank", true)
	if noLabel.Version != "" {
		t.Fatalf("omitting a label should not generate one: %q", noLabel.Version)
	}
	longLabel := "候选/内部\r\n" + strings.Repeat("新", 128)
	current := upload(&longLabel, "current.exe", "MZcurrent", true)
	if current.Version != longLabel {
		t.Fatalf("label changed: %q", current.Version)
	}

	single := fmt.Sprintf("%s/%d", versions, nativeOld.ID)
	remove(single, nil, http.StatusUnauthorized)
	remove(single, &member, http.StatusForbidden)
	remove(versions, &member, http.StatusForbidden)
	remove(versions+"/no-such-id", &admin, http.StatusBadRequest)
	if rows := list(); len(rows) != 6 {
		t.Fatalf("unauthorized operations removed records: %d", len(rows))
	}
	remove(single, &admin, http.StatusNoContent)
	remove(single, &admin, http.StatusNoContent)
	if rows := list(); len(rows) != 5 || rows[0].ID != current.ID || !rows[0].IsCurrent || rows[0].UploadHistoryHidden {
		t.Fatalf("single deletion did not affect only that history row: %+v", rows)
	}
	remove(fmt.Sprintf("%s/%d", versions, current.ID), &admin, http.StatusNoContent)
	if rows := list(); len(rows) != 5 || rows[0].ID != current.ID || !rows[0].IsCurrent || !rows[0].UploadHistoryHidden {
		t.Fatalf("deleting current upload history unexpectedly unpublished it: %+v", rows)
	}
	remove(versions, &admin, http.StatusNoContent)
	remove(versions, &admin, http.StatusNoContent)
	if rows := list(); len(rows) != 2 || rows[0].ID != current.ID || rows[1].ID != legacy.ID ||
		!rows[0].UploadHistoryHidden || !rows[1].UploadHistoryHidden || !rows[0].IsCurrent || !rows[1].IsCurrent {
		t.Fatalf("clear should leave current rows for both lanes but no upload history: %+v", rows)
	}
	for _, release := range []entity.ScriptVersion{nativeOld, current} {
		path := fmt.Sprintf("%s/%d/download", versions, release.ID)
		out := request(http.MethodGet, path, &admin, &bytes.Buffer{}, "", http.StatusOK)
		want := map[int32]string{nativeOld.ID: "MZold", current.ID: "MZcurrent"}[release.ID]
		if out.Body.String() != want || out.Header().Get("ETag") != fmt.Sprintf("%q", release.SHA256) {
			t.Fatalf("deleting history changed immutable release %d: %s", release.ID, out.Body.String())
		}
		if release.ID == current.ID && out.Header().Get("X-Script-Version") != "" {
			t.Fatal("multiline label must not be copied into response header")
		}
	}
	fresh := upload(&label, "after-clear.exe", "MZafter", true)
	if rows := list(); len(rows) != 2 || rows[0].ID != fresh.ID || rows[0].UploadHistoryHidden || !rows[0].IsCurrent {
		t.Fatalf("new upload after clear did not start a fresh history: %+v", rows)
	}
	t.Log("reused 0.1 across EXEs and protocol lanes; single and clear removed only history, not current releases or old downloads")
}
