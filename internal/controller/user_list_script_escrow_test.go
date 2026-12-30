package controller

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func readUserListBalances(t *testing.T, admin entity.User, query string) userListPayload {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, recorder := newUserListTestContext(&admin, query)
	UserList(ctx)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET /api/user?%s: HTTP %d %s", query, recorder.Code, recorder.Body.String())
	}
	return decodeUserListResponse(t, recorder)
}

func TestUserListReportsExactEscrowForPageOwners(t *testing.T) {
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}, &entity.ScriptEscrow{}); err != nil {
		t.Fatal(err)
	}
	admin := seedControllerUser(t, db, 0, "balance-list-admin", "admin")
	withEscrow := seedControllerUser(t, db, 0, "balance-list-owner", "user")
	withoutEscrow := seedControllerUser(t, db, 0, "balance-list-without", "user")
	offPage := seedControllerUser(t, db, 0, "balance-list-off-page", "user")
	if err := db.Model(&withEscrow).Updates(map[string]any{"balance": -1.25, "gift_balance": 2.5}).Error; err != nil {
		t.Fatal(err)
	}
	var escrows []entity.ScriptEscrow
	for id := int32(1); id <= 10; id++ {
		escrows = append(escrows, entity.ScriptEscrow{ScriptID: id, UserID: withEscrow.ID, AvailableMicros: 999_999_999_999_999_999, Revision: 1})
	}
	escrows = append(escrows, entity.ScriptEscrow{ScriptID: 11, UserID: offPage.ID, AvailableMicros: 4_000_001, Revision: 1})
	if err := db.Create(&escrows).Error; err != nil {
		t.Fatal(err)
	}
	payload := readUserListBalances(t, admin, "role=user&page=1&pageSize=2")
	if payload.Total != 3 || payload.Page != 1 || payload.PageSize != 2 || len(payload.Data) != 2 {
		t.Fatalf("pagination changed: %+v", payload)
	}
	first, second := payload.Data[0], payload.Data[1]
	if first["id"] != float64(withEscrow.ID) || first["balance"] != -1.25 || first["giftBalance"] != 2.5 || first["scriptEscrowBalance"] != "9999999999999.999990" {
		t.Fatalf("expected the owner's exact escrow above signed int64 micros, preserving wallet buckets: %+v", first)
	}
	if second["id"] != float64(withoutEscrow.ID) || second["scriptEscrowBalance"] != "0.000000" {
		t.Fatalf("expected confirmed zero for the page user without escrow: %+v", second)
	}
	secondPage := readUserListBalances(t, admin, "role=user&page=2&pageSize=2")
	if len(secondPage.Data) != 1 || secondPage.Data[0]["id"] != float64(offPage.ID) || secondPage.Data[0]["scriptEscrowBalance"] != "4.000001" {
		t.Fatalf("expected page 2 to get only its own escrow: %+v", secondPage)
	}
}

func TestUserListKeepsWalletBalancesWhenEscrowIsUnavailable(t *testing.T) {
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	admin := seedControllerUser(t, db, 0, "balance-unavailable-admin", "admin")
	target := seedControllerUser(t, db, 0, "balance-unavailable-target", "user")
	if err := db.Model(&target).Updates(map[string]any{"balance": 23.5, "gift_balance": 2.5}).Error; err != nil {
		t.Fatal(err)
	}
	payload := readUserListBalances(t, admin, "role=user")
	if len(payload.Data) != 1 || payload.Data[0]["balance"] != 23.5 || payload.Data[0]["giftBalance"] != 2.5 {
		t.Fatalf("wallet values should remain readable if the escrow table is absent: %+v", payload)
	}
	if _, exists := payload.Data[0]["scriptEscrowBalance"]; exists {
		t.Fatalf("unavailable escrow must not be represented as zero: %+v", payload.Data[0])
	}
}

func TestPostgresUserListFallback(t *testing.T) {
	withPostgresController(t, func(t *testing.T, db *gorm.DB, _ *url.URL) {
		admin := entity.User{ID: 1, Role: "admin"}
		user := seedControllerUser(t, db, 0, "pg-list-owner", "user")
		if err := db.Model(&user).Updates(map[string]any{"balance": 23.5, "gift_balance": 2.5}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&entity.ScriptEscrow{ScriptID: 1, UserID: user.ID, AvailableMicros: 1234567, Revision: 1}).Error; err != nil {
			t.Fatal(err)
		}
		read := func(status string) map[string]any {
			t.Helper()
			page := readUserListBalances(t, admin, "role=user&keyword=PG-list&status="+status)
			if page.Total != 1 || len(page.Data) != 1 {
				t.Fatalf("expected exactly one %s account, got %d", status, page.Total)
			}
			row := page.Data[0]
			if row["status"] != status || row["balance"] != 23.5 || row["giftBalance"] != 2.5 {
				t.Fatal("user status or wallet balances changed")
			}
			return row
		}
		if read("enabled")["scriptEscrowBalance"] != "1.234567" {
			t.Fatal("expected the available escrow amount")
		}
		if err := db.Exec("ALTER TABLE script_escrows RENAME TO unavailable_escrows").Error; err != nil {
			t.Fatal(err)
		}
		if _, ok := read("enabled")["scriptEscrowBalance"]; ok {
			t.Fatal("unavailable escrow must be omitted")
		}
		if err := db.Model(&user).Update("status", "banned").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("ALTER TABLE user_bans RENAME TO unavailable_bans").Error; err != nil {
			t.Fatal(err)
		}
		if read("banned")["banned"] != true {
			t.Fatal("legacy account ban was lost")
		}
		// A malformed ban table must fail the read, never look like an absent one.
		if err := db.Exec("CREATE TABLE user_bans (user_id integer)").Error; err != nil {
			t.Fatal(err)
		}
		ctx, response := newUserListTestContext(&admin, "role=user")
		UserList(ctx)
		if response.Code == http.StatusOK {
			t.Fatal("unreadable ban state was accepted")
		}
	})
}

func TestUserListDoesNotPresentInvalidEscrowAsConfirmed(t *testing.T) {
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}, &entity.ScriptEscrow{}); err != nil {
		t.Fatal(err)
	}
	admin := seedControllerUser(t, db, 0, "balance-invalid-admin", "admin")
	invalid := seedControllerUser(t, db, 0, "balance-invalid-owner", "user")
	other := seedControllerUser(t, db, 0, "balance-valid-owner", "user")
	if err := db.Create(&[]entity.ScriptEscrow{
		{ScriptID: 1, UserID: invalid.ID, AvailableMicros: -1, Revision: 1},
		{ScriptID: 2, UserID: invalid.ID, AvailableMicros: 3_000_000, Revision: 1},
		{ScriptID: 3, UserID: other.ID, AvailableMicros: 8_000_000, Revision: 1},
	}).Error; err != nil {
		t.Fatal(err)
	}
	payload := readUserListBalances(t, admin, "role=user")
	if len(payload.Data) != 2 || payload.Data[1]["id"] != float64(other.ID) || payload.Data[1]["scriptEscrowBalance"] != "8.000000" {
		t.Fatalf("unrelated owners should retain their confirmed escrow: %+v", payload)
	}
	if _, exists := payload.Data[0]["scriptEscrowBalance"]; exists {
		t.Fatalf("invalid escrow must not be returned as a confirmed amount: %+v", payload.Data[0])
	}
}

func TestUserListEscrowSharesWalletSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "balances.db")
	open := func() *gorm.DB {
		t.Helper()
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		return db
	}
	writer, reader := open(), open()
	if err := writer.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
		t.Fatal(err)
	}
	if err := writer.AutoMigrate(&entity.User{}, &entity.UserBan{}, &entity.ScriptEscrow{}); err != nil {
		t.Fatal(err)
	}
	admin := entity.User{ID: 1, Username: "balance-snapshot-admin", Role: "admin"}
	target := entity.User{ID: 2, Username: "balance-snapshot-target", Role: "user", Balance: 10}
	if err := writer.Create(&target).Error; err != nil {
		t.Fatal(err)
	}
	if err := writer.Create(&entity.ScriptEscrow{ScriptID: 1, UserID: target.ID, AvailableMicros: 5_000_000, Revision: 1}).Error; err != nil {
		t.Fatal(err)
	}
	dao.SetDefault(reader)
	transferred := false
	if err := reader.Callback().Query().After("gorm:query").Register("test:transfer-after-user-page", func(tx *gorm.DB) {
		if transferred || !strings.Contains(tx.Statement.SQL.String(), " AS effective_banned") {
			return
		}
		if err := writer.Transaction(func(funds *gorm.DB) error {
			if err := funds.Model(&target).Update("balance", 8).Error; err != nil {
				return err
			}
			return funds.Model(&entity.ScriptEscrow{}).Where("script_id = ?", 1).Update("available_micros", 7_000_000).Error
		}); err != nil {
			t.Errorf("fixture transfer after wallet read: %v", err)
			return
		}
		transferred = true
	}); err != nil {
		t.Fatal(err)
	}
	before := readUserListBalances(t, admin, "role=user")
	if !transferred || len(before.Data) != 1 || before.Data[0]["balance"] != float64(10) || before.Data[0]["scriptEscrowBalance"] != "5.000000" {
		t.Fatalf("current page must not mix pre-transfer wallet and post-transfer escrow: transferred=%v %+v", transferred, before)
	}
	after := readUserListBalances(t, admin, "role=user")
	if len(after.Data) != 1 || after.Data[0]["balance"] != float64(8) || after.Data[0]["scriptEscrowBalance"] != "7.000000" {
		t.Fatalf("next request should see both post-transfer buckets: %+v", after)
	}
}
