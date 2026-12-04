package registry

import (
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestSeedDefaultUserLevelsSingleUnlimited(t *testing.T) {
	db := newRiskMigrationTestDB(t)
	if err := db.AutoMigrate(&entity.UserLevel{}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		seedDefaultUserLevels(db)
	}
	var levels []entity.UserLevel
	if err := db.Find(&levels).Error; err != nil {
		t.Fatal(err)
	}
	if len(levels) != 1 {
		t.Fatalf("fresh database has %d default levels; want one", len(levels))
	}
	level := levels[0]
	if level.Name != "基础会员" || level.Rank != 1 || !level.Enabled ||
		level.MinRechargeTotal != 0 || level.MinConsumptionTotal != 0 || level.DeviceLimit != 0 {
		t.Fatalf("wrong baseline level: %+v", level)
	}
}

func TestSeedDefaultUserLevelsKeepsExistingSettings(t *testing.T) {
	db := newRiskMigrationTestDB(t)
	if err := db.AutoMigrate(&entity.UserLevel{}); err != nil {
		t.Fatal(err)
	}
	legacy := entity.UserLevel{Name: "已有等级", Rank: 2, Enabled: true, MinRechargeTotal: 50, MinConsumptionTotal: 20, DeviceLimit: 3}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	seedDefaultUserLevels(db)
	var levels []entity.UserLevel
	if err := db.Find(&levels).Error; err != nil {
		t.Fatal(err)
	}
	if len(levels) != 1 || levels[0].ID != legacy.ID || levels[0].Name != legacy.Name ||
		levels[0].Rank != 2 || levels[0].MinRechargeTotal != 50 || levels[0].MinConsumptionTotal != 20 || levels[0].DeviceLimit != 3 {
		t.Fatalf("existing level changed: %+v", levels)
	}
}
