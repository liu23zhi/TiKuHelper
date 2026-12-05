package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

func readUserInfoForScriptEscrowTest(t *testing.T, user, other entity.User) struct {
	ScriptEscrowBalance *string `json:"scriptEscrowBalance"`
	Balance             float64 `json:"balance"`
	GiftBalance         float64 `json:"giftBalance"`
} {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/user/info", Auth, UserInfo)
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/user/info?userId=%d&scope=all", other.ID), nil)
	req.Header.Set("Authorization", "Bearer "+util.GenerateJwtForUser(user.ID, user.Password))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var response struct {
		ScriptEscrowBalance *string `json:"scriptEscrowBalance"`
		Balance             float64 `json:"balance"`
		GiftBalance         float64 `json:"giftBalance"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil {
		t.Fatalf("GET /api/user/info status %d, body %s", rec.Code, rec.Body.String())
	}
	return response
}

func TestUserInfoReportsOnlyCurrentOwnedScriptEscrow(t *testing.T) {
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.AccessToken{}, &entity.ScriptVersion{}, &entity.UserScript{},
		&entity.ScriptAddressReservation{}, &entity.ScriptRunSession{}, &entity.ScriptExchangeToken{},
		&entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "escrow-profile-admin", "admin")
	other := seedControllerUser(t, db, 0, "escrow-profile-other", "user")
	for i, user := range []entity.User{owner, other} {
		if err := db.Model(&user).Updates(map[string]any{
			"balance": 250, "gift_balance": 12.5,
			"phone": fmt.Sprintf("1380000000%d", i), "wechat_id": user.Username,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	version, err := service.UploadScriptVersionWithDB(db, owner, "escrow-profile-fixture", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	create := func(user entity.User, name, mode string) service.ScriptListItem {
		t.Helper()
		item, err := service.CreateUserScriptWithDB(db, user, service.CreateUserScriptInput{
			Name: name, BaseDomain: name + ".example", Scheme: "https", VersionID: version.ID, BillingMode: mode,
		})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	assertBalance := func(user, ignored entity.User, wantHeld string, wantWallet float64) {
		t.Helper()
		got := readUserInfoForScriptEscrowTest(t, user, ignored)
		if got.ScriptEscrowBalance == nil {
			t.Fatalf("scriptEscrowBalance absent, want %q", wantHeld)
		}
		if *got.ScriptEscrowBalance != wantHeld || got.Balance != wantWallet || got.GiftBalance != 12.5 {
			t.Fatalf("got escrow %q, wallet %v, gift %v; want escrow %q, wallet %v, gift 12.5",
				*got.ScriptEscrowBalance, got.Balance, got.GiftBalance, wantHeld, wantWallet)
		}
	}

	create(other, "others-hold", entity.ScriptBillingModeEscrow)
	create(owner, "old-precharge", "")
	assertBalance(owner, other, "0.000000", 240)
	assertBalance(other, owner, "80.000000", 170)

	released := create(owner, "releasing-hold", entity.ScriptBillingModeEscrow)
	remaining := create(owner, "remaining-hold", entity.ScriptBillingModeEscrow)
	assertBalance(owner, other, "160.000000", 80)

	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := service.SettleScriptEscrowMicrosInTx(tx, remaining.ID, owner.ID, "profile-fixture-settlement", 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", remaining.ID).Updates(map[string]any{
		"enabled": false, "escrow_closing_at": time.Now(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	assertBalance(owner, other, "159.999999", 80)
	if err := service.DeleteUserScriptWithDB(db, owner, released.ID); err != nil {
		t.Fatal(err)
	}
	assertBalance(owner, other, "79.999999", 160)
}

func TestUserInfoScriptEscrowKeepsExactAggregate(t *testing.T) {
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.ScriptEscrow{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "large-escrow-profile", "user")
	var balances []entity.ScriptEscrow
	for id := int32(1); id <= 10; id++ {
		balances = append(balances, entity.ScriptEscrow{ScriptID: id, UserID: owner.ID, AvailableMicros: 999_999_999_999_999_999, Revision: 1})
	}
	if err := db.Create(&balances).Error; err != nil {
		t.Fatal(err)
	}
	got := readUserInfoForScriptEscrowTest(t, owner, entity.User{})
	if got.ScriptEscrowBalance == nil {
		t.Fatal("scriptEscrowBalance absent; want exact amount above signed int64 micros")
	}
	if want := "9999999999999.999990"; *got.ScriptEscrowBalance != want {
		t.Fatalf("scriptEscrowBalance = %q; want %q", *got.ScriptEscrowBalance, want)
	}
}

func TestUserInfoSurvivesUnavailableScriptEscrow(t *testing.T) {
	db := newUserControllerTestDB(t)
	owner := seedControllerUser(t, db, 0, "unavailable-escrow-profile", "user")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 23.5, "gift_balance": 2.5}).Error; err != nil {
		t.Fatal(err)
	}
	got := readUserInfoForScriptEscrowTest(t, owner, entity.User{})
	if got.ScriptEscrowBalance != nil || got.Balance != 23.5 || got.GiftBalance != 2.5 {
		t.Fatalf("lookup failure must leave escrow unconfirmed, wallet %v and gift %v still readable", got.Balance, got.GiftBalance)
	}
}
