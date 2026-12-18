package registry

import (
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"path/filepath"
	"testing"
	"time"
)

func TestSystemManagedSigningKeyLifecycle(t *testing.T) {
	d, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "keys.db")), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	if e = d.AutoMigrate(&entity.SystemSetting{}); e != nil {
		t.Fatal(e)
	}
	old := "synthetic-legacy-key-for-upgrade-tests-only"
	t.Setenv("JWT_SECRET", old)
	if e = saveSigningKey(d, JWTSecretSettingKey, old); e != nil {
		t.Fatal(e)
	}
	util.ConfigureJWT(old)
	oldToken := util.GenerateJwt(1)
	now := time.Now()
	util.ConfigureBrowserKeys(old, old, "", now)
	cookie, _ := util.NewWebAgreementBrowserCookie(now)
	if e = InitializeSigningKeys(d); e != nil {
		t.Fatal(e)
	}
	if _, e := util.ParseJwtWithClaims(oldToken); e == nil {
		t.Fatal("old login accepted")
	}
	if digest, _ := util.WebAgreementBrowserProof(cookie, now.Add(time.Second)); digest == "" {
		t.Fatal("lost consent cookie")
	}
	current, _ := readSigningSetting(d, JWTSecretSettingKey)
	activation, _ := readSigningSetting(d, ActivationSigningKey)
	if current == old || activation == current || !generatedKeyOK(current) || !generatedKeyOK(activation) {
		t.Fatal("no independent keys")
	}
	token := util.GenerateJwt(1)
	if e = InitializeSigningKeys(d); e != nil {
		t.Fatal(e)
	}
	if _, e := util.ParseJwtWithClaims(token); e != nil {
		t.Fatal("restart rotated key")
	}
	if e = RotateJWT(d); e != nil {
		t.Fatal(e)
	}
	if _, e := util.ParseJwtWithClaims(token); e == nil {
		t.Fatal("token survived rotation")
	}
	if next, _ := readSigningSetting(d, ActivationSigningKey); next != activation {
		t.Error("receipt key changed")
	}
	if e := saveSigningKey(d, JWTSecretSettingKey, "corrupted"); e != nil {
		t.Fatal(e)
	}
	if InitializeSigningKeys(d) == nil {
		t.Error("silent reinitialization")
	}
}
