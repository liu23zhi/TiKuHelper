package registry

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestConsoleListDatabaseMatrix(t *testing.T) {
	for _, name := range []string{"sqlite", "mysql", "mariadb", "postgres"} {
		t.Run(name, func(t *testing.T) {
			db := managementReadsTestDB(t, name)
			if err := db.AutoMigrate(&entity.User{}, &entity.UserScript{}, &entity.ScriptRunSession{}, &entity.ScriptVersion{}, &entity.AgreementHead{}, &entity.AgreementRelease{}); err != nil {
				t.Fatal(err)
			}
			if err := db.Exec(`CREATE TABLE access_tokens (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, script_id INTEGER,
				name VARCHAR(128), token_value VARCHAR(255), status VARCHAR(32), total_quota_limit DECIMAL(18,6), total_amount_used DECIMAL(18,6),
				last_used_at TIMESTAMP NULL, last_used_ip VARCHAR(64), remark VARCHAR(255))`).Error; err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := ensureConsoleListIndexes(db); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Exec(`INSERT INTO access_tokens (id,user_id,script_id,name,token_value,status,total_amount_used) VALUES
				(1,1,0,'ordinary','first','disabled',1.234567),(2,2,9,'script','hidden','enabled',8),
				(3,2,0,'admin','other','enabled',2),(4,1,NULL,'legacy','last','enabled',0.000001)`).Error; err != nil {
				t.Fatal(err)
			}
			owner, admin := entity.User{ID: 1, Role: "user"}, entity.User{ID: 2, Role: "admin"}
			for _, tc := range []struct {
				operator entity.User
				page     int
				id       int32
				hasNext  bool
			}{{owner, 1, 4, true}, {owner, 2, 1, false}, {admin, 2, 3, true}} {
				got, err := service.ListAccessTokenPageWithDB(db, tc.operator, true, tc.page, 1)
				if err != nil || len(got.Items) != 1 || got.Items[0].ID != tc.id || got.HasNext != tc.hasNext {
					t.Fatalf("unexpected token page: %v %v", got, err)
				}
			}
			summary, err := service.GetAccessTokenListSummaryWithDB(db, owner, true)
			if err != nil || summary.Total != 2 || summary.DisabledCount != 1 || summary.TotalAmountUsed != 1.234568 {
				t.Fatalf("unexpected token summary: %v %v", summary, err)
			}
			release := entity.AgreementRelease{Scope: service.ClientKindExamClient, DraftID: 1, Version: "table-fixture", Body: "fixture", PublishedAt: time.Now()}
			if err := db.Create(&release).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&entity.AgreementHead{ID: service.AgreementHeadID(release.Scope), Scope: release.Scope, ReleaseID: release.ID}).Error; err != nil {
				t.Fatal(err)
			}
			script := entity.UserScript{UserID: owner.ID, Name: "fixture", ShortCode: "console-fixture", AgreementReleaseID: &release.ID, Enabled: true, ReservedFee: 1.234567}
			if err := db.Create(&script).Error; err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			session := entity.ScriptRunSession{ScriptID: script.ID, UserID: owner.ID, TokenHash: "synthetic-notice", ActivatedAt: now, ExpiresAt: now.Add(time.Hour), RevokedAt: &now, RevokedReason: entity.ScriptRevokeReasonHeartbeatTimeout}
			if err := db.Create(&session).Error; err != nil {
				t.Fatal(err)
			}
			page, err := service.ListUserScriptPageWithDB(db, owner, true, 1, 1)
			if err != nil || len(page.Items) != 1 || page.HasNext || page.Items[0].ID != script.ID || page.Items[0].RevokeNotice == nil {
				t.Fatalf("unexpected script page: %v %v", page, err)
			}
			scriptSummary, err := service.GetUserScriptListSummaryWithDB(db, owner, true)
			if err != nil || scriptSummary.Total != 1 || scriptSummary.Enabled != 1 || scriptSummary.Reserved != 1.234567 {
				t.Fatalf("unexpected script summary: %v %v", scriptSummary, err)
			}
		})
	}
}
