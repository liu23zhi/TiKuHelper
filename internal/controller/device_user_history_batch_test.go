package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestDeviceUserLargeHistoryBoundsBanQueriesAndPreservesRows(t *testing.T) {
	db := newDeviceUserTestDB(t, true)
	owner := seedDeviceUserUser(t, db, "history-batch-owner", 0, -1)
	other := seedDeviceUserUser(t, db, "history-batch-other", 0, -1)
	const bindingCount = 1101
	now := time.Now().UTC().Truncate(time.Second)
	removedAt := now.Add(-time.Minute)
	bindings := make([]entity.AccountDeviceBinding, bindingCount)
	for i := range bindings {
		bindings[i] = entity.AccountDeviceBinding{UserID: owner.ID, DeviceID: fmt.Sprintf("extension:history-fixture-%04d", i), FirstSeenAt: now, LastSeenAt: now}
	}
	bindings[4].RevokedAt = &removedAt
	if err := db.CreateInBatches(&bindings, 30).Error; err != nil {
		t.Fatal(err)
	}
	seedDeviceUserBinding(t, db, other.ID, "extension:another-account-only", "", now, "", nil)
	blocks := []entity.UserDeviceBlock{
		{UserID: owner.ID, DeviceID: "extension:orphan-z"},
		{UserID: owner.ID, DeviceID: "extension:orphan-a"},
		{UserID: owner.ID, DeviceID: bindings[2].DeviceID},
	}
	if err := db.Create(&blocks).Error; err != nil {
		t.Fatal(err)
	}
	expired := now.Add(-time.Second)
	for _, fixture := range []struct {
		deviceID string
		expires  *time.Time
	}{
		{bindings[0].DeviceID, nil}, {bindings[bindingCount-1].DeviceID, nil}, {blocks[0].DeviceID, nil}, {bindings[3].DeviceID, &expired},
	} {
		rule := entity.BlacklistEntry{Kind: service.BlacklistKindDevice, Pattern: fixture.deviceID,
			ValueHash: service.BlacklistPatternHashHex(fixture.deviceID), Enabled: true, ExpiresAt: fixture.expires}
		if err := db.Create(&rule).Error; err != nil {
			t.Fatal(err)
		}
	}
	var boundCounts []int
	if err := db.Callback().Query().After("gorm:query").Register("test:device-history-query-bounds", func(tx *gorm.DB) {
		if tx.Statement.Table == entity.TableNameBlacklistEntry && strings.Contains(tx.Statement.SQL.String(), "value_hash IN") {
			boundCounts = append(boundCounts, len(tx.Statement.Vars))
		}
	}); err != nil {
		t.Fatal(err)
	}
	response, envelope := doDeviceUser(t, deviceUserRouter(owner), http.MethodGet, fmt.Sprintf("/api/user/devices?userId=%d", other.ID), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", response.Code, response.Body)
	}
	if len(boundCounts) != 3 {
		t.Fatalf("expected 3 blacklist queries, got parameter counts %v", boundCounts)
	}
	var devicesQueried int
	for _, count := range boundCounts {
		if count > 502 {
			t.Fatalf("too many query parameters: %v", boundCounts)
		}
		devicesQueried += count - 2 // kind and enabled
	}
	if devicesQueried != bindingCount+2 {
		t.Fatalf("every device should be looked up once, got %d", devicesQueried)
	}
	items := deviceUserItems(t, envelope)
	if len(items) != bindingCount+2 || envelope.Data["total"] != float64(bindingCount+2) || envelope.Data["active"] != float64(bindingCount-4) ||
		envelope.Data["removed"] != float64(1) || envelope.Data["blocked"] != float64(5) {
		t.Fatalf("unexpected history counts: got %d rows and total/active/removed/blocked = %v/%v/%v/%v", len(items),
			envelope.Data["total"], envelope.Data["active"], envelope.Data["removed"], envelope.Data["blocked"])
	}
	byDevice := make(map[string]map[string]any, len(items))
	for _, item := range items {
		byDevice[item["deviceId"].(string)] = item
	}
	if items[0]["deviceId"] != bindings[bindingCount-1].DeviceID || items[bindingCount-1]["deviceId"] != bindings[4].DeviceID ||
		items[bindingCount]["deviceId"] != blocks[1].DeviceID || items[bindingCount+1]["deviceId"] != blocks[0].DeviceID {
		t.Fatal("list ordering changed")
	}
	if byDevice[bindings[0].DeviceID]["globallyBlocked"] != true || byDevice[bindings[bindingCount-1].DeviceID]["globallyBlocked"] != true ||
		byDevice[bindings[3].DeviceID]["status"] != "active" || byDevice["extension:another-account-only"] != nil {
		t.Fatal("global ban lookup or own-account isolation changed")
	}
	if items[bindingCount]["blockOnly"] != true || items[bindingCount]["blockId"] != float64(blocks[1].ID) ||
		items[bindingCount+1]["globallyBlocked"] != true || items[bindingCount+1]["blockId"] != float64(0) {
		t.Fatal("orphan unblock permissions changed")
	}
}
