package service

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/search"
)

func TestSearchChannelMigrationCopiesEffectivePermissionOnlyOnce(t *testing.T) {
	db := newSearchAccountConfigTestDB(t)
	for _, row := range []entity.SearchAccountConfig{
		{Provider: "local", Enabled: false, FlatPrice: .04},
		{Provider: "aidian", Enabled: false, TokenKey: "aidianYToken", TokenValue: "old", FlatPrice: .03},
		{Provider: "tikuhai", Enabled: true, TokenValue: "other"},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&entity.SystemSetting{Key: permissionPrefix + "local", Value: "true"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.SystemSetting{Key: permissionPrefix + "tikuhai", Value: "false"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateSearchChannelsWithDB(db); err != nil {
		t.Fatal(err)
	}
	views := func() map[string]SearchAccountConfigView {
		items, err := ListSearchAccountConfigsWithDB(db)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]SearchAccountConfigView{}
		for _, v := range items {
			out[v.Provider] = v
		}
		return out
	}
	got := views()
	if !got["local"].CallEnabled || !got["local"].AICallEnabled || got["local"].AIFlatPrice != .04 || got["aidian"].AICallEnabled || got["tikuhai"].CallEnabled {
		t.Fatalf("bad migration %+v", got)
	}
	tokens, err := BuildSearchTokensWithDB(db, url.Values{"tikuhaiToken": {"bypass"}}, true)
	if err != nil || tokens.Tokens["aidian"] != "old" || tokens.Tokens["tikuhai"] != "" {
		t.Fatalf("wrong token resolution: %+v %v", tokens, err)
	}
	off := false
	cap := 2
	aiPrice := .005
	if _, err := UpdateSearchAccountConfigWithDB(db, "local", UpdateSearchAccountConfigInput{CallEnabled: &off, FlatPrice: .075, AIFlatPrice: &aiPrice, AIMaxCallsPerQuestion: &cap}); err != nil {
		t.Fatal(err)
	}
	if err := MigrateSearchChannelsWithDB(db); err != nil {
		t.Fatal(err)
	}
	local := views()["local"]
	if local.CallEnabled || !local.AICallEnabled || local.AIFlatPrice != aiPrice || local.AIMaxCallsPerQuestion != 2 || GetTikuSearchPricePerCallWithDB(db) != .075 || getAILocalLookupPrice(db) != aiPrice {
		t.Fatalf("migration rewrote split prices: %+v", local)
	}
	if _, err := UpdateSearchAccountConfigWithDB(db, "aidian", UpdateSearchAccountConfigInput{TokenValue: ClearSecret}); err != nil {
		t.Fatal(err)
	}
	if views()["aidian"].TokenValue != "" {
		t.Fatal("explicit credential removal failed")
	}
}

func TestCustomChannelCRUDAndHistoricalLabel(t *testing.T) {
	db := newSearchAccountConfigTestDB(t)
	input := UpdateSearchAccountConfigInput{ProviderLabel: "原名称", Template: &search.API{URL: "http://127.0.0.1:18101/test", Method: "GET", Answer: "data"}, ConfirmedOrigin: "http://127.0.0.1:18101"}
	created, err := CreateSearchAccountConfigWithDB(db, input)
	if err != nil || !strings.HasPrefix(created.Provider, "custom_") || created.CallEnabled || created.AICallEnabled {
		t.Fatalf("bad create %+v %v", created, err)
	}
	input.Template.URL = "http://127.0.0.1:18102/test"
	if _, err := UpdateSearchAccountConfigWithDB(db, created.Provider, input); err == nil {
		t.Fatal("accepted stale confirmation after target changed")
	}
	on := true
	input.ConfirmedOrigin = ""
	input.ProviderLabel = "新名称"
	input.CallEnabled = &on
	input.AICallEnabled = &on
	if view, err := UpdateSearchAccountConfigWithDB(db, created.Provider, input); err != nil || view.ProviderLabel != "新名称" || !view.CallEnabled || !view.AICallEnabled {
		t.Fatalf("update failed %+v %v", view, err)
	}
	if _, err := UpdateSearchAccountConfigWithDB(db, "ai_search", input); err == nil {
		t.Fatal("reserved ID accepted")
	}
	if err := DeleteSearchAccountConfigWithDB(db, "local"); err == nil {
		t.Fatal("deleted built-in provider")
	}
	if anonymous, err := BuildSearchTokensWithDB(db, url.Values{}, false); err != nil {
		t.Fatal(err)
	} else {
		for _, v := range anonymous.Channels {
			if v.Provider == created.Provider && (v.CallEnabled || v.AICallEnabled || v.Template != nil) {
				t.Fatal("anonymous request can use system channel")
			}
		}
	}
	if err := DeleteSearchAccountConfigWithDB(db, created.Provider); err != nil {
		t.Fatal(err)
	}
	view := decorateBillingRecord(BillingRecordListItem{Type: normalSearchBillingRecordType, Provider: created.Provider, UnitPriceSnapshot: "channelLabel=" + url.QueryEscape("原名称")})
	if view.ProviderLabel != "原名称" {
		t.Fatalf("history lost original name: %+v", view)
	}
	for _, raw := range []string{`{"aiMaxCallsPerQuestion":2.5}`, `{"aiMaxCallsPerQuestion":-1}`, `{"aiFlatPrice":-0.25}`} {
		var bad UpdateSearchAccountConfigInput
		if json.Unmarshal([]byte(raw), &bad) == nil {
			if _, err := UpdateSearchAccountConfigWithDB(db, "local", bad); err == nil {
				t.Errorf("accepted %s", raw)
			}
		}
	}
}
