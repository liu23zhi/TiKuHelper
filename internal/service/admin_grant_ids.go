package service

import (
	"strconv"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// billing_records.request_id 是 varchar(64)。只缩短超限编号的固定前缀，
// 保留完整用户 ID（最多 10 位）和锚点（最多 48 个 ASCII 字符）。
const grantRequestIDLimit = 64

type grantIDFormat struct {
	legacy, compact string
}

var (
	grantID             = grantIDFormat{AdminGrantBillingRecordType + "_", "ag_"}
	giftReversalID      = grantIDFormat{AdminGrantReversalBillingRecordType + "_gift_", "agrg_"}
	principalReversalID = grantIDFormat{AdminGrantReversalBillingRecordType + "_principal_", "agrp_"}
)

func (f grantIDFormat) requestID(uid int32, anchor string) string {
	tail := strconv.Itoa(int(uid)) + "_" + anchor
	if len(f.legacy)+len(tail) > grantRequestIDLimit {
		return f.compact + tail
	}
	return f.legacy + tail
}

// 锚点和金额只接受写入时的空格分隔字段。缺失、重复和空值不能混为一谈。
func grantSnapshotField(snapshot, name string) (string, error) {
	var value string
	for _, field := range strings.Fields(snapshot) {
		if raw, ok := strings.CutPrefix(field, name+"="); ok {
			if value != "" || raw == "" {
				return "", ErrIdempotencyConflict
			}
			value = raw
		}
	}
	return value, nil
}

// storedAnchor 校验属于该用户的完整编号。旧库若曾截断，必须能由快照准确复原，
// 否则不能靠前缀推断批次，更不能把未查明的历史扣款当成尚未执行。
func (f grantIDFormat) storedAnchor(row entity.BillingRecord) (string, error) {
	uid := strconv.Itoa(int(row.UserID)) + "_"
	anchor, legacy := strings.CutPrefix(row.RequestID, f.legacy+uid)
	if !legacy {
		var ok bool
		if anchor, ok = strings.CutPrefix(row.RequestID, f.compact+uid); !ok {
			return "", ErrIdempotencyConflict
		}
	}
	saved, err := grantSnapshotField(row.UnitPriceSnapshot, "anchor")
	if err != nil {
		return "", err
	}
	if legacy && len(row.RequestID) == grantRequestIDLimit {
		if saved == "" || !strings.HasPrefix(saved, anchor) {
			return "", ErrIdempotencyConflict
		}
		anchor = saved
	}
	if anchor == "" || (saved != "" && saved != anchor) {
		return "", ErrIdempotencyConflict
	}
	if normalized, err := normalizeAdminGrantAnchor(anchor); err != nil || normalized != anchor {
		return "", ErrIdempotencyConflict
	}
	return anchor, nil
}

func (f grantIDFormat) find(tx *gorm.DB, uid int32, anchor string) (entity.BillingRecord, bool, error) {
	var record entity.BillingRecord
	legacy := f.legacy + strconv.Itoa(int(uid)) + "_" + anchor
	ids := []string{legacy}
	if len(legacy) > grantRequestIDLimit {
		ids = append(ids, f.requestID(uid, anchor), legacy[:grantRequestIDLimit])
	}
	kind := AdminGrantReversalBillingRecordType
	columns := "id, user_id, request_id, amount, unit_price_snapshot"
	if f == grantID {
		kind = AdminGrantBillingRecordType
		columns += ", balance_before, balance_after"
	}
	var rows []entity.BillingRecord
	if err := tx.Session(&gorm.Session{NewDB: true}).Select(columns).
		Where("user_id = ? AND type = ? AND request_id IN ?", uid, kind, ids).
		Find(&rows).Error; err != nil {
		return record, false, err
	}
	found := false
	for _, row := range rows {
		actual, err := f.storedAnchor(row)
		if err != nil {
			return record, false, err
		}
		if actual != anchor {
			// 有明确快照的另一批次可能恰好有相同的截断前缀。
			if len(legacy) > grantRequestIDLimit && row.RequestID == legacy[:grantRequestIDLimit] {
				continue
			}
			return record, false, ErrIdempotencyConflict
		}
		if found {
			return record, false, ErrIdempotencyConflict
		}
		record, found = row, true
	}
	return record, found, nil
}

func grantLikePrefix(prefix string) string {
	return strings.ReplaceAll(prefix, "_", "!_")
}
