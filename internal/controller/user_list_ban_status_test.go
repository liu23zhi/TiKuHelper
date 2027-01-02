package controller

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestUserListUsesEffectiveBanForRowsFiltersAndPagination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	admin := &entity.User{ID: 900, Username: "list-ban-admin", Role: "admin", Status: "enabled"}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	expired, active := now.Add(-time.Hour), now.Add(time.Hour)
	users := []struct {
		base, want     string
		banned, hasRow bool
		expires        *time.Time
	}{
		{"enabled", "banned", true, true, nil},
		{"banned", "enabled", false, true, &expired},
		{"banned", "banned", true, false, nil},
		{"disabled", "disabled", true, true, &active},
		{"closure_pending", "closure_pending", true, true, &active},
		{"enabled", "enabled", false, false, nil},
	}
	for i, tc := range users {
		u := entity.User{ID: int32(901 + i), Username: fmt.Sprintf("effective-ban-%d", i), Role: "user", Status: tc.base}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		if tc.hasRow {
			if err := db.Create(&entity.UserBan{UserID: u.ID, Reason: "测试", BannedAt: expired, ExpiresAt: tc.expires}).Error; err != nil {
				t.Fatal(err)
			}
		}
		got, err := service.IsBannedAt(db, u.ID, now)
		if err != nil || got != tc.banned {
			t.Fatalf("fixture admission for %d: banned=%v err=%v, want banned=%v", u.ID, got, err, tc.banned)
		}
	}
	readPage := func(query string) userListPayload {
		t.Helper()
		ctx, recorder := newUserListTestContext(admin, "keyword=effective-ban&role=user"+query)
		UserList(ctx)
		if recorder.Code != http.StatusOK {
			t.Fatalf("query %q: status=%d body=%s", query, recorder.Code, recorder.Body.String())
		}
		return decodeUserListResponse(t, recorder)
	}
	list := readPage("")
	if list.Total != int64(len(users)) || len(list.Data) != len(users) {
		t.Fatalf("full list: %+v", list)
	}
	for i, tc := range users {
		row := list.Data[i]
		if row["status"] != tc.want || row["banned"] != tc.banned {
			t.Errorf("list row %d has status=%v banned=%v, want status=%s banned=%v", 901+i, row["status"], row["banned"], tc.want, tc.banned)
		}
		if base := bannedUserStatus(t, db, int32(901+i)); base != tc.base {
			t.Errorf("list changed persisted status %d to %q (was %q)", 901+i, base, tc.base)
		}
	}
	for _, tc := range []struct {
		query string
		total int64
		ids   []float64
	}{
		{"&status=banned&pageSize=2&page=1", 4, []float64{901, 903}},
		{"&status=banned&pageSize=2&page=2", 4, []float64{904, 905}},
		{"&status=banned&pageSize=2&page=3", 4, nil},
		{"&status=enabled", 2, []float64{902, 906}},
		{"&status=disabled", 1, []float64{904}},
		{"&status=closure_pending", 1, []float64{905}},
	} {
		page := readPage(tc.query)
		if page.Total != tc.total || len(page.Data) != len(tc.ids) {
			t.Errorf("query %q: total=%d rows=%+v, want total=%d ids=%v", tc.query, page.Total, page.Data, tc.total, tc.ids)
			continue
		}
		for i, id := range tc.ids {
			if page.Data[i]["id"] != id {
				t.Errorf("query %q page row %d: id=%v, want %v", tc.query, i, page.Data[i]["id"], id)
			}
		}
	}
}

func TestAdminProfileUpdateWithoutStatusPreservesAccountRestriction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newArchiveClosureTestDB(t)
	admin := seedArchiveAdmin(t, db, 930, "profile-editor")
	for i, tc := range []struct {
		status      string
		statusInput string
	}{
		{"banned", ""},
		{"disabled", `,"status":""`},
		{"closure_pending", `,"status":"   "`},
		{"banned", `,"status":"unsupported-status"`},
	} {
		id := int32(931 + i)
		target := seedClosureUser(t, db, id, fmt.Sprintf("restricted-user-%d", i), nil, 0, 0)
		if err := db.Model(target).Update("status", tc.status).Error; err != nil {
			t.Fatal(err)
		}
		url := fmt.Sprintf("/api/user/%d", id)
		body := []byte(`{"nickname":"正常修改资料","role":"user"` + tc.statusInput + `}`)
		result := doArchiveRequest(t, UpdateUser, http.MethodPut, url, body, admin,
			gin.Params{{Key: "id", Value: fmt.Sprint(id)}})
		if result.Code != http.StatusOK {
			t.Fatalf("update status=%s: HTTP %d: %s", tc.status, result.Code, result.Body.String())
		}
		var stored entity.User
		if err := db.First(&stored, id).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Status != tc.status || stored.Nickname != "正常修改资料" {
			t.Errorf("saved status=%q nickname=%q, want status=%q and edited nickname", stored.Status, stored.Nickname, tc.status)
		}
	}
}

func TestUserListBanSchemaReadFailureDoesNotReturnEnabledRows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	admin := &entity.User{ID: 951, Username: "ban-schema-admin", Role: "admin", Status: "enabled"}
	if err := db.Create(admin).Error; err != nil {
		t.Fatal(err)
	}
	fault := errors.New("fixture: ban table probe failed")
	injected := false
	if err := db.Callback().Row().After("gorm:row").Register("test:ban-schema-read-error", func(read *gorm.DB) {
		isBanSchemaRead := strings.Contains(read.Statement.SQL.String(), "FROM "+entity.TableNameUserBan)
		for _, arg := range read.Statement.Vars {
			if value, ok := arg.(string); ok && value == entity.TableNameUserBan {
				isBanSchemaRead = true
			}
		}
		if isBanSchemaRead {
			injected = true
			read.AddError(fault)
		}
	}); err != nil {
		t.Fatal(err)
	}
	ctx, recorder := newUserListTestContext(admin, "")
	UserList(ctx)
	if !injected || recorder.Code != http.StatusBadRequest || strings.Contains(recorder.Body.String(), "enabled") {
		t.Fatalf("ban probe failure: injected=%v status=%d body=%s", injected, recorder.Code, recorder.Body.String())
	}
}

func TestUserListCountAndPageShareBanSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	path := filepath.Join(t.TempDir(), "accounts.db")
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
	if err := writer.AutoMigrate(&entity.User{}, &entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	admin := &entity.User{ID: 961, Username: "snapshot-admin", Role: "admin", Status: "enabled"}
	target := entity.User{ID: 962, Username: "snapshot-target", Role: "user", Status: "enabled"}
	if err := writer.Create(&target).Error; err != nil {
		t.Fatal(err)
	}
	dao.SetDefault(reader)
	committed := false
	if err := reader.Callback().Query().After("gorm:query").Register("test:ban-after-count", func(tx *gorm.DB) {
		if committed || !strings.HasPrefix(strings.ToLower(tx.Statement.SQL.String()), "select count(") {
			return
		}
		if err := writer.Create(&entity.UserBan{UserID: target.ID, Reason: "测试并发封禁", BannedAt: time.Now().UTC()}).Error; err != nil {
			t.Errorf("commit fixture ban after list count: %v", err)
			return
		}
		committed = true
	}); err != nil {
		t.Fatal(err)
	}
	read := func(status string) userListPayload {
		t.Helper()
		ctx, recorder := newUserListTestContext(admin, "keyword=snapshot-target&status="+status)
		UserList(ctx)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status query %q failed: HTTP %d %s", status, recorder.Code, recorder.Body.String())
		}
		return decodeUserListResponse(t, recorder)
	}
	before := read("enabled")
	if !committed || before.Total != 1 || len(before.Data) != 1 || before.Data[0]["banned"] != false {
		t.Fatalf("count and page should retain the original snapshot: committed=%v %+v", committed, before)
	}
	if enabled := read("enabled"); enabled.Total != 0 || len(enabled.Data) != 0 {
		t.Fatalf("next request did not see committed ban: %+v", enabled)
	}
	if banned := read("banned"); banned.Total != 1 || len(banned.Data) != 1 || banned.Data[0]["status"] != "banned" {
		t.Fatalf("next request did not include current ban: %+v", banned)
	}
}

func TestUpdateUserStatusOnlyPreservesProfileAndBindings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newArchiveClosureTestDB(t)
	admin := seedArchiveAdmin(t, db, 970, "status-only-admin")
	phone := "13800001234"
	wechat := "wx-preserve-openid"
	target := &entity.User{
		ID: 971, Username: "fusheng", Nickname: "福生", Role: "admin", Status: "disabled",
		Phone: &phone, WechatID: &wechat, RegisterSource: "admin",
	}
	if err := db.Create(target).Error; err != nil {
		t.Fatalf("create target: %v", err)
	}

	result := doArchiveRequest(t, UpdateUser, http.MethodPut, "/api/user/971", []byte(`{"status":"enabled"}`), admin,
		gin.Params{{Key: "id", Value: "971"}})
	if result.Code != http.StatusOK {
		t.Fatalf("status-only update failed: HTTP %d body=%s", result.Code, result.Body.String())
	}

	var stored entity.User
	if err := db.First(&stored, 971).Error; err != nil {
		t.Fatalf("reload target: %v", err)
	}
	if stored.Status != "enabled" || stored.Nickname != "福生" || stored.Role != "admin" {
		t.Fatalf("unexpected profile after status-only update: status=%q nickname=%q role=%q", stored.Status, stored.Nickname, stored.Role)
	}
	if stored.Phone == nil || *stored.Phone != phone || stored.WechatID == nil || *stored.WechatID != wechat {
		t.Fatalf("status-only update clobbered bindings: phone=%v wechat=%v", stored.Phone, stored.WechatID)
	}
}
