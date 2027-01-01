package tikuindex

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A restored database can have the same namespace, empty outbox and row
// count as a newer ES volume. Bind each acknowledgement to the actual
// single-shard index and the last operation it has durably applied.
const checkpointKey = "tiku_index_checkpoint_v1"

type projectionState struct {
	indexID string
	seq     int64
	count   int64
}

func (s projectionState) checkpoint() string {
	return s.indexID + ":" + strconv.FormatInt(s.seq, 10)
}

func (i *index) readProjection(ctx context.Context, name string) (projectionState, error) {
	var stats struct {
		Shards  struct{ Total, Successful, Failed int } `json:"_shards"`
		Indices map[string]struct {
			UUID      string
			Primaries struct{ Docs struct{ Count *int64 } }
			Shards    map[string][]struct {
				Routing  struct{ Primary bool }
				Sequence struct {
					Max   *int64 `json:"max_seq_no"`
					Local *int64 `json:"local_checkpoint"`
				} `json:"seq_no"`
			}
		}
	}
	const path = "/_stats/docs?level=shards&filter_path=_shards,indices.*.uuid,indices.*.primaries.docs.count,indices.*.shards.*.routing.primary,indices.*.shards.*.seq_no"
	if err := i.request(ctx, "GET", name+path, nil, &stats); err != nil {
		return projectionState{}, err
	}
	if stats.Shards.Failed != 0 || stats.Shards.Successful != 1 || stats.Shards.Total != 1 || len(stats.Indices) != 1 {
		return projectionState{}, errUnavailable
	}
	for indexName, v := range stats.Indices {
		primary := v.Shards["0"]
		if !strings.HasPrefix(indexName, i.alias+"-") || v.UUID == "" || v.Primaries.Docs.Count == nil ||
			len(v.Shards) != 1 || len(primary) != 1 || !primary[0].Routing.Primary {
			return projectionState{}, errUnavailable
		}
		n := primary[0].Sequence
		if n.Max == nil || n.Local == nil || *n.Max != *n.Local || *n.Max < -1 {
			return projectionState{}, errUnavailable
		}
		return projectionState{indexID: v.UUID, seq: *n.Max, count: *v.Primaries.Docs.Count}, nil
	}
	return projectionState{}, errUnavailable
}

// No SQL transaction spans an HTTP request. A crash between the ES write
// and this commit leaves the old checkpoint and the batch in the queue.
func (i *index) acknowledge(state projectionState, keys []int64) error {
	err := i.db.Transaction(func(tx *gorm.DB) error {
		if e := tx.Where("id IN ?", keys).Delete(&change{}).Error; e != nil {
			return e
		}
		return tx.Model(&entity.SystemSetting{}).Where(map[string]any{"key": checkpointKey}).Update("value", state.checkpoint()).Error
	})
	if err != nil {
		return errUnavailable
	}
	i.count.Store(state.count)
	return nil
}

var errRebuildChanged = errors.New("索引重建期间检测到新的重建请求")

func (i *index) acknowledgeRebuild(state projectionState, marker *string) error {
	err := i.db.Transaction(func(tx *gorm.DB) error {
		if marker != nil {
			// Only retire the repair request observed before the full scan.
			result := tx.Where(map[string]any{"key": pendingRebuild, "value": *marker}).Delete(&entity.SystemSetting{})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errRebuildChanged
			}
		} else {
			var pending int64
			if err := tx.Model(&entity.SystemSetting{}).Where(map[string]any{"key": pendingRebuild}).Count(&pending).Error; err != nil {
				return err
			}
			if pending != 0 {
				return errRebuildChanged
			}
		}
		row := entity.SystemSetting{Key: checkpointKey, Value: state.checkpoint()}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"})}).Create(&row).Error
	})
	if errors.Is(err, errRebuildChanged) {
		return err
	}
	if err != nil {
		return errUnavailable
	}
	i.count.Store(state.count)
	return nil
}

func (i *index) reconcile(ctx context.Context) (projectionState, error) {
	var records []entity.SystemSetting
	if err := i.db.Select("key", "value").Where(map[string]any{"key": []string{checkpointKey, pendingRebuild}}).Find(&records).Error; err != nil {
		return projectionState{}, errUnavailable
	}
	if len(records) == 1 && records[0].Key == checkpointKey {
		state, err := i.readProjection(ctx, i.alias)
		if err == nil && state.checkpoint() == records[0].Value {
			i.count.Store(state.count)
			return state, nil
		}
		if err != nil && !errors.Is(err, errMissing) {
			return projectionState{}, err
		}
	}
	var marker *string
	for _, record := range records {
		if record.Key == pendingRebuild {
			marker = &record.Value
			break
		}
	}
	// Read the marker first, then verify capture before scanning. A repair
	// can commit its marker while some of its trigger DDL is still pending.
	i.pauseCandidates()
	if err := requireCapture(quietCaptureDB(i.db)); err != nil {
		i.nextCaptureCheck = time.Time{}
		return projectionState{}, err
	}
	if err := i.rebuild(ctx); err != nil {
		return projectionState{}, err
	}
	state, err := i.readProjection(ctx, i.alias)
	if err != nil {
		return projectionState{}, err
	}
	if state.count != i.count.Load() {
		return projectionState{}, errors.New("重建后索引文档数不一致")
	}
	if err := requireCapture(quietCaptureDB(i.db)); err != nil {
		i.nextCaptureCheck = time.Time{}
		return projectionState{}, err
	}
	return state, i.acknowledgeRebuild(state, marker)
}
