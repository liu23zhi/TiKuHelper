package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestAgreementRecordFilters(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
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
	if err := db.AutoMigrate(&entity.Log{}); err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 4, 2, 8, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	current := entity.AgreementRelease{DraftID: 1, Revision: 1, Version: "v1", Summary: "fixture", Body: "fixture", PublishedAt: start}
	older := entity.AgreementRelease{DraftID: 2, Revision: 1, Version: "v0", Summary: "fixture", Body: "fixture", PublishedAt: start.AddDate(0, 0, -1)}
	for _, release := range []*entity.AgreementRelease{&current, &older} {
		if err := db.Create(release).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&entity.AgreementHead{}).Where("id = ?", 1).Update("release_id", current.ID).Error; err != nil {
		t.Fatal(err)
	}

	owner := int32(11)
	other := int32(12)
	seed := []struct {
		deviceID string
		userID   *int32
		kind     string
		at       time.Time
		ip       string
	}{
		{"a-below", &owner, "extension", start.Add(-time.Nanosecond), "192.0.2.41"},
		{"b-start", &owner, "extension", start, "192.0.2.41"},
		{"c-middle", &owner, "extension", start.Add(time.Millisecond), "2001:db8::41"},
		{"d-end", &owner, "extension", end, "192.0.2.41"},
		{"e-other", &other, "extension", start, "192.0.2.41"},
		{"f-unconfirmed", nil, "unknown", time.Time{}, ""},
	}
	for _, item := range seed {
		d := entity.AgreementDevice{ID: item.deviceID, SecretHash: item.deviceID, UserID: item.userID, ClientKind: item.kind}
		if err := db.Create(&d).Error; err != nil {
			t.Fatal(err)
		}
		if !item.at.IsZero() {
			c := entity.AgreementConsent{ReleaseID: current.ID, DeviceID: item.deviceID, UserID: item.userID, Version: current.Version, ClientKind: item.kind, AcceptedAt: item.at, IP: item.ip}
			if err := db.Create(&c).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Create(&entity.AgreementConsent{ReleaseID: older.ID, DeviceID: "a-below", UserID: &owner, Version: older.Version, ClientKind: "extension", AcceptedAt: start, IP: "192.0.2.41"}).Error; err != nil {
		t.Fatal(err)
	}
	var before []entity.AgreementConsent
	if err := db.Order("id").Find(&before).Error; err != nil {
		t.Fatal(err)
	}

	previousDB := agreementDB
	agreementDB = func() *gorm.DB { return db }
	t.Cleanup(func() { agreementDB = previousDB })
	r := gin.New()
	role := "admin"
	r.Use(func(c *gin.Context) { c.Set("user", &entity.User{ID: 9, Username: "fixture", Role: role}); c.Next() })
	r.GET("/api/admin/agreements/records", AgreementAuditRecords)
	call := func(query string) *httptest.ResponseRecorder {
		q := httptest.NewRequest(http.MethodGet, "https://fixture.invalid/api/admin/agreements/records?"+query, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		return w
	}

	var successful int64
	fromUTC := url.QueryEscape(start.Format(time.RFC3339Nano))
	toUTC := url.QueryEscape(end.Format(time.RFC3339Nano))
	fromOffset := url.QueryEscape(start.In(time.FixedZone("fixture", 8*3600)).Format(time.RFC3339Nano))
	for _, tc := range []struct {
		name, query string
		deviceIDs   []string
	}{
		{"omit preserves existing list", "", []string{"a-below", "b-start", "c-middle", "d-end", "e-other", "f-unconfirmed"}},
		{"half open interval and offset", "accepted_from=" + fromOffset + "&accepted_to=" + toUTC, []string{"b-start", "c-middle", "e-other"}},
		{"lower bound only", "accepted_from=" + toUTC, []string{"d-end"}},
		{"upper bound only", "accepted_to=" + fromUTC, []string{"a-below"}},
		{"millisecond boundary", "accepted_to=" + url.QueryEscape(start.Add(time.Millisecond).Format(time.RFC3339Nano)), []string{"a-below", "b-start", "e-other"}},
		{"mapped IPv4 and existing filters", "ip=" + url.QueryEscape("::ffff:192.0.2.41") + "&accepted_from=" + fromUTC + "&accepted_to=" + toUTC + "&clientKind=extension&userId=11&accepted=true", []string{"b-start"}},
		{"expanded IPv6 and device", "ip=" + url.QueryEscape("2001:0DB8:0:0:0:0:0:41") + "&deviceId=c-middle", []string{"c-middle"}},
		{"IP and unaccepted cannot match", "ip=192.0.2.41&accepted=false", []string{}},
		{"exact unmatched IP", "ip=192.0.2.4", []string{}},
		{"explicit older version", "ip=192.0.2.41&accepted_from=" + fromUTC + "&version=v0", []string{"a-below"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := call(tc.query)
			if w.Code != 200 {
				t.Fatalf("GET %q returned %d: %s", tc.query, w.Code, w.Body)
			}
			var rows []service.AgreementRecord
			if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
				t.Fatal(err)
			}
			if rows == nil {
				t.Fatal("empty records must be a JSON array")
			}
			got := make([]string, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.DeviceID)
			}
			if !reflect.DeepEqual(got, tc.deviceIDs) {
				t.Fatalf("devices %v; want %v", got, tc.deviceIDs)
			}
			successful++
		})
	}

	for _, query := range []string{
		"accepted_from=broken", "accepted_to=", "accepted_to=2026-04-02T08%3A00%3A00",
		"accepted_from=2026-04-02T8%3A00%3A00Z", "accepted_from=2026-04-02T08%3A00%3A00%2B24%3A00",
		"accepted_from=2026-04-02T08%3A00%3A00%2B00%3A60", "accepted_from=2026-04-02T08%3A00%3A00%2c5Z",
		"accepted_from=" + toUTC + "&accepted_to=" + fromUTC, "accepted_from=" + fromUTC + "&accepted_to=" + fromUTC,
		"accepted_from=" + fromUTC + "&accepted_from=" + toUTC,
		"ip=", "ip=%ZZ", "ip=192.0.2.41&ip=192.0.2.42", "ip=192.0.2.0%2F24", "ip=" + url.QueryEscape("fe80::1%eth0"),
		"ip=" + url.QueryEscape("[2001:db8::41]:443"), "ip=fixture.invalid",
	} {
		t.Run("reject "+query, func(t *testing.T) {
			w := call(query)
			if w.Code != 400 || w.Body.String() != `{"code":"invalid_request","operation":"records"}` {
				t.Fatalf("invalid nonempty filter returned %d: %s", w.Code, w.Body)
			}
		})
	}
	role = "user"
	if w := call("ip=192.0.2.41"); w.Code != 403 {
		t.Fatalf("nonadmin filtered records returned %d: %s", w.Code, w.Body)
	}
	var audits int64
	if err := db.Model(&entity.Log{}).Where("module = ? AND user_id = ?", "agreement", 9).Count(&audits).Error; err != nil {
		t.Fatal(err)
	}
	if audits != successful {
		t.Fatalf("%d audits, want %d successful admin reads", audits, successful)
	}
	var after []entity.AgreementConsent
	if err := db.Order("id").Find(&after).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("GET changed agreement consents")
	}
}
