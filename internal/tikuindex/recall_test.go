package tikuindex_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/tikuindex"
	"github.com/itihey/tikuAdapter/pkg/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRealElasticsearchRecallAndLatency(t *testing.T) {
	file := os.Getenv("TIKU_TEST_ES_PASSWORD_FILE")
	if file == "" {
		t.Skip("isolated local Elasticsearch fixture not configured")
	}
	b, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	db, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "bench.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		t.Fatal(e)
	}
	sqlDb, _ := db.DB()
	sqlDb.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDb.Close() })
	if e = db.AutoMigrate(&entity.SystemSetting{}, &entity.Tiku{}, &entity.TikuAnswerEvidence{}); e != nil {
		t.Fatal(e)
	}
	batch := make([]entity.Tiku, 0, 20000)
	for n := 1; n <= 20000; n++ {
		question := fmt.Sprintf("高等数学课程 第 %d 讲 基础计算原理及证明", n)
		if n == 333 {
			question = "概率论基本事件的定义和证明方法"
		}
		if n == 334 {
			question = "概率论基本事件的定义和证明方法不正确"
		}
		batch = append(batch, entity.Tiku{ID: int32(n), Type: 4, Question: question, Hash: fmt.Sprint(n), Options: "[]", Answer: fmt.Sprintf("[\"答案%d\"]", n)})
	}
	if e = db.CreateInBatches(batch, 250).Error; e != nil {
		t.Fatal(e)
	}
	tool := search.NewDBTikuSearchTool(db)
	ctx := context.Background()
	measure := func(label string, run func()) {
		start := time.Now()
		run()
		cold := time.Since(start)
		times := make([]time.Duration, 40)
		for j := range times {
			began := time.Now()
			run()
			times[j] = time.Since(began)
		}
		sort.Slice(times, func(a, b int) bool { return times[a] < times[b] })
		t.Logf("%s first=%v p50=%v p95=%v", label, cold, times[19], times[37])
	}
	for _, es := range []bool{false, true} {
		label := "SQL"
		if es {
			label = "ES"
			began := time.Now()
			tikuindex.StartLocalFixture(t, db, string(b))
			for time.Since(began) < time.Minute && tikuindex.State(db).State != "ready" {
				time.Sleep(100 * time.Millisecond)
			}
			if tikuindex.State(db).State != "ready" {
				t.Fatal(tikuindex.State(db))
			}
			t.Log("built", tikuindex.State(db).Indexed, time.Since(began))
		}
		measure(label+" fuzzy", func() {
			r, e := tool.SearchTiku(ctx, model.SearchRequest{Question: "概率论基本事件的定义和证明方法。", Type: 4})
			if e != nil || r.MatchKind != "fuzzy" || len(r.Candidates) == 0 || r.Candidates[0].Answers[0] != "答案333" {
				t.Fatal(e, r)
			}
		})
		measure(label+" admin", func() {
			var rows []entity.Tiku
			q := db.Where("question LIKE ?", "%概率论基本事件%")
			if es {
				ids, ok := tikuindex.CandidateIDs(ctx, db, "概率论基本事件", "tiku", true)
				if !ok {
					t.Fatal("unexpected SQL fallback")
				}
				q = q.Where("id in ?", ids)
			}
			var n int64
			if q.Model(&entity.Tiku{}).Count(&n).Error != nil || n != 2 || q.Order("id desc").Limit(10).Find(&rows).Error != nil || len(rows) != 2 {
				t.Fatal("filter lost records", n)
			}
		})
	}
}
