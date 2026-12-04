package service

import (
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestPreviouslyCountedTicketsDoNotChargeAgain(t *testing.T) {
	for _, kind := range []string{"short", "full"} {
		t.Run(kind, func(t *testing.T) {
			db, owner, _, item := shortAuthorizationFixture(t)
			input := ConfigureScriptShortAuthorizationInput{Enabled: true, DurationMinutes: 5, MaxUses: 1, Address: "muioi.com/once"}
			var grant ScriptExchangeGrant
			var err error
			updates := map[string]any{}
			if kind == "short" {
				if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, input); err != nil {
					t.Fatal(err)
				}
				_, grant, err = IssueScriptShortExchangeTokenWithDB(db, "muioi.com", "/once")
				updates["short_entry_used_count"], updates["short_entry_address_key"] = 1, nil
			} else {
				if _, err := ConfigureScriptLauncherAuthorizationWithDB(db, owner, item.ID, input); err != nil {
					t.Fatal(err)
				}
				var script entity.UserScript
				if err := db.First(&script, item.ID).Error; err != nil {
					t.Fatal(err)
				}
				grant, err = IssuePublicScriptExchangeTokenWithDB(db, item.ShortCode, scriptLauncherCapability(script), 0)
				updates["launcher_used_count"] = 1
			}
			if err != nil {
				t.Fatal(err)
			}
			// Replicate the stored result of the previous release's issue-time
			// accounting, including removal of the exhausted short lookup key.
			if err := db.Model(&entity.UserScript{}).Where("id = ?", item.ID).UpdateColumns(updates).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", item.ID).UpdateColumn("authorization_kind", kind).Error; err != nil {
				t.Fatal(err)
			}
			ticket, err := ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ActivateScriptRunSessionWithDB(db, item.ShortCode, ticket.ActivationToken, "precounted-fixture"); err != nil {
				t.Fatal(err)
			}
			var after entity.UserScript
			if err := db.First(&after, item.ID).Error; err != nil || after.ShortEntryUsedCount+after.LauncherUsedCount != 1 {
				t.Fatalf("precounted ticket charged twice: short=%d long=%d err=%v", after.ShortEntryUsedCount, after.LauncherUsedCount, err)
			}
		})
	}
}
