package service

import (
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

func TestScriptVersionConcurrentPublishAcceptsSameLabel(t *testing.T) {
	dsn := util.SQLiteProductionDSN(filepath.Join(t.TempDir(), "releases.db"))
	open := func() *gorm.DB {
		t.Helper()
		db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		conn, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return db
	}
	first, second := open(), open()
	if err := first.AutoMigrate(&entity.SystemSetting{}, &entity.ScriptVersion{}, &entity.UserScript{}); err != nil {
		t.Fatal(err)
	}
	admin := entity.User{ID: 100, Role: "admin"}
	type pubResult struct {
		row entity.ScriptVersion
		err error
	}
	concurrent := func(p1, p2 string, sameLane bool) [2]pubResult {
		t.Helper()
		start := make(chan struct{})
		done := [2]chan pubResult{make(chan pubResult, 1), make(chan pubResult, 1)}
		for i, db := range []*gorm.DB{first, second} {
			go func() {
				<-start
				label := "6.0"
				row, err := UploadScriptVersionWithDB(db, admin, label, "fixture.exe", []byte([]string{p1, p2}[i]), i == 0 || sameLane)
				done[i] <- pubResult{row, err}
			}()
		}
		close(start)
		return [2]pubResult{<-done[0], <-done[1]}
	}
	firstPublish := concurrent("MZsame", "MZsame", true)
	if a, b := firstPublish[0], firstPublish[1]; a.err != nil || b.err != nil || a.row.ID <= 0 || b.row.ID <= 0 || a.row.ID == b.row.ID {
		t.Fatalf("simultaneous identical uploads must get distinct releases: %+v, %+v", a, b)
	}
	secondPublish := concurrent("MZdifferent", "MZsame", false)
	for _, attempt := range secondPublish {
		if attempt.err != nil {
			t.Fatalf("different bytes and lane must both publish: %+v", attempt)
		}
	}
	var rows []entity.ScriptVersion
	if err := first.Order("id DESC").Find(&rows).Error; err != nil || len(rows) != 4 {
		t.Fatalf("want four immutable releases: %+v, err=%v", rows, err)
	}
	seen := map[bool]bool{}
	for _, row := range rows {
		if row.Version != "6.0" || row.IsCurrent == seen[row.NativeLeaseProtocol] {
			t.Fatalf("only the latest ID in each lane must be current: %+v", row)
		}
		seen[row.NativeLeaseProtocol] = true
	}
}
