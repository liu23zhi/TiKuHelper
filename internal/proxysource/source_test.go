package proxysource

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestLoadProxyPolicy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	if _, err := Load(db); err == nil || errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("missing schema should fail as DB error, not ErrInvalidPolicy: %v", err)
	}
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if values, err := Load(db); err != nil || values == nil || len(values) > 0 {
		t.Fatal(values, err)
	}
	row := entity.SystemSetting{Key: SettingKey}
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"[]", []string{}},
		{`["192.0.2.0-192.0.2.3","fd12::1","fd12::1"]`, []string{"192.0.2.0/30", "fd12::1"}},
		{`["192.0.2.44","not-ip"]`, nil},
		{"null", nil},
		{"", nil},
		{`["0.0.0.0/0"]`, nil},
	} {
		row.Value = tc.raw
		if err := db.Save(&row).Error; err != nil {
			t.Fatal(err)
		}
		got, err := Load(db)
		if (err == nil) != (tc.want != nil) || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("raw %q got %v %v", tc.raw, got, err)
		}
		if tc.want == nil && !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("raw %q error %v does not wrap ErrInvalidPolicy", tc.raw, err)
		}
	}
}

func TestStatusTracksBothListeners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.status")
	desired := []string{"2001:db8::/48"}
	s := state{gateway: true, digest: digest(desired)}
	for _, tc := range []struct {
		policy []string
		bad    bool
		want   string
	}{
		{nil, false, "saved"}, {desired, true, "failed"}, {desired, false, "active"},
	} {
		if err := ReportGateway(path, tc.policy, tc.bad); err != nil {
			t.Fatal(err)
		}
		if got := s.status(desired, path); got != tc.want {
			t.Fatalf("got %s want %s", got, tc.want)
		}
	}
}
