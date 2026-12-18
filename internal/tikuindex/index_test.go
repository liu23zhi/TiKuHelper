package tikuindex

import (
	"context"
	"fmt"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fixture(t *testing.T) *gorm.DB {
	t.Helper()
	db, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "index.db")), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	sqlDb, _ := db.DB()
	sqlDb.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDb.Close() })
	if e = db.AutoMigrate(&entity.SystemSetting{}, &entity.Tiku{}, &entity.TikuAnswerEvidence{}); e != nil {
		t.Fatal(e)
	}
	return db
}
func TestIndexOutboxTransaction(t *testing.T) {
	d := fixture(t)
	if created, e := InstallOutbox(d); e != nil || !created {
		t.Fatal(created, e)
	}
	if created, e := InstallOutbox(d); e != nil || created {
		t.Fatal(created, e)
	}
	q := &entity.Tiku{Question: "单元测试", Hash: "test"}
	tx := d.Begin()
	if err := tx.Create(q).Error; err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	var n int64
	if d.Model(&change{}).Count(&n).Error != nil || n != 0 {
		t.Fatal("outbox leaked rolled back writes")
	}
	if d.Create(q).Error != nil || d.Delete(q).Error != nil || d.Unscoped().Delete(q).Error != nil {
		t.Fatal("write failed")
	}
	if d.Model(&change{}).Count(&n).Error != nil || n != 3 {
		t.Fatal("expected insert, archive, delete", n)
	}
}
func TestRealElasticsearchProjection(t *testing.T) {
	file := os.Getenv("TIKU_TEST_ES_PASSWORD_FILE")
	if file == "" {
		t.Skip("isolated local Elasticsearch fixture not configured")
	}
	b, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	d := fixture(t)
	batch := make([]entity.Tiku, 0, 4000)
	for n := 1; n <= 4000; n++ {
		question := fmt.Sprintf("高等数学课程 第 %d 讲 基础计算原理及证明", n)
		if n == 333 {
			question = "基本事件概率的计算与验证"
		}
		batch = append(batch, entity.Tiku{ID: int32(n), Question: question, Hash: fmt.Sprint(n), Options: "[]", Answer: "[]"})
	}
	if err := d.CreateInBatches(batch, 250).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	StartLocalFixture(t, d, string(b))
	wait := func() {
		t.Helper()
		for until := time.Now().Add(45 * time.Second); time.Now().Before(until); {
			if State(d).State == "ready" {
				if _, ok := CandidateIDs(ctx, d, "基本事件概率", "tiku", true); ok {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal(State(d))
	}
	wait()
	ids, ok := CandidateIDs(ctx, d, "基本事件概率", "tiku", true)
	if !ok || len(ids) != 1 || ids[0] != 333 {
		t.Fatal("bad initial retrieval", ids, ok)
	}
	t.Log("initial index ready", State(d))
	for _, complete := range []bool{false, true} {
		if _, ok = CandidateIDs(ctx, d, "基本事件概率的计算", "tiku", complete); !ok {
			t.Fatal("missing search", complete)
		}
	}
	if err := d.Delete(&batch[332]).Error; err != nil {
		t.Fatal(err)
	}
	if _, ok := CandidateIDs(ctx, d, "基本事件概率", "tiku", true); ok {
		t.Fatal("dirty results visible")
	}
	wait()
	ids, ok = CandidateIDs(ctx, d, "基本事件概率", "tiku", true)
	if !ok || len(ids) != 0 {
		t.Fatal("archived row returned", ids, ok)
	}
	if err := d.Create(&entity.TikuAnswerEvidence{Question: "概率论据", EvidenceKey: "unique"}).Error; err != nil {
		t.Fatal(err)
	}
	wait()
	ids, ok = CandidateIDs(ctx, d, "概率论据", "evidence", false)
	if !ok || len(ids) != 1 {
		t.Fatal("evidence missing")
	}
}

func TestMissingTriggersKeepRebuildPendingWhenOffline(t *testing.T) {
	d := fixture(t)
	i := index{db: d, addr: "http://127.0.0.1:0", client: http.DefaultClient}
	for range 2 {
		if err := i.sync(context.Background()); err == nil {
			t.Fatal("missing rebuild")
		}
		var n int64
		if err := d.Model(&entity.SystemSetting{}).Where(map[string]any{"key": pendingRebuild}).Count(&n).Error; err != nil || n != 1 {
			t.Fatal("missing durable marker", n, err)
		}
	}
}
