package service

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/proxysource"
	"github.com/itihey/tikuAdapter/internal/search"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func newConfigToleranceTestDB(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "tolerance.db")), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	allModels := append([]any{&entity.SystemSetting{}}, models...)
	if err := db.AutoMigrate(allModels...); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func upsertRawSetting(t *testing.T, db *gorm.DB, key, value string) {
	t.Helper()
	if err := saveSystemSettingValue(db, key, value, "test"); err != nil {
		t.Fatalf("save setting %s: %v", key, err)
	}
}

func TestScriptInteractionDefaultsReadToleranceAndStrictWrite(t *testing.T) {
	db := newConfigToleranceTestDB(t)

	// Corrupt JSON falls back to safe default.
	upsertRawSetting(t, db, scriptInteractionDefaultsKey, "{broken-json")
	got, err := GetScriptInteractionDefaults(db)
	if err != nil {
		t.Fatalf("corrupt JSON failed GET: %v", err)
	}
	wantDefault := scriptInteractionDefaultsForMode("auto")
	if got != wantDefault {
		t.Fatalf("corrupt JSON = %+v, want %+v", got, wantDefault)
	}

	// Newly-forbidden hotkeys are stripped; manual/hold fall back when required key cleared,
	// while valid non-shortcut fields are salvaged.
	upsertRawSetting(t, db, scriptInteractionDefaultsKey, `{"answerMode":"manual","answerKey":"Ctrl+Shift+Q","exitKey":"F5","panelMode":"hold","panelKey":"Alt+ArrowLeft","manualAnswerCount":4,"deepThinking":false}`)
	got, err = GetScriptInteractionDefaults(db)
	if err != nil {
		t.Fatalf("reserved hotkeys failed GET: %v", err)
	}
	wantSalvaged := ScriptInteractionDefaults{
		AnswerMode:        "auto",
		AnswerKey:         "",
		ExitKey:           "",
		PanelMode:         "always",
		PanelKey:          "",
		ManualAnswerCount: 4,
		DeepThinking:      false,
	}
	if got != wantSalvaged {
		t.Fatalf("reserved hotkeys salvaged = %+v, want %+v", got, wantSalvaged)
	}

	// Valid answerKey/panelKey survive when only exitKey is reserved.
	upsertRawSetting(t, db, scriptInteractionDefaultsKey, `{"answerMode":"manual","answerKey":"f8","exitKey":"Ctrl+Q","panelMode":"hold","panelKey":"f9","manualAnswerCount":3,"deepThinking":true}`)
	got, err = GetScriptInteractionDefaults(db)
	if err != nil {
		t.Fatalf("mixed valid/reserved failed GET: %v", err)
	}
	if got.AnswerMode != "manual" || got.AnswerKey != "F8" || got.ExitKey != "" || got.PanelMode != "hold" || got.PanelKey != "F9" || got.ManualAnswerCount != 3 || !got.DeepThinking {
		t.Fatalf("unexpected partial salvage: %+v", got)
	}

	// Duplicate active hotkeys clear later collisions and fall back hold -> always.
	upsertRawSetting(t, db, scriptInteractionDefaultsKey, `{"answerMode":"manual","answerKey":"F8","exitKey":"F8","panelMode":"hold","panelKey":"F8","manualAnswerCount":2,"deepThinking":true}`)
	got, err = GetScriptInteractionDefaults(db)
	if err != nil {
		t.Fatalf("duplicate hotkeys failed GET: %v", err)
	}
	if got.AnswerMode != "manual" || got.AnswerKey != "F8" || got.ExitKey != "" || got.PanelMode != "always" || got.PanelKey != "" {
		t.Fatalf("unexpected duplicate salvage: %+v", got)
	}

	// PUT stays 100% strict.
	for _, bad := range []string{
		`{broken`,
		`{"answerMode":"manual","answerKey":"Ctrl+Shift+Q","exitKey":"","panelMode":"always","panelKey":"","manualAnswerCount":1,"deepThinking":true}`,
		`{"answerMode":"auto","answerKey":"","exitKey":"F12","panelMode":"always","panelKey":"","manualAnswerCount":1,"deepThinking":true}`,
	} {
		if _, err := SaveScriptInteractionDefaults(db, []byte(bad)); !errors.Is(err, ErrInvalidScriptInteractionDefaults) {
			t.Errorf("SaveScriptInteractionDefaults(%s) = %v, want ErrInvalidScriptInteractionDefaults", bad, err)
		}
	}
}

func TestOrdinaryNativePresetReadToleranceAndStrictWrite(t *testing.T) {
	db := newConfigToleranceTestDB(t)

	for _, corrupt := range []string{
		`{bad-json`,
		`{"schema":"ordinary-native-options/v99","config":{"dataDir":"x","settings":{}},"note":""}`,
		`{"schema":"ordinary-native-options/v1","config":{"dataDir":"C:bad","settings":{"common.settings.windows-panel-enabled":true,"common.settings.windows-panel-collapsed":false,"common.settings.windows-panel-top":1,"common.settings.windows-panel-right":1,"common.settings.windows-panel-width":9999,"common.settings.windows-panel-theme":"red"}},"note":""}`,
	} {
		upsertRawSetting(t, db, ordinaryNativePresetKey, corrupt)
		got, err := GetOrdinaryNativePreset(db)
		if err != nil {
			t.Fatalf("corrupt preset %s failed GET: %v", corrupt, err)
		}
		if !reflect.DeepEqual(got, defaultOrdinaryNativePreset()) {
			t.Fatalf("corrupt preset = %+v, want default", got)
		}
		if _, err := SaveOrdinaryNativePreset(db, []byte(corrupt)); !errors.Is(err, ErrInvalidOrdinaryNativePreset) {
			t.Fatalf("SaveOrdinaryNativePreset(%s) = %v, want ErrInvalidOrdinaryNativePreset", corrupt, err)
		}
	}

	// Stored legacy UNC preset remains readable for admin editing while PUT rejects it.
	unc := `{"schema":"ordinary-native-options/v1","config":{"dataDir":"\\\\server\\share\\data","settings":{"common.settings.windows-panel-enabled":true,"common.settings.windows-panel-collapsed":true,"common.settings.windows-panel-top":16,"common.settings.windows-panel-right":16,"common.settings.windows-panel-width":460,"common.settings.windows-panel-theme":"pink"}},"note":""}`
	upsertRawSetting(t, db, ordinaryNativePresetKey, unc)
	got, err := GetOrdinaryNativePreset(db)
	if err != nil || got.Config.DataDir != `\\server\share\data` {
		t.Fatalf("legacy UNC preset must remain readable: %+v err=%v", got, err)
	}
	if _, err := SaveOrdinaryNativePreset(db, []byte(unc)); !errors.Is(err, ErrInvalidOrdinaryNativePreset) {
		t.Fatalf("SaveOrdinaryNativePreset accepted UNC: %v", err)
	}
}

func TestSiteHostsAndTrustedProxiesReadTolerancePreservesFailClosed(t *testing.T) {
	db := newConfigToleranceTestDB(t, &entity.UserScript{}, &entity.ScriptAddressReservation{})
	t.Cleanup(func() { _ = ConfigureSiteHosts(nil) })

	// Corrupt site_hosts JSON and empty string degrade cleanly without crashing startup.
	for _, raw := range []string{"", "{not-array", "null"} {
		upsertRawSetting(t, db, siteHostsKey, raw)
		hosts, err := SiteHostsWithDB(db)
		if err != nil || len(hosts) != 0 {
			t.Fatalf("SiteHostsWithDB(%q) = %v, %v; want [], nil", raw, hosts, err)
		}
		if err := LoadSiteHosts(db); err != nil {
			t.Fatalf("LoadSiteHosts(%q) failed startup: %v", raw, err)
		}
	}

	// Mixed valid/invalid entries salvage valid entries.
	upsertRawSetting(t, db, siteHostsKey, `["TIKU.example.test","*.invalid.test","192.0.2.9"]`)
	hosts, err := SiteHostsWithDB(db)
	if err != nil || !reflect.DeepEqual(hosts, []string{"tiku.example.test", "192.0.2.9"}) {
		t.Fatalf("SiteHostsWithDB mixed = %v, %v", hosts, err)
	}

	// Invalid or trust-all trusted_proxies: proxysource.Load stays fail-closed,
	// while GetSystemSettingDetailWithDB remains readable with status=failed and empty list.
	upsertRawSetting(t, db, "site_name", "Tolerance Test Site")
	for _, raw := range []string{"invalid", `["0.0.0.0/0"]`, `["*"]`} {
		upsertRawSetting(t, db, proxysource.SettingKey, raw)
		if _, err := proxysource.Load(db); !errors.Is(err, proxysource.ErrInvalidPolicy) {
			t.Fatalf("proxysource.Load(%q) = %v, want ErrInvalidPolicy", raw, err)
		}
		detail, err := GetSystemSettingDetailWithDB(db)
		if err != nil {
			t.Fatalf("GetSystemSettingDetailWithDB(%q) failed: %v", raw, err)
		}
		if detail.SiteName != "Tolerance Test Site" || len(detail.TrustedProxies) != 0 || detail.TrustedProxiesStatus != "failed" {
			t.Fatalf("unexpected degraded detail for %q: site=%q proxies=%v status=%q", raw, detail.SiteName, detail.TrustedProxies, detail.TrustedProxiesStatus)
		}
	}

	// Strict write validators still reject invalid siteHosts / trustedProxies.
	badHosts := []string{"*.wildcard.test"}
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteHosts: &badHosts}); !errors.Is(err, ErrRuntimeSettings) {
		t.Fatalf("PUT invalid siteHosts = %v, want ErrRuntimeSettings", err)
	}
	badProxies := []string{"0.0.0.0/0"}
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{TrustedProxies: &badProxies}); !errors.Is(err, ErrRuntimeSettings) {
		t.Fatalf("PUT invalid trustedProxies = %v, want ErrRuntimeSettings", err)
	}
}

func TestExtensionUpdateConfigReadToleranceAndReviewRebateAvailability(t *testing.T) {
	clearExtensionSettingsEnvironment(t)
	t.Setenv("EXTENSION_CACHE_DIR", t.TempDir())
	db := newConfigToleranceTestDB(t, &entity.User{}, &entity.ReviewRebateProgram{}, &entity.ReviewRebateRule{}, &entity.ReviewRebateClaim{}, &entity.ReviewRebateAward{})
	if err := db.Create(&entity.ReviewRebateProgram{Name: "测试活动", Source: entity.ReviewRebateSourceEdge, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}

	for _, raw := range []string{
		"{corrupt-json",
		`{"autoUpdate":true,"intervalMinutes":0,"edgeId":"invalid-id","chromeId":""}`,
	} {
		upsertRawSetting(t, db, extensionSettingsKey, raw)
		store, err := newConfiguredExtensionStore(db)
		if err != nil {
			t.Fatalf("newConfiguredExtensionStore(%q) crashed startup: %v", raw, err)
		}
		if store.Configuration().Config.EdgeID != DefaultEdgeExtensionID || store.Configuration().Config.IntervalMinutes != 14400 {
			t.Fatalf("unexpected fallback store config: %+v", store.Configuration().Config)
		}
		avail, err := ReviewRebateAvailabilityWithDB(db)
		if err != nil || !avail {
			t.Fatalf("ReviewRebateAvailabilityWithDB(%q) = %v, %v; want true, nil", raw, avail, err)
		}
		if prog, err := GetReviewRebateStoreProgramWithDB(db, entity.ReviewRebateSourceEdge); err != nil || prog.ExtensionID != DefaultEdgeExtensionID {
			t.Fatalf("GetReviewRebateStoreProgramWithDB(%q) = %+v, %v", raw, prog, err)
		}
		// Write validator remains strict.
		if _, err := store.UpdateSettingsWithDB(db, ExtensionUpdateSettings{IntervalMinutes: 0}); !errors.Is(err, ErrInvalidExtensionSettings) {
			t.Fatalf("UpdateSettingsWithDB accepted invalid interval: %v", err)
		}
	}
}

func TestAgreementContactsReadToleranceAndStrictWrite(t *testing.T) {
	db := newConfigToleranceTestDB(t)
	store := AgreementStore{DB: db}

	upsertRawSetting(t, db, agreementContactsKey, "{corrupt")
	got, err := store.PublicContacts()
	if err != nil || len(got.Channels) != 0 {
		t.Fatalf("corrupt contacts = %+v, %v; want empty", got, err)
	}

	upsertRawSetting(t, db, agreementContactsKey, `{"channels":[{"kind":"email","value":"ok@example.invalid"},{"kind":"wecom","value":"https://bad.url/hook"},{"kind":"email","value":"dup@example.invalid"},{"kind":"wechat_official","value":"官方客服"}]}`)
	got, err = store.PublicContacts()
	if err != nil {
		t.Fatalf("mixed contacts failed GET: %v", err)
	}
	want := []AgreementContact{
		{Kind: "email", Value: "ok@example.invalid"},
		{Kind: "wechat_official", Value: "官方客服"},
	}
	if !reflect.DeepEqual(got.Channels, want) {
		t.Fatalf("salvaged contacts = %+v, want %+v", got.Channels, want)
	}

	if _, err := store.SetPublicContacts(AgreementContacts{Channels: []AgreementContact{{Kind: "wecom", Value: "https://bad.url/hook"}}}); !errors.Is(err, ErrAgreementInput) {
		t.Fatalf("SetPublicContacts accepted invalid channel: %v", err)
	}
}

func TestBlacklistSwitchReadTolerance(t *testing.T) {
	db := newConfigToleranceTestDB(t)
	for _, raw := range []string{"", "not-a-bool", "   "} {
		upsertRawSetting(t, db, BlacklistEnabledSettingKey, raw)
		enabled, err := ReadBlacklistSwitchWithDB(db)
		if err != nil || enabled {
			t.Fatalf("ReadBlacklistSwitchWithDB(%q) = %v, %v; want false, nil", raw, enabled, err)
		}
	}
	if _, err := ReadBlacklistSwitchWithDB(nil); !errors.Is(err, ErrBlacklistCacheNoDatabase) {
		t.Fatalf("ReadBlacklistSwitchWithDB(nil) = %v, want ErrBlacklistCacheNoDatabase", err)
	}
}

func TestB8ConfigReadToleranceAndStrictWrites(t *testing.T) {
	t.Run("referral_auto_rebate_rules", func(t *testing.T) {
		db := newConfigToleranceTestDB(t)
		for _, raw := range []string{
			"{corrupt",
			`{"enabled":true,"rules":[{"enabled":true,"lowerCents":500,"upperCents":100,"rateUnits":1000}]}`,
		} {
			upsertRawSetting(t, db, ReferralAutoRulesSettingKey, raw)
			got, err := GetReferralAutoRulesWithDB(db)
			if err != nil || got.Enabled || len(got.Rules) != 0 {
				t.Fatalf("GetReferralAutoRulesWithDB(%q) = %+v, %v; want disabled empty", raw, got, err)
			}
		}
		upper := int64(100)
		if err := SaveReferralAutoRulesWithDB(db, ReferralAutoRules{Enabled: true, Rules: []ReferralAutoRule{{Enabled: true, LowerCents: 500, UpperCents: &upper, RateUnits: 1000}}}); !errors.Is(err, ErrReferralAutoRulesInvalid) {
			t.Fatalf("SaveReferralAutoRulesWithDB accepted invalid range: %v", err)
		}
	})

	t.Run("gateway_certificate_passwords", func(t *testing.T) {
		db := newConfigToleranceTestDB(t)
		upsertRawSetting(t, db, GatewayCertificatePasswordsSettingKey, "{corrupt")
		state, err := GetGatewayCertificatePasswordStateWithDB(db)
		if err != nil || state.Count != 0 {
			t.Fatalf("corrupt cert passwords = %+v, %v", state, err)
		}
		tooLong := strings.Repeat("a", MaxGatewayCertificatePasswordBytes+1)
		upsertRawSetting(t, db, GatewayCertificatePasswordsSettingKey, `["valid-1","`+tooLong+`","valid-2","valid-1"]`)
		state, err = GetGatewayCertificatePasswordStateWithDB(db)
		if err != nil || state.Count != 2 {
			t.Fatalf("oversized cert passwords salvage = %+v, %v; want count=2", state, err)
		}
		if _, err := SetGatewayCertificatePasswordsWithDB(db, []string{tooLong}); !errors.Is(err, ErrGatewayCertificatePasswordTooLong) {
			t.Fatalf("SetGatewayCertificatePasswordsWithDB accepted oversized entry: %v", err)
		}
	})

	t.Run("search_account_configs_corrupt_custom_template", func(t *testing.T) {
		db := newConfigToleranceTestDB(t, &entity.SearchAccountConfig{}, &entity.AISearchConfig{}, &entity.Tiku{})
		on := true
		good, err := CreateSearchAccountConfigWithDB(db, UpdateSearchAccountConfigInput{
			ProviderLabel:   "有效通道",
			Template:        &search.API{URL: "http://127.0.0.1:18199/q", Method: "GET", Answer: "data"},
			ConfirmedOrigin: "http://127.0.0.1:18199",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&entity.SearchAccountConfig{
			Provider:       "custom_corruptrow1234",
			ProviderLabel:  "损坏通道",
			DirectEnabled:  &on,
			AICallEnabled:  &on,
			CustomTemplate: "{bad-json",
		}).Error; err != nil {
			t.Fatal(err)
		}
		list, err := ListSearchAccountConfigsWithDB(db)
		if err != nil {
			t.Fatalf("corrupt custom_template broke entire list: %v", err)
		}
		var foundGood, foundBad bool
		for _, item := range list {
			if item.Provider == good.Provider && item.Template != nil {
				foundGood = true
			}
			if item.Provider == "custom_corruptrow1234" {
				foundBad = true
				if item.CallEnabled || item.AICallEnabled || item.Template != nil {
					t.Fatalf("corrupt custom channel must be disabled with nil template: %+v", item)
				}
			}
		}
		if !foundGood || !foundBad {
			t.Fatalf("expected both good and bad custom rows in list: foundGood=%v foundBad=%v", foundGood, foundBad)
		}
	})

	t.Run("script_domain_settings", func(t *testing.T) {
		db := newConfigToleranceTestDB(t)
		upsertRawSetting(t, db, ScriptDomainSettingsKey, "{corrupt-json")
		got, err := GetScriptDomainSettingsWithDB(db)
		if err != nil || got.AllowFullNeverExpire == nil || !*got.AllowFullNeverExpire || len(got.Domains) != 0 {
			t.Fatalf("GetScriptDomainSettingsWithDB corrupt = %+v, %v", got, err)
		}
		allow := false
		updated, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{AllowFullNeverExpire: &allow})
		if err != nil || updated.AllowFullNeverExpire == nil || *updated.AllowFullNeverExpire {
			t.Fatalf("partial UpdateScriptDomainSettingsWithDB failed to heal corrupt row: %+v, %v", updated, err)
		}
	})

	t.Run("ai_search_configs_manual_models", func(t *testing.T) {
		db := newConfigToleranceTestDB(t, &entity.AISearchConfig{}, &entity.SearchAccountConfig{})
		if err := db.Create(&entity.AISearchConfig{Provider: aiSearchAccountProvider, Enabled: true, BaseURL: "https://api.example.test/v1", Model: "gpt-test", ManualModels: "{corrupt"}).Error; err != nil {
			t.Fatal(err)
		}
		view, err := GetAISearchConfigWithDB(db)
		if err != nil || view.Model != "gpt-test" || len(view.ManualModels) != 0 {
			t.Fatalf("GetAISearchConfigWithDB with corrupt manual_models = %+v, %v", view, err)
		}
	})

	t.Run("ai_model_price_defaults_catalog", func(t *testing.T) {
		db := newConfigToleranceTestDB(t, &entity.AIModelPrice{})
		upsertRawSetting(t, db, aimodelPriceCatalogSettingKey, "{corrupt")
		known, err := loadAIModelPriceCatalog(db)
		if err != nil || len(known) != 0 {
			t.Fatalf("loadAIModelPriceCatalog corrupt = %v, %v; want empty map, nil", known, err)
		}
	})

	t.Run("risk_response_policy", func(t *testing.T) {
		db := newConfigToleranceTestDB(t, &entity.RiskRuleAudit{})
		for _, raw := range []string{"{corrupt", `{"mode":"temp_ip","durationMinutes":0}`, `{"mode":"invalid","durationMinutes":30}`} {
			upsertRawSetting(t, db, "risk_response_"+entity.RiskRuleIDLoginBruteforce, raw)
			p, err := GetRiskResponsePolicy(db, entity.RiskRuleIDLoginBruteforce)
			if err != nil || p.Mode != "notify" || p.DurationMinutes != 30 {
				t.Fatalf("GetRiskResponsePolicy(%q) = %+v, %v; want notify/30", raw, p, err)
			}
		}
		if _, err := PutRiskResponsePolicy(db, entity.RiskRuleIDLoginBruteforce, "temp_ip", 0, 1); !errors.Is(err, ErrRiskResponseInvalid) {
			t.Fatalf("PutRiskResponsePolicy accepted invalid duration: %v", err)
		}
	})
}
