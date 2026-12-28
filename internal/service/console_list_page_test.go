package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestAccessTokenConsolePageAndSummaryShareScope(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&entity.User{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE access_tokens (
		id INTEGER PRIMARY KEY, user_id INTEGER, script_id INTEGER, name TEXT, token_value TEXT, token_hash TEXT,
		status TEXT, total_quota_limit DECIMAL(18,6), total_amount_used DECIMAL(18,6), last_used_at DATETIME, last_used_ip TEXT, remark TEXT)`).Error; err != nil {
		t.Fatal(err)
	}
	owner := seedAccessTokenOwner(t, db, 1, "user")
	admin := seedAccessTokenOwner(t, db, 2, "admin")
	if err := db.Exec(`INSERT INTO access_tokens (id,user_id,script_id,name,token_value,token_hash,status,total_amount_used) VALUES
		(1,1,0,'older','fixture-value','fixture-hash','DISABLED',1.234567),
		(2,1,1,'script','script-value','script-hash','enabled',9),
		(3,2,0,'admin','admin-value','admin-hash','enabled',2),
		(4,1,NULL,'legacy','legacy-value','legacy-hash','disabled ',0.000001)`).Error; err != nil {
		t.Fatal(err)
	}
	first, err := ListAccessTokenPageWithDB(db, owner, true, 1, 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != 4 || !first.HasNext {
		t.Fatalf("unexpected owner page: %+v, %v", first, err)
	}
	second, err := ListAccessTokenPageWithDB(db, owner, false, 2, 1)
	if err != nil || len(second.Items) != 1 || second.Items[0].TokenValue != "fixture-value" || second.HasNext {
		t.Fatalf("unexpected final owner page: %+v, %v", second, err)
	}
	all, err := ListAccessTokenPageWithDB(db, admin, true, 1, 2)
	if err != nil || len(all.Items) != 2 || all.Items[0].Username != owner.Username || all.Items[1].Username != admin.Username || !all.HasNext {
		t.Fatalf("unexpected admin page: %+v, %v", all, err)
	}
	encoded, err := json.Marshal(all)
	if err != nil || strings.Contains(string(encoded), "tokenHash") || strings.Contains(string(encoded), "script-value") {
		t.Fatalf("unexpected paginated projection: %s, %v", encoded, err)
	}
	for _, tc := range []struct {
		operator entity.User
		all      bool
		want     AccessTokenListSummary
	}{
		{owner, true, AccessTokenListSummary{2, 1, 1, 1.234568}},
		{admin, false, AccessTokenListSummary{1, 1, 0, 2}},
		{admin, true, AccessTokenListSummary{3, 2, 1, 3.234568}},
	} {
		got, err := GetAccessTokenListSummaryWithDB(db, tc.operator, tc.all)
		if err != nil || got != tc.want {
			t.Fatalf("summary mismatch: got %+v want %+v error %v", got, tc.want, err)
		}
	}
}

func TestScriptConsolePageAndSummaryExcludeDeletedAndUseNewestSession(t *testing.T) {
	db := newScriptTestDB(t)
	owner := seedAccessTokenOwner(t, db, 1, "user")
	admin := seedAccessTokenOwner(t, db, 2, "admin")
	now := time.Now()
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementRelease{}); err != nil {
		t.Fatal(err)
	}
	release := entity.AgreementRelease{Scope: ClientKindExamClient, DraftID: 1, Version: "console-list-test", Body: "fixture", PublishedAt: now}
	if err := db.Create(&release).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.AgreementHead{ID: AgreementHeadID(release.Scope), Scope: release.Scope, ReleaseID: release.ID}).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []entity.UserScript{
		{ID: 1, UserID: owner.ID, Name: "first", ShortCode: "first", Enabled: true, ReservedFee: 1.234567},
		{ID: 2, UserID: owner.ID, Name: "second", ShortCode: "second", ReservedFee: 2.345678},
		{ID: 3, UserID: admin.ID, Name: "admin", ShortCode: "admin", Enabled: true, ReservedFee: 3},
		{ID: 4, UserID: owner.ID, Name: "deleted", ShortCode: "deleted", Enabled: true, ReservedFee: 99, DeletedAt: &now},
	} {
		row.AgreementReleaseID = &release.ID
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for id, scriptID := range []int32{1, 2, 2} {
		session := entity.ScriptRunSession{ScriptID: scriptID, UserID: owner.ID, TokenHash: fmt.Sprintf("fixture-%d", id), ActivatedAt: now, ExpiresAt: now.Add(time.Hour)}
		if id < 2 {
			session.RevokedAt, session.RevokedReason = &now, entity.ScriptRevokeReasonHeartbeatTimeout
		}
		if err := db.Create(&session).Error; err != nil {
			t.Fatal(err)
		}
	}
	first, err := ListUserScriptPageWithDB(db, owner, true, 1, 1)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != 2 || !first.Items[0].AgreementSigned || first.Items[0].RevokeNotice != nil || !first.HasNext {
		t.Fatalf("newer session dominates the owner page: %+v %v", first, err)
	}
	second, err := ListUserScriptPageWithDB(db, owner, false, 2, 1)
	if err != nil || len(second.Items) != 1 || second.Items[0].ID != 1 || second.Items[0].RevokeNotice == nil || second.HasNext {
		t.Fatalf("older page must still return its own notice: %+v %v", second, err)
	}
	all, err := ListUserScriptPageWithDB(db, admin, true, 1, 1)
	if err != nil || len(all.Items) != 1 || all.Items[0].ID != 3 || !all.HasNext {
		t.Fatalf("admin page must include the admin script and exclude deleted: %+v %v", all, err)
	}
	for _, tc := range []struct {
		operator entity.User
		all      bool
		total    int64
		enabled  int64
		reserved string
	}{{owner, true, 2, 1, "3.580245"}, {admin, false, 1, 1, "3.000000"}, {admin, true, 3, 2, "6.580245"}} {
		got, err := GetUserScriptListSummaryWithDB(db, tc.operator, tc.all)
		if err != nil || got.Total != tc.total || got.Enabled != tc.enabled || fmt.Sprintf("%.6f", got.Reserved) != tc.reserved {
			t.Fatalf("script summary mismatch: %+v %v", got, err)
		}
	}
}
