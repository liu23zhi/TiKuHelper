package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestPrivateClientDeviceAndSwitch(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	_, db := newHostAdmissionRouter(t)
	if err := service.ConfigureSiteHosts([]string{"public.example.test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	r := gin.New()
	r.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(r)
	const owner = 18041
	const key = "tk_synthetic_private_token"
	const device = "9d039588-1768-4a4e-be68-1bbdb645d3e3"
	const payload = `{"deviceId":"` + device + `","clientInstance":"b007e48f-f493-4973-8d94-30d8bb973c53"}`
	const body = `{"device_id":"` + device + `","enabled":true,"changed":false}`
	const admit = "/api/user/device-admission"
	const update = "/api/extension-logs/switch-state"
	const lan = "192.168.100.58:8680"
	const peer = "10.0.0.23:19800"
	const outside = "203.0.113.18:3456"
	seedHostAccount(t, db, owner, key, 2)
	release := requireBuiltInAgreementRelease(t, db)
	_, proof, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExtension}).Enroll()
	if err != nil {
		t.Fatal(err)
	}
	clientMode := service.ClientKindExtension
	call := func(method, host, remote, path, data string, auth bool, want int) {
		t.Helper()
		q := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(data))
		q.RemoteAddr = remote
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Authorization", "Bearer "+key)
		if clientMode != "" {
			q.Header.Set("X-Client-Mode", clientMode)
		}
		if auth {
			q.Header.Set("X-Agreement-Device", proof)
		}
		if strings.HasSuffix(path, "/search/health") || path == "/api/user/device-quota" || path == "/api/agreements/status" || path == "/api/service-status/summary" {
			q.Header.Set("X-Device-Id", device)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code != want {
			t.Fatalf("%s %s expected %d got %d", method, path, want, w.Code)
		}
	}
	call("POST", lan, peer, "/api/agreements/decisions", extensionAcceptance(release), true, 200)
	call("GET", lan, peer, "/api/agreements/status", "", true, 200)
	call("GET", lan, peer, "/api/service-status/summary", "", false, 200)
	call("POST", "public.example.test", peer, admit, payload, true, 403)
	call("POST", lan, outside, admit, payload, true, 403)
	call("POST", lan, peer, update, body, true, 409)
	if used, e := service.CountDevices(db, owner); e != nil || used != 0 {
		t.Fatal("rejected request mutated quota")
	}
	call("POST", lan, peer, admit, payload, true, 200)
	call("POST", lan, outside, update, body, true, 404)
	call("POST", lan, peer, update, body, false, 401)
	call("POST", lan, peer, update, body, true, 204)
	call("GET", lan, peer, "/api/user/device-quota", "", false, 200)
	call("GET", lan, peer, "/api/search/health", "", false, 200)
	call("GET", "127.0.0.1:8060", "127.0.0.1:6050", "/adapter-service/search/health", "", false, 200)
	call("GET", "public.example.test", peer, "/api/search/health", "", false, 403)
	call("GET", lan, outside, "/api/search/health", "", false, 403)
	var rows int64
	if db.Model(&entity.ExtensionSwitchState{}).Count(&rows).Error != nil || rows != 1 {
		t.Fatal("one linked switch snapshot required")
	}
	if used, e := service.CountDevices(db, owner); e != nil || used != 1 {
		t.Fatal("health must not add devices")
	}
	publish := func(scope string) entity.AgreementRelease {
		t.Helper()
		store := service.AgreementStore{DB: db, Scope: scope}
		draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: "v2-local", Summary: "test", Body: "new " + scope})
		if err != nil {
			t.Fatal(err)
		}
		next, err := store.Publish(draft.ID, draft.Revision)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	publish(service.AgreementNativeBrowser)
	call("GET", lan, peer, "/api/search/health", "", false, 200)
	clientMode = ""
	call("GET", lan, peer, "/api/search/health", "", false, 200)
	next := publish(service.ClientKindExtension)
	for _, clientMode = range []string{"", service.ClientKindExtension} {
		call("GET", lan, peer, "/api/search/health", "", false, 403)
		call("GET", lan, peer, "/api/user/device-quota", "", false, 403)
		call("POST", lan, peer, admit, payload, true, 403)
		call("POST", lan, peer, admit, payload, false, 403)
	}
	call("POST", lan, peer, "/api/agreements/decisions", extensionAcceptance(next), true, 200)
	call("POST", lan, peer, admit, payload, true, 200)
	call("GET", lan, peer, "/api/search/health", "", false, 200)
	if used, e := service.CountDevices(db, owner); e != nil || used != 1 {
		t.Fatal("re-signing must keep the same device")
	}
}

func TestPrivateClientScriptReadySameAuthority(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	_, db := newHostAdmissionRouter(t)
	const host = "192.168.100.57:8680"
	const ip = "10.0.0.41"
	if err := service.ConfigureSiteHosts([]string{host, "192.168.100.58", "public.example.test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	r := gin.New()
	r.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(r)
	lease, id := newScriptReadyLeaseAt(t, db, readyOwner, ip, host, service.AgreementTemplate(service.ClientKindExamClient))
	call := func(method, authority, peer, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "http://"+authority+readyPath, strings.NewReader(body))
		req.RemoteAddr = peer + ":4444"
		req.Header.Set("Authorization", "Bearer "+lease.Token)
		req.Header.Set("X-Script-Identity", id)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("script receipt %s host %s got %d want %d", method, authority, w.Code, want)
		}
		if want == http.StatusOK && !strings.Contains(w.Body.String(), readyHash) {
			t.Fatal("wrong release")
		}
	}
	call("GET", "public.example.test", ip, "", 403)
	call("GET", host, "203.0.113.17", "", 403)
	call("GET", "192.168.100.58:8680", ip, "", 401)
	call("GET", host, ip, "", 200)
	call("POST", host, ip, readyBody, 204)
}
