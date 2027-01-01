package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// Exercise both real orders: native verifies the installation before admission,
// whereas the extension can present the installation on its admission request.
func TestAgreementAnonymousSignatureThenVerifiedDeviceAccounts(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	admin := entity.User{ID: 1941, Username: "receipt-fixture", Status: "enabled", Role: "admin", Password: "fixture"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	jwt := util.GenerateJwtForUser(admin.ID, admin.Password)
	signWebUIForTest(t, r, admin.ID, jwt)
	const first, other = 1942, 1943
	const key = "tk_fixture_receipt_link"
	const otherKey = "tk_fixture_secondary_link"
	const alternateKey = "tk_fixture_same_account_alternate"
	seedHostAccount(t, db, first, key, 8)
	seedHostAccount(t, db, other, otherKey, 8)
	seedHostToken(t, db, first, alternateKey, 0)
	for _, scope := range []string{service.AgreementNativeBrowser, service.ClientKindExtension} {
		t.Run(scope, func(t *testing.T) {
			store := service.AgreementStore{DB: db, Scope: scope}
			release := requireBuiltInAgreementRelease(t, db, scope)
			device, proof, err := store.Enroll()
			if err != nil {
				t.Fatal(err)
			}
			business := "business-" + scope
			call := func(method, path, auth, secret, id, payload string, want int) {
				t.Helper()
				req := httptest.NewRequest(method, "https://127.0.0.1"+path, strings.NewReader(payload))
				req.Header.Set("X-Client-Mode", scope)
				req.Header.Set("Content-Type", "application/json")
				if secret != "" {
					req.Header.Set("X-Agreement-Device", secret)
				}
				if auth != "" {
					req.Header.Set("Authorization", "Bearer "+auth)
				}
				if id != "" {
					req.Header.Set("X-Device-Id", id)
				}
				out := httptest.NewRecorder()
				r.ServeHTTP(out, req)
				if out.Code != want {
					t.Fatalf("%s %s got %d want %d", method, path, out.Code, want)
				}
			}
			list := func(query string) []service.AgreementRecord {
				t.Helper()
				path := "/api/admin/agreements/records?scope=" + scope + "&limit=26&offset=0" + query
				w := webAccountRequest(t, r, jwt, http.MethodGet, path, nil, http.StatusOK)
				for _, value := range []string{proof, business, key, otherKey, "account_binding_id", "bindingGeneration"} {
					if strings.Contains(w.Body.String(), value) {
						t.Fatal("the administrator list must not expose proofs or business identifiers")
					}
				}
				var rows []service.AgreementRecord
				if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
					t.Fatal(err)
				}
				return rows
			}
			check := func(accepted bool, owners ...int32) {
				t.Helper()
				rows := list("")
				if len(rows) != 1 || rows[0].DeviceID != device.ID || rows[0].ClientKind != scope || rows[0].UserID != nil ||
					rows[0].Accepted != accepted || rows[0].AcceptedAt == nil || !reflect.DeepEqual(rows[0].BoundUserIDs, owners) {
					t.Fatalf("wrong anonymous signer or current users, want %v: %+v", owners, rows)
				}
				if got := list("&userId=unbound"); (len(got) == 1) != (len(owners) == 0) {
					t.Fatalf("wrong unbound filter: %v", got)
				}
				for _, id := range []int32{first, other} {
					matches := false
					for _, uid := range owners {
						matches = matches || id == uid
					}
					if got := list(fmt.Sprintf("&userId=%d", id)); (len(got) == 1) != matches {
						t.Fatalf("wrong filter for %d: %v", id, got)
					}
				}
			}
			const decisions = "/api/agreements/decisions"
			const admission = "/api/user/device-admission"
			call("POST", decisions, "", proof, "", extensionAcceptance(release), 200)
			check(true)
			verify := func(auth, id string) {
				t.Helper()
				call("GET", decisions, auth, proof, id, "", 200)
			}
			admit := func(auth, id string) {
				t.Helper()
				secret := proof
				if scope == service.AgreementNativeBrowser {
					verify(auth, id)
					secret = ""
				}
				call("POST", admission, auth, secret, "", fmt.Sprintf("{\"deviceId\":%q,\"clientInstance\":\"receipt-link\"}", id), 200)
			}
			verify(key, business)
			check(true) // A token and a claimed ID do not establish a binding.
			admit(key, business)
			check(true, first)
			// Public extension 7.0.1 sends the current bearer, private proof
			// and business ID on GET status, including after a key change.
			call("GET", "/api/agreements/status", alternateKey, proof, business, "", 200)
			check(true, first) // A read with another token cannot erase a proven binding on the same account.
			if scope == service.ClientKindExtension {
				// A separate registration path can change the binding's token.
				// A switch back by itself must not recover the first proof.
				for _, token := range []string{alternateKey, key} {
					actor, err := service.ResolveDeviceHostAccessToken(db, "Bearer "+token)
					if err != nil {
						t.Fatal(err)
					}
					if _, result, err := service.AdmitDeviceHost(db, actor, business, "receipt-link", "192.0.2.6"); err != nil || !result.Allowed {
						t.Fatalf("credential change: %+v %v", result, err)
					}
					check(true)
				}
				admit(alternateKey, business)
				check(true, first) // Admission with the public extension's proof refreshes the binding lifetime.
				admit(key, business)
				check(true, first)
			}
			verify(otherKey, business)
			check(true, first) // There is no such binding on the second account.
			call("GET", decisions, "", proof, "", "", 200)
			var saved entity.AgreementConsent
			if err := db.Where("device_id = ? AND release_id = ?", device.ID, release.ID).Take(&saved).Error; err != nil || saved.UserID != nil {
				t.Fatal("a later token rewrote the initial signature", err)
			}

			// A database upgraded with only the old opaque use digest gets
			// the association on its next verified GET, without re-admission.
			if err := db.Model(&entity.AgreementUse{}).Where("device_id = ?", device.ID).Update("account_binding_id", 0).Error; err != nil {
				t.Fatal(err)
			}
			check(true)
			if allowed, err := service.ClientAgreementCurrent(db, scope, first, business); err != nil || !allowed {
				t.Fatal("the display association changed authorization", err)
			}
			verify(key, business)
			check(true, first)
			admit(otherKey, business+"-second")
			check(true, first, other)
			if changed, err := service.RevokeDeviceBinding(db, first, business, entity.DeviceBindingRevokeReasonUserRemoved); err != nil || !changed {
				t.Fatal("unbind failed", err)
			}
			check(true, other)
			auth, err := service.ResolveDeviceHostAccessToken(db, "Bearer "+key)
			if err != nil {
				t.Fatal(err)
			}
			// A new lifetime of the same binding row cannot revive its old
			// consent association until the installation proves itself again.
			if _, d, err := service.AdmitDeviceHost(db, auth, business, "fixture-restart", "192.0.2.4"); err != nil || !d.Allowed {
				t.Fatalf("rebind: %+v %v", d, err)
			}
			check(true, other)
			verify(key, business)
			check(true, first, other)
			epoch := int64(1)
			_, err = store.ApplyDecision(service.AgreementCredentials{Secret: proof, IP: "192.0.2.7"}, service.AgreementDecisionInput{
				Version: release.Version, ContentHash: service.AgreementContentHash(release.Body), Epoch: &epoch,
				Action: "withdraw", RequestID: "955238ef-3ad8-4384-8b9c-2260538e3182",
			})
			if err != nil {
				t.Fatal(err)
			}
			check(false)
		})
	}
}

// A signed-in installation can already own an admitted device at the time
// it signs a new notice. The receipt must remain accurate even if the HTTP
// acknowledgement is lost and the extension never sends its follow-up GET.
func TestPublicExtensionFirstSignerAndCurrentBinding(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	const uid = 1953
	const key = "tk_fixture_named_extension_owner"
	const alternate = "tk_fixture_named_extension_alternate"
	const business = "verified-business-device"
	tokenID := seedHostAccount(t, db, uid, key, 8)
	seedHostToken(t, db, uid, alternate, 0)
	store := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	release := requireBuiltInAgreementRelease(t, db, store.Scope)
	actor, err := service.ResolveDeviceHostAccessToken(db, "Bearer "+key)
	if err != nil {
		t.Fatal(err)
	}
	if _, result, err := service.AdmitDeviceHost(db, actor, business, "verified-instance", "192.0.2.6"); err != nil || !result.Allowed {
		t.Fatalf("pre-existing admission: %+v %v", result, err)
	}
	for _, businessID := range []string{business, "not-an-admitted-device"} {
		device, proof, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		call := func(method, path, bearer, payload string) {
			t.Helper()
			req := httptest.NewRequest(method, "https://127.0.0.1/api/agreements/"+path, strings.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Client-Mode", store.Scope)
			req.Header.Set("X-Device-Id", businessID)
			req.Header.Set("X-Agreement-Device", proof)
			req.Header.Set("Authorization", "Bearer "+bearer)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("%s %s returned status %d", method, path, w.Code)
			}
		}
		check := func(bound bool) {
			t.Helper()
			rows, err := store.Records(service.AgreementFilter{DeviceID: device.ID, Limit: 1})
			if err != nil || len(rows) != 1 || rows[0].UserID == nil || *rows[0].UserID != uid || !rows[0].Accepted {
				t.Fatalf("lost first signer: %v %v", rows, err)
			}
			if (bound && !reflect.DeepEqual(rows[0].BoundUserIDs, []int32{uid})) || (!bound && len(rows[0].BoundUserIDs) != 0) {
				t.Fatalf("unexpected current user, want bound=%t: %v", bound, rows[0].BoundUserIDs)
			}
		}
		call("POST", "decisions", key, extensionAcceptance(release))
		check(businessID == business)
		call("GET", "status", alternate, "")
		check(businessID == business)
		if businessID == business {
			if err := db.Delete(&entity.AccessToken{}, tokenID).Error; err != nil {
				t.Fatal(err)
			}
			check(false)
			keyRecord := seedHostToken(t, db, uid, key, 0)
			if keyRecord == tokenID {
				t.Fatal("fixture must allocate a distinct token after deletion")
			}
		}
	}
}
