// The projection contains no answers. Every candidate is reloaded from SQL.
package tikuindex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

type Status struct {
	State   string `json:"state"`
	Indexed int64  `json:"indexed"`
	Pending int64  `json:"pending"`
	Error   string `json:"error,omitempty"`
}

type index struct {
	db                    *gorm.DB
	client                *http.Client
	addr, password, alias string
	status                atomic.Pointer[Status]
	count                 atomic.Int64
	nextCaptureCheck      time.Time
	captureCheckErr       error
}

var instances sync.Map
var errUnavailable = errors.New("索引服务不可用")

type object = map[string]any
type document struct {
	ID       int64  `json:"row_id"`
	Question string `json:"question"`
	Kind     string `json:"kind"`
}

func lookup(db *gorm.DB) *index {
	if db == nil {
		return nil
	}
	sqlDB, e := db.DB()
	if e != nil {
		return nil
	}
	value, _ := instances.Load(sqlDB)
	idx, _ := value.(*index)
	return idx
}
func State(db *gorm.DB) Status {
	if i := lookup(db); i != nil {
		if status := i.status.Load(); status != nil {
			return *status
		}
	}
	return Status{State: "disabled"}
}

func Start(ctx context.Context, db *gorm.DB) func() {
	if os.Getenv("TIKU_BUNDLED") != "1" {
		return func() {}
	}
	secret, e := os.ReadFile("/run/tiku-gateway/elastic.password")
	if e != nil || len(secret) != 43 {
		logger.SysWarn("搜索索引未就绪，继续使用数据库")
		return func() {}
	}
	return start(ctx, db, "http://127.0.0.1:9200", string(secret))
}
func start(parent context.Context, db *gorm.DB, addr, password string) func() {
	pool, err := db.DB()
	if err != nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(dbqueue.WithPriority(parent, dbqueue.PriorityLow))
	backgroundDB := db.Session(&gorm.Session{Context: ctx, Logger: db.Logger.LogMode(gormlogger.Warn)})
	i := &index{db: backgroundDB, addr: addr, password: password, client: &http.Client{
		Timeout: 20 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	i.status.Store(&Status{State: "building"})
	instances.Store(pool, i)
	done := make(chan struct{})
	go func() { defer close(done); i.run(ctx) }()
	return func() { cancel(); <-done; instances.CompareAndDelete(pool, i); i.client.CloseIdleConnections() }
}
func (i *index) report(state, msg string) {
	var pending int64
	if e := quietCaptureDB(i.db).Model(&change{}).Count(&pending).Error; e != nil {
		pending = -1
	}
	next := Status{State: state, Indexed: i.count.Load(), Pending: pending, Error: msg}
	if prev := i.status.Load(); prev == nil || *prev != next {
		i.status.Store(&next)
	}
}
func (i *index) run(ctx context.Context) {
	for ctx.Err() == nil {
		err := i.sync(ctx)
		pause := time.Second
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			prev := i.status.Load()
			if prev == nil || prev.State != "fallback" || prev.Error != err.Error() {
				logger.SysWarn("搜索索引已回退到数据库（" + err.Error() + "）")
			}
			i.report("fallback", err.Error())
			pause = 5 * time.Second
		} else {
			i.report("ready", "")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func (i *index) request(ctx context.Context, method, path string, body any, out any) error {
	var payload io.Reader
	typ := "application/json"
	if bulk, ok := body.(*bytes.Buffer); ok {
		payload = bulk
		typ = "application/x-ndjson"
	} else if body != nil {
		data, e := json.Marshal(body)
		if e != nil {
			return errUnavailable
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, i.addr+"/"+path, payload)
	if err != nil {
		return errUnavailable
	}
	req.SetBasicAuth("tiku", i.password)
	req.Header.Set("Content-Type", typ)
	res, err := i.client.Do(req)
	if err != nil {
		return errUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return errMissing
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("索引服务 HTTP %d", res.StatusCode)
	}
	r := io.LimitReader(res.Body, 8<<20)
	if out == nil {
		_, err = io.Copy(io.Discard, r)
	} else {
		err = json.NewDecoder(r).Decode(out)
	}
	if err != nil {
		return errUnavailable
	}
	return nil
}

var errMissing = errors.New("索引暂不存在")

func (i *index) initialize() error {
	row := entity.SystemSetting{Key: "tiku_index_namespace_v1", Value: uuid.NewString()}
	if e := i.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; e != nil {
		return errUnavailable
	}
	row.ID = 0
	if e := i.db.Where(map[string]any{"key": row.Key}).First(&row).Error; e != nil {
		return errUnavailable
	}
	id, e := uuid.Parse(row.Value)
	if e != nil {
		return errUnavailable
	}
	i.alias = "tiku-" + id.String()
	return nil
}

const captureCheckInterval = 30 * time.Second

func (i *index) pauseCandidates() {
	if prev := i.status.Load(); prev != nil && prev.State == "ready" {
		i.status.Store(&Status{State: "building", Indexed: i.count.Load(), Pending: -1})
	}
}

func (i *index) checkCapture() error {
	if time.Now().Before(i.nextCaptureCheck) {
		return i.captureCheckErr
	}
	db := quietCaptureDB(i.db)
	_, i.captureCheckErr = maintainCapture(db, db, "", i.pauseCandidates)
	i.nextCaptureCheck = time.Now().Add(captureCheckInterval)
	if i.captureCheckErr != nil {
		i.pauseCandidates()
	}
	return i.captureCheckErr
}

func (i *index) sync(ctx context.Context) error {
	if err := i.checkCapture(); err != nil {
		return err
	}
	if i.alias == "" {
		if err := i.initialize(); err != nil {
			return err
		}
	}
	state, err := i.reconcile(ctx)
	if err != nil {
		return err
	}
	for ctx.Err() == nil {
		// Continuous queue traffic must not postpone a scheduled catalog check.
		if !time.Now().Before(i.nextCaptureCheck) {
			if err := i.checkCapture(); err != nil {
				return err
			}
			state, err = i.reconcile(ctx)
			if err != nil {
				return err
			}
		}
		var changes []change
		if e := i.db.Order("id").Limit(500).Find(&changes).Error; e != nil {
			return errors.New("读取增量队列失败")
		}
		if len(changes) == 0 {
			return nil
		}
		i.report("syncing", "")
		keys := make([]int64, 0, len(changes))
		var bulk bytes.Buffer
		expected := 0
		for _, source := range tables {
			ids := map[int64]bool{}
			for _, c := range changes {
				if c.Kind == source.kind {
					ids[c.RowID] = true
					keys = append(keys, c.ID)
				}
			}
			if len(ids) == 0 {
				continue
			}
			pending := make([]int64, 0, len(ids))
			for id := range ids {
				pending = append(pending, id)
			}
			expected += len(ids)
			var docs []document
			if e := rows(i.db, source.table).Where("id IN ?", pending).Find(&docs).Error; e != nil {
				return errUnavailable
			}
			for _, doc := range docs {
				appendChange(&bulk, source.kind, doc, false)
				delete(ids, doc.ID)
			}
			for id := range ids {
				appendChange(&bulk, source.kind, document{ID: id}, true)
			}
		}
		if len(keys) != len(changes) {
			return errors.New("索引队列存在未知记录")
		}
		if e := i.bulk(ctx, i.alias+"/_bulk?refresh=wait_for&require_alias=true", &bulk, expected); e != nil {
			return e
		}
		next, err := i.readProjection(ctx, i.alias)
		if err != nil || next.indexID != state.indexID || next.seq <= state.seq {
			return errUnavailable
		}
		if err := i.acknowledge(next, keys); err != nil {
			return err
		}
		state = next
	}
	return ctx.Err()
}
func rows(db *gorm.DB, table string) *gorm.DB {
	q := db.Table(table).Select("id,question")
	if table == "tiku" {
		q = q.Where("deleted_at IS NULL")
	}
	return q
}
func appendChange(out *bytes.Buffer, kind string, doc document, deleted bool) {
	op := "index"
	if deleted {
		op = "delete"
	}
	enc := json.NewEncoder(out)
	_ = enc.Encode(object{op: object{"_id": kind + "-" + strconv.FormatInt(doc.ID, 10)}})
	if !deleted {
		doc.Kind = kind
		doc.Question = normalize(doc.Question)
		_ = enc.Encode(doc)
	}
}
func normalize(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(util.FullWidthStrToHalfWidthStr(value))), " ")
}
func (i *index) bulk(ctx context.Context, path string, b *bytes.Buffer, expected int) error {
	var resp struct {
		Errors bool
		Items  []map[string]struct {
			Status int
			Result string
		}
	}
	if e := i.request(ctx, "POST", path, b, &resp); e != nil {
		return e
	}
	if expected == 0 || len(resp.Items) != expected {
		return errUnavailable
	}
	for _, item := range resp.Items {
		if len(item) != 1 {
			return errUnavailable
		}
		for op, status := range item {
			if op != "index" && op != "delete" || status.Status < 200 || status.Status >= 300 && !(op == "delete" && status.Status == 404 && status.Result == "not_found") {
				return errors.New("索引批量写入部分失败")
			}
		}
	}
	return nil
}
func (i *index) rebuild(ctx context.Context) error {
	i.count.Store(0)
	i.report("building", "")
	name := i.alias + "-" + uuid.NewString()
	settings := object{"number_of_replicas": 0, "number_of_shards": 1,
		"analysis": object{"tokenizer": object{"pairs": object{"type": "ngram", "min_gram": 2, "max_gram": 2}},
			"analyzer": object{"pairs": object{"type": "custom", "tokenizer": "pairs", "filter": []string{"lowercase"}}}}}
	spec := object{"settings": settings, "mappings": object{"dynamic": "strict", "properties": object{
		"question": object{"type": "text", "analyzer": "pairs"}, "kind": object{"type": "keyword"}, "row_id": object{"type": "long"},
	}}}
	if err := i.request(ctx, "PUT", name, spec, nil); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = i.request(ctx, "DELETE", name, nil, nil)
		}
	}()
	for _, source := range tables {
		last := int64(-1)
		for {
			var batch []document
			if e := rows(i.db, source.table).Where("id>?", last).Order("id").Limit(500).Find(&batch).Error; e != nil {
				return errors.New("读取题库失败")
			}
			if len(batch) == 0 {
				break
			}
			var data bytes.Buffer
			for _, doc := range batch {
				appendChange(&data, source.kind, doc, false)
			}
			if err := i.bulk(ctx, name+"/_bulk", &data, len(batch)); err != nil {
				return err
			}
			last = batch[len(batch)-1].ID
			i.count.Add(int64(len(batch)))
			i.report("building", "")
		}
	}
	var refreshed struct {
		Shards struct{ Successful, Failed int } `json:"_shards"`
	}
	if err := i.request(ctx, "POST", name+"/_refresh", nil, &refreshed); err != nil || refreshed.Shards.Successful == 0 || refreshed.Shards.Failed > 0 {
		return errUnavailable
	}
	var old map[string]any
	if e := i.request(ctx, "GET", "_alias/"+i.alias, nil, &old); e != nil && !errors.Is(e, errMissing) {
		return e
	}
	actions := []object{}
	for prev := range old {
		actions = append(actions, object{"remove": object{"index": prev, "alias": i.alias}})
	}
	actions = append(actions, object{"add": object{"index": name, "alias": i.alias}})
	if err := i.request(ctx, "POST", "_aliases", object{"actions": actions}, nil); err != nil {
		return err
	}
	published = true
	for prev := range old {
		if strings.HasPrefix(prev, i.alias+"-") {
			_ = i.request(ctx, "DELETE", prev, nil, nil)
		}
	}
	return nil
}

// CandidateIDs returns false on timeout, shard failure, a lagging index or
// a query whose complete filter set would exceed the SQL parameter budget.
func CandidateIDs(ctx context.Context, db *gorm.DB, question, kind string, complete bool) ([]int64, bool) {
	i := lookup(db)
	if i == nil {
		return nil, false
	}
	status := i.status.Load()
	if status == nil || status.State != "ready" || status.Pending != 0 {
		return nil, false
	}
	q := normalize(question)
	if utf8.RuneCountInString(q) < 2 || utf8.RuneCountInString(q) > 512 {
		return nil, false
	}
	if complete && (strings.ContainsAny(question, "%_\\") || !safeLikeSubset(db, question)) {
		return nil, false
	}
	limit := 200
	op := "or"
	if complete {
		limit = 800
		op = "and"
	}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	clean := func() bool {
		check := db.Session(&gorm.Session{NewDB: true}).WithContext(ctx)
		queue := check.Model(&change{}).Select("1")
		rebuild := check.Model(&entity.SystemSetting{}).Select("1").Where(map[string]any{"key": pendingRebuild})
		var dirty int
		err := check.Raw("SELECT CASE WHEN EXISTS (?) OR EXISTS (?) THEN 1 ELSE 0 END", queue, rebuild).Scan(&dirty).Error
		return err == nil && dirty == 0 && i.status.Load() == status
	}
	if !clean() {
		return nil, false
	}
	body := object{"size": limit, "_source": []string{"row_id"}, "track_total_hits": complete,
		"query": object{"bool": object{"filter": object{"term": object{"kind": kind}}, "must": object{"match": object{"question": object{"query": q, "operator": op}}}}}}
	var answer struct {
		TimedOut bool `json:"timed_out"`
		Shards   struct {
			Failed     int
			Successful int
		} `json:"_shards"`
		Hits struct {
			Total struct {
				Value    int
				Relation string
			}
			Hits []struct {
				Source document `json:"_source"`
			}
		}
	}
	if i.request(ctx, "POST", i.alias+"/_search", body, &answer) != nil || answer.TimedOut || answer.Shards.Failed > 0 || answer.Shards.Successful == 0 || !clean() {
		return nil, false
	}
	if complete && (answer.Hits.Total.Relation != "eq" || answer.Hits.Total.Value != len(answer.Hits.Hits)) {
		return nil, false
	}
	ids := make([]int64, 0, len(answer.Hits.Hits))
	for _, hit := range answer.Hits.Hits {
		ids = append(ids, hit.Source.ID)
	}
	return ids, true
}

func safeLikeSubset(db *gorm.DB, question string) bool {
	// A case/accent-insensitive MySQL collation can match extra spellings.
	// Only accelerate plain CJK phrases there.
	if db.Dialector.Name() == "mysql" {
		for _, r := range question {
			if r < 0x4e00 || r > 0x9fff {
				return false
			}
		}
	}
	return true
}
