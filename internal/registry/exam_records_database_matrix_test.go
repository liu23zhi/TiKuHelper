package registry

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestExamRecordsDatabaseMatrix(t *testing.T) {
	for _, kind := range []string{"sqlite", "mysql", "mariadb", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			db := managementReadsTestDB(t, kind)
			if err := db.AutoMigrate(&entity.User{}, &entity.UserScript{}, &entity.AgreementHead{}, &entity.AgreementRelease{}, &entity.ScriptActivationEntitlement{}); err != nil {
				t.Fatal(err)
			}
			store := service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}
			now := time.Now().UTC().Truncate(time.Second)
			release := entity.AgreementRelease{Scope: store.Scope, Version: "exam-v1", DraftID: 1, Body: "test notice", PublishedAt: now.Add(-2 * time.Hour)}
			if err := db.Create(&release).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&entity.AgreementHead{ID: service.AgreementHeadID(store.Scope), Scope: store.Scope, ReleaseID: release.ID}).Error; err != nil {
				t.Fatal(err)
			}
			signed := now.Add(-time.Hour)
			owner := int32(7)
			rows := []entity.UserScript{
				{ShortCode: "kept", Enabled: true},
				{ShortCode: "spent", Enabled: true, LauncherMaxUses: 2, LauncherUsedCount: 2},
				{ShortCode: "closed", DeletedAt: &now},
				{ShortCode: "one-use", Enabled: true, BillingMode: entity.ScriptBillingModeActivation},
			}
			for i := range rows {
				rows[i].UserID, rows[i].CreatedAt, rows[i].AgreementReleaseID = owner, signed, &release.ID
				if err := db.Create(&rows[i]).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Create(&entity.ScriptActivationEntitlement{
				UserID: owner, RedeemerID: &owner, ScriptID: &rows[3].ID,
				RedeemedAt: &signed, RunConsumedAt: &now, CodeHash: "only-fixture", PurchaseKeyHash: "purchase",
			}).Error; err != nil {
				t.Fatal(err)
			}
			filter := service.AgreementFilter{Limit: 1, UserID: &owner}
			load := func(state, reason, cursor string, want int32) service.ExamAgreementRecordPage {
				t.Helper()
				page, err := store.ExamRecords(filter, state, reason, cursor)
				if err != nil || len(page.Items) != 1 || page.Items[0].ScriptID != want || page.Items[0].State != state || page.Items[0].Version != release.Version {
					t.Fatalf("wrong %s page for script %d: %+v %v", state, want, page, err)
				}
				return page
			}
			if p := load("available", "", "", rows[0].ID); p.NextCursor != "" || !p.Items[0].LongEntry.Unlimited {
				t.Fatalf("unexpected available entry: %+v", p)
			}
			p := load("unavailable", "", "", rows[3].ID)
			if p.Items[0].Reason != "activation_consumed" || p.NextCursor == "" {
				t.Fatalf("one-time authorization or cursor: %+v", p)
			}
			p = load("unavailable", "", p.NextCursor, rows[2].ID)
			p = load("unavailable", "", p.NextCursor, rows[1].ID)
			if p.Items[0].LongEntry.State != "exhausted" || p.NextCursor != "" {
				t.Fatalf("exhausted entry: %+v", p)
			}
			if p = load("unavailable", "deleted", "", rows[2].ID); p.NextCursor != "" || p.Items[0].DeletedAt == nil {
				t.Fatalf("deleted filter: %+v", p)
			}
		})
	}
}
