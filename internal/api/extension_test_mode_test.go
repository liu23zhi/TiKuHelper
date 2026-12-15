package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestExtensionTestDistributionRealRoutes(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	t.Setenv("EXTENSION_CACHE_DIR", t.TempDir())
	r, db := newHostAdmissionRouter(t)
	const adminPath = "/api/admin/extension-test"
	const latest = "/api/extension-test/latest"
	const download = "/api/extension-test/download?sha256="
	const local = "127.0.0.1:8060"
	const lan = "192.168.2.10:8060"
	const remote = "198.51.100.44:3050"
	const password = "isolated-test-only"
	for id, role := range map[int32]string{817: "admin", 818: "user"} {
		if err := db.Create(&entity.User{ID: id, Role: role, Username: "package-" + role, Password: password, Status: "enabled"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	admin, user := util.GenerateJwtForUser(817, password), util.GenerateJwtForUser(818, password)
	signWebUIForTest(t, r, 817, admin)
	signWebUIForTest(t, r, 818, user)
	request := func(method, path, host, peer, token, contentType string, body []byte, extra ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Host, req.RemoteAddr = host, peer
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if len(extra) > 0 {
			req.Header.Set(extra[0], extra[1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, want int, code string) {
		t.Helper()
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Location") != "" {
			t.Fatalf("expected %d (no cache or redirect), got %d %s", want, w.Code, w.Header().Get("Cache-Control"))
		}
		if code != "" {
			var body map[string]any
			if json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != code || len(body) != 2 {
				t.Fatalf("unexpected error shape: HTTP %d", w.Code)
			}
		}
	}
	read := func(path string) *httptest.ResponseRecorder { return request("GET", path, local, local, "", "", nil) }
	state := func(w *httptest.ResponseRecorder) service.ExtensionTestState {
		t.Helper()
		expect(w, 200, "")
		var v service.ExtensionTestState
		if json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal("invalid admin response")
		}
		return v
	}
	manage := func(method string, data string) *httptest.ResponseRecorder {
		return request(method, adminPath, lan, lan, admin, "application/json", []byte(data))
	}
	upload := func(name string, files ...[]byte) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		m := multipart.NewWriter(&buf)
		for _, file := range files {
			p, err := m.CreateFormFile("file", name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = p.Write(file); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		return request("POST", adminPath, lan, lan, admin, m.FormDataContentType(), buf.Bytes())
	}
	for _, method := range []string{"GET", "PUT", "POST", "DELETE"} {
		for token, want := range map[string]int{"": 401, user: 403} {
			if w := request(method, adminPath, local, local, token, "", nil); w.Code != want {
				t.Fatalf("%s admin protection %d want %d", method, w.Code, want)
			}
		}
	}
	if s := state(manage("GET", "")); s.Enabled || s.Release != nil {
		t.Fatal("not empty by default")
	}
	expect(read(latest), 404, "extension_test_unavailable")
	expect(read(download+strings.Repeat("a", 64)), 404, "extension_test_unavailable")
	archive, err := testfixture.ExtensionZIP(testfixture.ExtensionFiles(false))
	if err != nil {
		t.Fatal(err)
	}
	expect(upload("invalid.zip", []byte("not zip")), 400, "invalid_extension_test_package")
	expect(upload("build.zip", archive, archive), 400, "invalid_request")
	expect(upload("large.crx", make([]byte, service.MaxExtensionTestBytes+1)), 413, "extension_test_too_large")
	// A multipart body beyond the ordinary 24 MiB group reaches validation.
	expect(upload("large.crx", make([]byte, (24<<20)+65536)), 400, "invalid_extension_test_package")
	st := state(upload("build.zip", archive))
	if st.Enabled || st.Release == nil || !st.Release.OrdinaryNative || st.Release.Format != "zip" ||
		st.Release.OriginalSHA256 != fmt.Sprintf("%x", sha256.Sum256(archive)) || st.Release.DownloadURL != download+st.Release.SHA256 {
		t.Fatalf("invalid release: %+v", st)
	}
	expect(read(latest), 404, "extension_test_unavailable")
	toggle := func(enabled bool, digest string) *httptest.ResponseRecorder {
		return manage("PUT", fmt.Sprintf(`{"enabled":%t,"sha256":%q}`, enabled, digest))
	}
	digest := st.Release.SHA256
	expect(toggle(true, st.Release.OriginalSHA256), 409, "extension_test_changed")
	expect(manage("PUT", `{"enabled":true,"enabled":false,"sha256":"`+digest+`"}`), 400, "invalid_request")
	expect(manage("PUT", `{"enabled":true}`), 400, "invalid_request")
	if !state(toggle(true, digest)).Enabled {
		t.Fatal("could not enable verified package")
	}
	for _, path := range []string{latest, download + digest} {
		for _, source := range [][2]string{{remote, lan}, {lan, remote}, {"localhost:8060", local}, {"127.1:8060", local}} {
			expect(request("GET", path, source[0], source[1], "", "", nil), 403, "extension_test_private_only")
		}
		for _, header := range [][2]string{{"Origin", "http://" + lan}, {"X-Forwarded-For", "127.0.0.1"}, {"Cookie", "ignored=1"}, {"Authorization", "test"}} {
			expect(request("GET", path, lan, lan, "", "", nil, header[0], header[1]), 403, "extension_test_private_only")
		}
	}
	release := request("GET", latest, lan, lan, "", "", nil)
	expect(release, 200, "")
	var meta service.ExtensionTestRelease
	if json.Unmarshal(release.Body.Bytes(), &meta) != nil || meta != *st.Release {
		t.Fatal("public metadata differs from approval")
	}
	expect(read(download+st.Release.OriginalSHA256), 409, "extension_test_changed")
	expect(read(download+digest+"&sha256="+digest), 400, "invalid_request")
	w := read(meta.DownloadURL)
	expect(w, 200, "")
	crx := w.Body.Bytes()
	if w.Header().Get("Content-Type") != "application/x-chrome-extension" || !bytes.HasPrefix(crx, []byte("Cr24")) ||
		fmt.Sprintf("%x", sha256.Sum256(crx)) != digest || int64(len(crx)) != meta.Size {
		t.Fatal("delivered bytes do not match approved CRX")
	}
	if other := read("/api/extensions/test/latest"); other.Code != 404 {
		t.Fatalf("production source leak: HTTP %d", other.Code)
	}
	if state(toggle(false, digest)).Enabled {
		t.Fatal("disable failed")
	}
	expect(read(meta.DownloadURL), 404, "extension_test_unavailable")
	state(toggle(true, digest))
	again := state(upload("signed.crx", crx))
	if again.Enabled || again.Release.Format != "crx" || again.Release.SHA256 != digest {
		t.Fatal("CRX replacement remained enabled or was re-signed")
	}
	if removed := state(manage("DELETE", "")); removed.Release != nil || removed.Enabled {
		t.Fatal("delete failed")
	}
	expect(read(meta.DownloadURL), 404, "extension_test_unavailable")
}
