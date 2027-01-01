package service

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const renewalHost = "renewal.example.test"

func renewalFixture(t *testing.T, balance float64) (*gorm.DB, entity.User, entity.User, ScriptListItem, []entity.ScriptActivationEntitlement) {
	t.Helper()
	db, owner, admin, version := newManagedScriptFixture(t, balance)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}, &entity.AdminScriptActivationCode{}); err != nil {
		t.Fatal(err)
	}
	codes, err := GenerateAdminScriptActivationCodes(db, admin.ID, 3, "renewal", nil)
	if err != nil {
		t.Fatal(err)
	}
	grants := make([]entity.ScriptActivationEntitlement, len(codes))
	for i, code := range codes {
		grants[i], err = RedeemScriptActivationCodeWithDB(db, owner.ID, code.Code)
		if err != nil {
			t.Fatal(err)
		}
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "first", VersionID: version.ID, BillingMode: entity.ScriptBillingModeActivation,
		EntitlementID: grants[0].ID, LauncherOrigin: &ScriptLauncherOrigin{Host: renewalHost, HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigureScriptLauncherAuthorizationWithDB(db, owner, item.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, MaxUses: 1, DurationMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: renewalHost + "/short", RequestHost: renewalHost, DurationMinutes: 20, MaxUses: 1}); err != nil {
		t.Fatal(err)
	}
	item, err = loadScriptListItemWithDB(db, item.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	return db, owner, admin, item, grants
}

func renewalTicket(t *testing.T, db *gorm.DB, item ScriptListItem, short bool) ScriptExchangeResult {
	t.Helper()
	var grant ScriptExchangeGrant
	var err error
	if short {
		_, grant, err = IssueScriptShortExchangeTokenWithDB(db, renewalHost, "/short")
	} else {
		u, _ := url.Parse(item.DownloadURL)
		grant, err = IssuePublicScriptExchangeTokenByLocatorWithDB(db, u.Host, u.Path, 0)
	}
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}

func runRenewalFixture(t *testing.T, db *gorm.DB, item ScriptListItem, short bool) func() {
	t.Helper()
	return activateRenewalFixture(t, db, item, renewalTicket(t, db, item, short))
}

func activateRenewalFixture(t *testing.T, db *gorm.DB, item ScriptListItem, ticket ScriptExchangeResult) func() {
	t.Helper()
	identity := strings.Repeat("ab", 32)
	run, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ticket.ActivationToken, identity, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+run.Token, identity, "127.0.0.1", renewalHost); err != nil {
			t.Fatal(err)
		}
	}
}

func renewalEdit(item ScriptListItem, entitlementID int64, key string) UpdateUserScriptInput {
	r := &ScriptRenewalInput{Revision: item.LinkRevision, ConfirmReuse: true, BillingMode: entity.ScriptBillingModeActivation, EntitlementID: entitlementID}
	if entitlementID == 0 {
		r.BillingMode = entity.ScriptBillingModeEscrow
		r.ScriptEscrowPolicy = defaultScriptEscrowPolicy()
	}
	return UpdateUserScriptInput{IdempotencyKey: key, Renewal: r}
}

func TestScriptRenewalPreservesLinksAndOneRunPerNewCode(t *testing.T) {
	db, owner, admin, item, grants := renewalFixture(t, 200)
	short, long := item.ShortAuthorization, item.LauncherAuthorization
	edit := renewalEdit(item, grants[1].ID, "swap-1")
	edit.Name = "second"
	check := func(who entity.User, in UpdateUserScriptInput, want error) {
		t.Helper()
		if _, err := UpdateUserScriptWithDB(db, who, item.ID, in); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	check(admin, edit, ErrScriptNotFound)
	check(owner, edit, ErrScriptActivationEntitlementUnavailable)
	old := renewalTicket(t, db, item, false)
	ready := renewalTicket(t, db, item, true)
	oldExchange, err := IssuePublicScriptExchangeTokenWithDB(db, item.ShortCode, scriptLauncherCapability(item.UserScript), 0)
	if err != nil {
		t.Fatal(err)
	}
	end := activateRenewalFixture(t, db, item, ready)
	check(owner, edit, ErrScriptRenewalBusy)
	end()
	stillSpent, err := UpdateUserScriptWithDB(db, owner, item.ID, UpdateUserScriptInput{Name: "metadata"})
	if err != nil || stillSpent.RunConsumedAt == nil || stillSpent.Command != "" {
		t.Fatalf("ordinary edit restored an entry: %v", err)
	}
	check(owner, renewalEdit(item, grants[0].ID, "reuse"), ErrScriptActivationEntitlementUnavailable)
	saved, err := UpdateUserScriptWithDB(db, owner, item.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if saved.RunConsumedAt != nil || saved.ID != item.ID || saved.DownloadURL != item.DownloadURL || saved.Command != item.Command || saved.LinkRevision == item.LinkRevision ||
		saved.ShortAuthorization.Command != short.Command || saved.ShortAuthorization.UsedCount != 1 || saved.ShortAuthorization.MaxUses != 2 ||
		!saved.ShortAuthorization.ExpiresAt.Equal(*short.ExpiresAt) || saved.LauncherAuthorization.MaxUses != 1 {
		t.Fatal("unexpected renewal of spent short entry")
	}
	replayed, err := UpdateUserScriptWithDB(db, owner, item.ID, edit)
	if err != nil || replayed.LinkRevision != saved.LinkRevision {
		t.Fatalf("retry changed renewal: %v", err)
	}
	changed := edit
	changed.Name = "different"
	check(owner, changed, ErrIdempotencyConflict)
	changed.IdempotencyKey = "raced"
	check(owner, changed, ErrScriptRenewalStale)
	if _, err = ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, old.ActivationToken, strings.Repeat("bc", 32), "127.0.0.1", 0); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("old ticket crossed funding boundary: %v", err)
	}
	if _, err = ExchangeScriptTokenWithDB(db, item.ShortCode, oldExchange.Token); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("unused exchange survived renewal: %v", err)
	}
	if saved.CompatibilityCommand != "" || saved.Commands == nil || saved.Command != item.Command {
		t.Fatal("renewal must preserve v2 command set and keep retired compatibility command empty")
	}
	runRenewalFixture(t, db, saved, false)()
	if _, _, err = IssueScriptShortExchangeTokenWithDB(db, renewalHost, "/short"); !errors.Is(err, ErrScriptActivationRunConsumed) {
		t.Fatalf("second entry restored consumed grant: %v", err)
	}
	edit = renewalEdit(saved, grants[2].ID, "swap-2")
	edit.Name = "third"
	saved, err = UpdateUserScriptWithDB(db, owner, item.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if saved.LauncherAuthorization.UsedCount != 1 || saved.LauncherAuthorization.MaxUses != 2 || saved.Command != item.Command || !saved.LauncherAuthorization.ExpiresAt.Equal(*long.ExpiresAt) || saved.ShortAuthorization.MaxUses != 2 {
		t.Fatal("renewal must top up only the exhausted entry")
	}
	runRenewalFixture(t, db, saved, true)()
	history, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionUse, 1, 10)
	if err != nil || history.Total != 3 {
		t.Fatalf("incomplete history: %d, %v", history.Total, err)
	}
	names := map[int64]string{}
	for _, row := range history.Records {
		names[row.EntitlementID] = row.ScriptName
	}
	if names[grants[0].ID] != "first" || names[grants[1].ID] != "second" || names[grants[2].ID] != "third" {
		t.Fatalf("binding snapshots: %v", names)
	}
}

func TestScriptRenewalEscrowAtomicAndClose(t *testing.T) {
	for _, scenario := range []string{"no-further-run", "paid-run"} {
		t.Run(scenario, func(t *testing.T) {
			db, owner, _, item, grants := renewalFixture(t, 50)
			runRenewalFixture(t, db, item, true)()
			yes := true
			edit := renewalEdit(item, 0, "switch")
			edit.AutoTopUp = &yes
			edit.Name = "paid"
			verify := func(want error) {
				t.Helper()
				if _, err := UpdateUserScriptWithDB(db, owner, item.ID, edit); !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
				original, ok, err := GetScriptActivationEntitlementByScriptWithDB(db, owner.ID, item.ID)
				if err != nil || !ok || original.ID != grants[0].ID || original.RunConsumedAt == nil {
					t.Fatal("failed request lost spent binding")
				}
				var script entity.UserScript
				if db.First(&script, item.ID).Error != nil || script.Name != item.Name || script.BillingMode != entity.ScriptBillingModeActivation || scriptLinkRevision(script) != item.LinkRevision {
					t.Fatal("failed renewal changed metadata")
				}
			}
			edit.Renewal.ConfirmReuse = false
			verify(ErrScriptRenewalConfirmRequired)
			edit.Renewal.ConfirmReuse = true
			edit.Renewal.MultiplierMicros++
			verify(ErrScriptRenewalPolicyChanged)
			edit.Renewal.MultiplierMicros--
			verify(ErrScriptEscrowInsufficient)
			if err := db.Model(&owner).Updates(map[string]any{"balance": 120, "phone": nil}).Error; err != nil {
				t.Fatal(err)
			}
			edit.SkipOwnerBindingCheck = true
			verify(ErrScriptBindingsRequired)
			if err := db.Model(&owner).Update("phone", "13800000000").Error; err != nil {
				t.Fatal(err)
			}
			edit.SkipOwnerBindingCheck = false
			// A write after the wallet freeze must still roll back the entire operation.
			fault := errors.New("receipt fixture")
			const hook = "test:renew_receipt"
			if err := db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
				if tx.Statement.Table == (&entity.IdempotencyRecord{}).TableName() {
					tx.AddError(fault)
				}
			}); err != nil {
				t.Fatal(err)
			}
			verify(fault)
			if err := db.Callback().Update().Remove(hook); err != nil {
				t.Fatal(err)
			}
			var row entity.User
			if err := db.First(&row, owner.ID).Error; err != nil || row.Balance != 120 {
				t.Fatalf("rollback wallet=%v %v", row.Balance, err)
			}
			var saved ScriptListItem
			for range 2 {
				var err error
				saved, err = UpdateUserScriptWithDB(db, owner, item.ID, edit)
				if err != nil {
					t.Fatal(err)
				}
				if saved.BillingMode != entity.ScriptBillingModeEscrow || !saved.AutoTopUp || !saved.EscrowWorkTracked || saved.ReservedFee != 0 || saved.RunConsumedAt != nil || saved.EscrowAvailableMicros == nil || *saved.EscrowAvailableMicros != 80000000 || saved.ShortAuthorization.MaxUses != 2 {
					t.Fatal("bad escrow conversion")
				}
			}
			if err := db.First(&row, owner.ID).Error; err != nil || row.Balance != 40 {
				t.Fatalf("duplicate debit or no freeze: %v, %v", row.Balance, err)
			}
			if scenario == "paid-run" {
				runRenewalFixture(t, db, saved, true)()
			}
			closed, err := CloseUserScriptWithDB(db, owner, item.ID, 0)
			if err != nil || closed.RefundedMicros != 80000000 {
				t.Fatalf("close %+v, err %v", closed, err)
			}
			if err := db.First(&row, owner.ID).Error; err != nil || row.Balance != 120 {
				t.Fatalf("wallet after refund: %v, %v", row.Balance, err)
			}
			deleted, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionDelete, 1, 10)
			if err != nil || deleted.Total != 0 {
				t.Fatalf("switch fabricated code deletion: %v", err)
			}
		})
	}
}
