package tikuindex

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestProjectionCheckpointValidatesSequenceAndShard(t *testing.T) {
	// Same number of documents, a different index or a different operation.
	for _, tc := range []struct {
		id         string
		max, local int
		want       string
	}{
		{"A", 7, 7, "A:7"}, {"A", 8, 8, "A:8"}, {"B", 7, 7, "B:7"}, {"A", 9, 8, ""},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path != "/tiku-test/_stats/docs" || req.URL.Query().Get("level") != "shards" {
				t.Error("wrong projection request")
			}
			fmt.Fprintf(w, `{"_shards":{"total":1,"successful":1,"failed":0},"indices":{"tiku-test-version":{"uuid":%q,"primaries":{"docs":{"count":1}},"shards":{"0":[{"routing":{"primary":true},"seq_no":{"max_seq_no":%d,"local_checkpoint":%d}}]}}}}`, tc.id, tc.max, tc.local)
		}))
		i := index{addr: s.URL, client: s.Client(), alias: "tiku-test"}
		state, err := i.readProjection(t.Context(), i.alias)
		s.Close()
		if tc.want == "" {
			if err == nil {
				t.Error("incomplete primary was accepted")
			}
		} else if err != nil || state.checkpoint() != tc.want || state.count != 1 {
			t.Fatalf("wrong checkpoint %+v %v", state, err)
		}
	}
}

func TestProjectionAcknowledgementIsAtomic(t *testing.T) {
	d := fixture(t)
	if _, err := InstallOutbox(d); err != nil {
		t.Fatal(err)
	}
	i := index{db: d}
	var marker entity.SystemSetting
	if err := d.Where(map[string]any{"key": pendingRebuild}).Take(&marker).Error; err != nil {
		t.Fatal(err)
	}
	if err := i.acknowledgeRebuild(projectionState{indexID: "a", seq: 3}, &marker.Value); err != nil {
		t.Fatal(err)
	}
	event := change{Kind: "tiku", RowID: 12}
	if err := d.Create(&event).Error; err != nil {
		t.Fatal(err)
	}
	if err := d.Exec("CREATE TRIGGER fail_ack BEFORE UPDATE ON system_settings BEGIN SELECT RAISE(ABORT,'synthetic'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := i.acknowledge(projectionState{indexID: "a", seq: 4}, []int64{event.ID}); err == nil {
		t.Fatal("failed transaction reported success")
	}
	var row entity.SystemSetting
	if err := d.Where(map[string]any{"key": checkpointKey}).Take(&row).Error; err != nil || row.Value != "a:3" {
		t.Fatal("checkpoint advanced")
	}
	if err := d.First(&change{}, event.ID).Error; err != nil {
		t.Fatal("pending event was lost")
	}
}

func TestRealElasticsearchRestoreRetainsSQLQuestion(t *testing.T) {
	file := os.Getenv("TIKU_TEST_ES_PASSWORD_FILE")
	if file == "" {
		t.Skip("isolated Elasticsearch not configured")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	d := fixture(t)
	if err = d.Create(&entity.Tiku{ID: 1, Question: "恢复前原题", Hash: "same"}).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wait := func(d *gorm.DB, query string) string {
		t.Helper()
		for until := time.Now().Add(45 * time.Second); time.Now().Before(until); {
			if ids, ok := CandidateIDs(ctx, d, query, "tiku", true); ok && len(ids) == 1 && ids[0] == 1 {
				var row entity.SystemSetting
				if e := d.Where(map[string]any{"key": checkpointKey}).Take(&row).Error; e != nil {
					t.Fatal(e)
				}
				return strings.Split(row.Value, ":")[0]
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("expected indexed question missing", State(d))
		return ""
	}
	stop := StartLocalFixture(t, d, string(b))
	original := wait(d, "恢复前原题")
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err = d.Exec("VACUUM INTO ?", backup).Error; err != nil {
		t.Fatal(err)
	}
	if err = d.Model(&entity.Tiku{}).Where("id=?", 1).Update("question", "后来更改内容").Error; err != nil {
		t.Fatal(err)
	}
	if wait(d, "后来更改内容") != original {
		t.Fatal("ordinary updates must not rebuild the entire projection")
	}
	stop()
	// Restarting unchanged must reuse the existing projection.
	stop = StartLocalFixture(t, d, string(b))
	if wait(d, "后来更改内容") != original {
		t.Fatal("ordinary restart rebuilt a current index")
	}
	stop()
	restored, err := gorm.Open(sqlite.Open(backup), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := restored.DB()
	t.Cleanup(func() { pool.Close() })
	StartLocalFixture(t, restored, string(b))
	if wait(restored, "恢复前原题") == original {
		t.Fatal("stale projection was reused after SQL restore")
	}
	if ids, ok := CandidateIDs(ctx, restored, "后来更改内容", "tiku", true); !ok || len(ids) != 0 {
		t.Fatal("stale document found")
	}
}
