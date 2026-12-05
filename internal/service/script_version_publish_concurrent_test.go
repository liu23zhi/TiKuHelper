package service

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

func TestScriptVersionConcurrentPublishResolvesEquivalentLabels(t *testing.T) {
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
				label := []string{"6.0", "6.0.0"}[i]
				row, err := UploadScriptVersionWithDB(db, admin, label, "fixture.exe", []byte([]string{p1, p2}[i]), i == 0 || sameLane)
				done[i] <- pubResult{row, err}
			}()
		}
		close(start)
		return [2]pubResult{<-done[0], <-done[1]}
	}
	firstPublish := concurrent("MZsame", "MZsame", true)
	if a, b := firstPublish[0], firstPublish[1]; a.err != nil || b.err != nil || a.row.ID <= 0 || a.row.ID != b.row.ID {
		t.Fatalf("simultaneous identical first uploads must return one release: %+v, %+v", a, b)
	}
	pinned := firstPublish[0].row
	retries := concurrent("MZdifferent", "MZsame", false)
	for _, attempt := range retries {
		if !errors.Is(attempt.err, ErrScriptVersionConflict) {
			t.Fatalf("different bytes and wrong lane must both be rejected: %+v", attempt)
		}
	}
	var rows []entity.ScriptVersion
	if err := first.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].ID != pinned.ID || !rows[0].IsCurrent || rows[0].SHA256 != pinned.SHA256 {
		t.Fatalf("concurrent conflict mutated or duplicated the original release: %+v, err=%v", rows, err)
	}
}
