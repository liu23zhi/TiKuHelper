package registry

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestSQLiteAgreementBindingUpgrade(t *testing.T) {
	checkAgreementBindingUpgrade(t, newAgreementBootstrapTestDB(t))
}

func TestMariaDBAgreementBindingUpgrade(t *testing.T) {
	db := mysqlTestFreshDB(t)
	mustAutoMigrate(t, db, &entity.SystemSetting{})
	checkAgreementBindingUpgrade(t, db)
}

func checkAgreementBindingUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	mustAutoMigrate(t, db, &entity.User{}, &entity.UserBan{}, &entity.AccessToken{}, &entity.AccountDeviceBinding{}, &entity.UserDeviceBlock{})
	const scope = service.AgreementNativeBrowser
	const key = "tk_test_binding_upgrade"
	const business = "Owned-Case-Sensitive"
	owner := int32(471)
	create := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	create(&entity.User{ID: owner, Username: "owned-migration", Status: "enabled", Role: "user"})
	token := entity.AccessToken{UserID: owner, TokenHash: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Status: "enabled"}
	create(&token)
	binding := entity.AccountDeviceBinding{UserID: owner, DeviceID: business, OwnerKind: entity.DeviceBindingOwnerKindToken,
		TokenID: token.ID, D04Generation: 7}
	create(&binding)
	store := service.AgreementStore{DB: db, Scope: scope}
	doc, err := store.Current()
	if err != nil {
		t.Fatal(err)
	}
	inst, proof, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	cred := service.AgreementCredentials{Secret: proof, IP: "192.0.2.8"}
	epoch := int64(0)
	if _, err := store.ApplyDecision(cred, service.AgreementDecisionInput{Version: doc.Version, ContentHash: service.AgreementContentHash(doc.Body),
		Epoch: &epoch, Action: "accept", RequestID: "9d0ae340-e97c-49d6-8a35-c0cf2d37521f"}); err != nil {
		t.Fatal(err)
	}
	cred.Authorization, cred.BusinessDevice = "Bearer "+key, business
	if _, err := store.DecisionStatus(cred); err != nil {
		t.Fatal(err)
	}
	// Model a populated schema from before the display-only association.
	for _, field := range []string{"account_binding_id", "binding_generation"} {
		if err := db.Exec("ALTER TABLE agreement_uses DROP COLUMN " + field).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := EnsureAgreementSchema(db); err != nil {
			t.Fatal(err)
		}
		if err := EnsureDefaultAgreementRelease(db); err != nil {
			t.Fatal(err)
		}
	}
	if db.Dialector.Name() == "mysql" {
		for table, collation := range map[string]string{"agreement_devices": "utf8mb4_bin", "agreement_uses": "utf8mb4_general_ci",
			"agreement_decisions": "utf8mb4_unicode_ci", "agreement_consents": "utf8mb4_general_ci"} {
			if err := db.Exec("ALTER TABLE " + table + " CONVERT TO CHARACTER SET utf8mb4 COLLATE " + collation).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if ok, err := service.ClientAgreementCurrent(db, scope, owner, business); err != nil || !ok {
		t.Fatalf("existing permission changed: %v %v", ok, err)
	}
	// A previous implementation may have filled in a previously anonymous
	// receipt at a later signature. The original decision was anonymous.
	if err := db.Model(&entity.AgreementConsent{}).Where("device_id = ?", inst.ID).Update("user_id", owner).Error; err != nil {
		t.Fatal(err)
	}
	check := func(linked bool) {
		t.Helper()
		for _, filter := range []service.AgreementFilter{{Limit: 1}, {Limit: 1, UserID: &owner}, {Limit: 1, Unbound: true}} {
			rows, err := store.Records(filter)
			matches := filter.UserID == nil && !filter.Unbound || filter.Unbound != linked
			if err != nil || (len(rows) == 1) != matches {
				t.Fatalf("linked %t, filter %+v: %+v %v", linked, filter, rows, err)
			}
			if matches && (rows[0].UserID != nil || rows[0].DeviceID != inst.ID ||
				linked != reflect.DeepEqual(rows[0].BoundUserIDs, []int32{owner})) {
				t.Fatalf("incorrect signer or binding: %+v", rows)
			}
		}
	}
	check(false)
	cred.BusinessDevice = "owned-case-sensitive"
	if _, err := store.DecisionStatus(cred); err != nil {
		t.Fatal(err)
	}
	check(false)
	cred.BusinessDevice = business
	if _, err := store.DecisionStatus(cred); err != nil {
		t.Fatal(err)
	}
	check(true)
}
