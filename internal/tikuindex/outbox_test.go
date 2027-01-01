package tikuindex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func markerValue(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var marker entity.SystemSetting
	if err := db.Where(map[string]any{"key": pendingRebuild}).Take(&marker).Error; err != nil {
		t.Fatal(err)
	}
	return marker.Value
}

func TestOutboxRepairsMissingOnly(t *testing.T) {
	d := fixture(t)
	if _, err := InstallOutbox(d); err != nil {
		t.Fatal(err)
	}
	var existing int64
	if err := d.Raw("SELECT rowid FROM sqlite_master WHERE name='tiku_es_tiku_insert'").Scan(&existing).Error; err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tiku_es_tiku_delete", "tiku_es_evidence_update"} {
		if err := d.Exec("DROP TRIGGER " + name).Error; err != nil {
			t.Fatal(err)
		}
	}
	prior := markerValue(t, d)
	if installed, err := InstallOutbox(d); err != nil || !installed {
		t.Fatal("partial repair", installed, err)
	}
	if got := markerValue(t, d); got == prior {
		t.Fatal("repair did not renew work across existing rebuild")
	}
	var after int64
	if err := d.Raw("SELECT rowid FROM sqlite_master WHERE name='tiku_es_tiku_insert'").Scan(&after).Error; err != nil || existing != after {
		t.Fatal("existing trigger was replaced", existing, after, err)
	}
	if installed, err := InstallOutbox(d); err != nil || installed {
		t.Fatal("healthy trigger set is not a no-op", installed, err)
	}
}

func TestOutboxRetainsConflictingObjects(t *testing.T) {
	for _, tc := range []struct {
		name, ddl string
		want      error
	}{
		{"trigger", "CREATE TRIGGER tiku_es_tiku_insert AFTER INSERT ON tiku BEGIN SELECT 1; END", errOutboxConflict},
		{"queue", "CREATE TABLE tiku_index_changes (id INTEGER PRIMARY KEY AUTOINCREMENT)", errQueueConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture(t)
			if err := d.Exec(tc.ddl).Error; err != nil {
				t.Fatal(err)
			}
			got, err := InstallOutbox(d)
			if got || !errors.Is(err, tc.want) {
				t.Fatal("accepted conflicting object", got, err)
			}
			if markerValue(t, d) == "" {
				t.Fatal("conflict did not leave durable fallback")
			}
			var count int
			if err := d.Raw("SELECT count(*) FROM sqlite_master WHERE sql=?", tc.ddl).Scan(&count).Error; err != nil || count != 1 {
				t.Fatal("conflicting object was changed", count, err)
			}
			if err := d.Raw("SELECT count(*) FROM sqlite_master WHERE name='tiku_es_tiku_update'").Scan(&count).Error; err != nil || count != 0 {
				t.Fatal("added triggers when another object was incompatible", count, err)
			}
		})
	}
}

func TestCaptureErrorExplainsBinlogWithoutServerDetails(t *testing.T) {
	for code, want := range map[uint16]string{1419: "二进制日志", 1142: "TRIGGER", 1227: "权限"} {
		original := &mysql.MySQLError{Number: code, Message: "private connection and SQL parameters"}
		got := captureError("创建索引触发器", original)
		if !strings.Contains(got.Error(), want) || strings.Contains(got.Error(), "private") || !errors.Is(got, original) {
			t.Fatal(code, got)
		}
	}
}

func TestReadyProjectionRepairsTriggerAndRebuildsGap(t *testing.T) {
	d := fixture(t)
	if _, err := InstallOutbox(d); err != nil {
		t.Fatal(err)
	}
	i := index{db: d, alias: "tiku-repair-fixture"}
	initialMarker := markerValue(t, d)
	if err := i.acknowledgeRebuild(projectionState{indexID: "original", seq: -1}, &initialMarker); err != nil {
		t.Fatal(err)
	}
	if err := i.checkCapture(); err != nil {
		t.Fatal(err)
	}
	i.report("ready", "")
	pool, _ := d.DB()
	instances.Store(pool, &i)
	t.Cleanup(func() { instances.Delete(pool) })

	var indexName string
	var rebuilt bool
	var mu sync.Mutex
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		switch {
		case r.Method == "PUT" && strings.HasPrefix(path, "/"+i.alias+"-"):
			indexName = strings.TrimPrefix(path, "/")
			var marker entity.SystemSetting
			if err := d.Where(map[string]any{"key": pendingRebuild}).Take(&marker).Error; err != nil ||
				i.status.Load().State == "ready" || marker.Value == "" {
				t.Error("started rebuild without durable fallback", err)
			}
		case r.Method == "POST" && path == "/"+indexName+"/_bulk":
			payload, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(payload), "evidence-1") || !strings.Contains(string(payload), "漏写的题库证据") {
				t.Errorf("rebuild missed uncaptured write %s %v", payload, err)
			}
			fmt.Fprint(w, `{"items":[{"index":{"status":201}}]}`)
		case r.Method == "POST" && path == "/"+indexName+"/_refresh":
			fmt.Fprint(w, `{"_shards":{"successful":1,"failed":0}}`)
		case r.Method == "GET" && path == "/_alias/"+i.alias:
			fmt.Fprintf(w, `{%q:{}}`, i.alias+"-old")
		case r.Method == "POST" && path == "/_aliases":
			rebuilt = true
		case r.Method == "DELETE" && path == "/"+i.alias+"-old":
		case r.Method == "GET" && path == "/"+i.alias+"/_stats/docs" && rebuilt:
			fmt.Fprintf(w, `{"_shards":{"total":1,"successful":1,"failed":0},"indices":{%q:{"uuid":"rebuilt","primaries":{"docs":{"count":1}},"shards":{"0":[{"routing":{"primary":true},"seq_no":{"max_seq_no":0,"local_checkpoint":0}}]}}}}`, indexName)
		case r.Method == "POST" && path == "/"+i.alias+"/_search":
			if rebuilt {
				fmt.Fprint(w, `{"_shards":{"successful":1},"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"row_id":1}}]}}`)
			} else {
				fmt.Fprint(w, `{"_shards":{"successful":1},"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	i.addr, i.client = s.URL, s.Client()

	if ids, ok := CandidateIDs(t.Context(), d, "题库证据", "evidence", true); !ok || len(ids) != 0 {
		t.Fatal("initial index not ready", ids, ok)
	}
	if e := d.Exec("DROP TRIGGER tiku_es_evidence_insert").Error; e != nil {
		t.Fatal(e)
	}
	if e := d.Create(&entity.TikuAnswerEvidence{Question: "漏写的题库证据", EvidenceKey: "repair-gap"}).Error; e != nil {
		t.Fatal(e)
	}
	var pending int64
	if e := d.Model(&change{}).Count(&pending).Error; e != nil || pending != 0 {
		t.Fatal("test did not produce an uncaptured write", pending, e)
	}
	// The next scheduled sync on the existing worker must repair and rebuild.
	i.nextCaptureCheck = time.Now().Add(-time.Second)
	if err := i.sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	i.report("ready", "")
	if e := d.Model(&entity.SystemSetting{}).Where(map[string]any{"key": pendingRebuild}).Count(&pending).Error; e != nil || pending != 0 {
		t.Fatal("successful rebuild did not retire marker", pending, e)
	}
	if ids, ok := CandidateIDs(t.Context(), d, "题库证据", "evidence", true); !ok || len(ids) != 1 || ids[0] != 1 {
		t.Fatal("repaired projection missed gap", ids, ok)
	}
}

func TestCandidateFallbackOnDurableMarkerDuringSearch(t *testing.T) {
	d := fixture(t)
	if _, err := InstallOutbox(d); err != nil {
		t.Fatal(err)
	}
	i := index{db: d, alias: "tiku-candidate"}
	marker := markerValue(t, d)
	if err := i.acknowledgeRebuild(projectionState{indexID: "first", seq: 1}, &marker); err != nil {
		t.Fatal(err)
	}
	i.report("ready", "")
	pool, _ := d.DB()
	instances.Store(pool, &i)
	t.Cleanup(func() { instances.Delete(pool) })
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := markCaptureRebuild(d); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"_shards":{"successful":1},"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`)
	}))
	t.Cleanup(s.Close)
	i.addr, i.client = s.URL, s.Client()
	if _, ok := CandidateIDs(context.Background(), d, "题库证据", "evidence", true); ok {
		t.Fatal("candidate query served results across a new rebuild request")
	}
	if err := i.acknowledgeRebuild(projectionState{indexID: "stale", seq: 1}, &marker); !errors.Is(err, errRebuildChanged) {
		t.Fatal("stale rebuild acknowledged concurrent repair", err)
	}
	if got := markerValue(t, d); got == marker {
		t.Fatal("new marker was not retained")
	}
	if _, ok := CandidateIDs(t.Context(), d, "题库证据", "evidence", true); ok {
		t.Fatal("ready status bypassed the durable marker")
	}
}
