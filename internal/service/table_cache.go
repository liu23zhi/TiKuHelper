package service

import (
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

type tableExistsCacheKey struct {
	db    *sql.DB
	table string
}

var tableExistsCache sync.Map

// cachedHasTable avoids repeated information_schema lookups for tables that
// already exist on a live *sql.DB. Missing tables are never cached so tests
// or delayed migrations that create a table later observe it immediately.
func cachedHasTable(db *gorm.DB, tableName string, model any) bool {
	if db == nil {
		return false
	}
	sqlDB, err := db.DB()
	if err == nil && sqlDB != nil {
		key := tableExistsCacheKey{db: sqlDB, table: tableName}
		if _, ok := tableExistsCache.Load(key); ok {
			return true
		}
		if db.Migrator().HasTable(model) {
			tableExistsCache.Store(key, struct{}{})
			return true
		}
		return false
	}
	return db.Migrator().HasTable(model)
}

const (
	billingListCacheTTL        = 15 * time.Second
	billingListCacheMaxEntries = 256
	billingListCacheMinRows    = 500
)

type billingListAggregateCacheEntry struct {
	total      int64
	hasTotal   bool
	summary    BillingRecordSummary
	hasSummary bool
	expiresAt  time.Time
}

var (
	billingMutationEpoch atomic.Uint64
	billingAggCacheMu    sync.RWMutex
	billingAggCache      = make(map[string]billingListAggregateCacheEntry)
)

// InvalidateBillingRecordListCache clears cached billing aggregates after
// in-place updates (such as toggling hidden_from_statement) that do not change
// MAX(id).
func InvalidateBillingRecordListCache() {
	billingMutationEpoch.Add(1)
	billingAggCacheMu.Lock()
	clear(billingAggCache)
	billingAggCacheMu.Unlock()
}

func getBillingListAggregateCache(key string, now time.Time) (billingListAggregateCacheEntry, bool) {
	billingAggCacheMu.RLock()
	entry, ok := billingAggCache[key]
	billingAggCacheMu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return billingListAggregateCacheEntry{}, false
	}
	return entry, true
}

func putBillingListAggregateCache(key string, entry billingListAggregateCacheEntry) {
	billingAggCacheMu.Lock()
	if len(billingAggCache) >= billingListCacheMaxEntries {
		clear(billingAggCache)
	}
	if prev, ok := billingAggCache[key]; ok && time.Now().Before(prev.expiresAt) {
		if !entry.hasTotal && prev.hasTotal {
			entry.total = prev.total
			entry.hasTotal = true
		}
		if !entry.hasSummary && prev.hasSummary {
			entry.summary = prev.summary
			entry.hasSummary = true
		}
	}
	billingAggCache[key] = entry
	billingAggCacheMu.Unlock()
}
