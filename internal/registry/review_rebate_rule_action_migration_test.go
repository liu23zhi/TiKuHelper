package registry

import (
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

// TODO.md §16.4 第一项：规则表新增 action / reject_reason 两列。
//
// 这条用例专门覆盖「老库」形态：表已经存在、一次性迁移标记已经写过，
// 因此 AutoMigrate 不会再跑 —— 两列只能靠 ensureReviewRebateRuleActionColumn 补。
// 同时钉住历史行的语义：补列后必须是 manual（继续等人工），
// 不能被解释成 approve（一升级就开始自动发钱）。
func TestEnsureReviewRebateSchemaAddsRuleActionColumnToMarkedDatabase(t *testing.T) {
	db := newReviewRebateMigrationTestDB(t)
	if err := db.AutoMigrate(&entity.User{}, &entity.SystemSetting{}); err != nil {
		t.Fatalf("migrate base: %v", err)
	}
	if err := ensureReviewRebateSchema(db); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	// 先放一条历史规则（此刻两列还在，随后删掉它们模拟老库）。
	if err := db.Exec("INSERT INTO " + entity.TableNameReviewRebateRule +
		" (program_id, min_stars, max_stars, min_content_score, max_content_score, amount, priority, enabled)" +
		" VALUES (1, 1, 5, 1, 10, 0.5, 0, 1)").Error; err != nil {
		t.Fatalf("insert historical rule: %v", err)
	}
	for _, column := range []string{"action", "reject_reason"} {
		if !db.Migrator().HasColumn(entity.TableNameReviewRebateRule, column) {
			continue
		}
		if err := db.Exec("ALTER TABLE " + entity.TableNameReviewRebateRule + " DROP COLUMN " + column).Error; err != nil {
			t.Skipf("this sqlite build cannot drop columns: %v", err)
		}
	}
	if !systemSettingFlagIsSet(db, reviewRebateSchemaReadyKey) {
		t.Fatal("precondition: the one-shot migration flag must already be written")
	}

	if err := ensureReviewRebateSchema(db); err != nil {
		t.Fatalf("re-run must add the new columns even when the flag is set: %v", err)
	}
	for _, column := range []string{"action", "reject_reason"} {
		if !db.Migrator().HasColumn(entity.TableNameReviewRebateRule, column) {
			t.Fatalf("expected review_rebate_rules.%s to be added", column)
		}
	}

	var stored entity.ReviewRebateRule
	if err := db.Order("id asc").First(&stored).Error; err != nil {
		t.Fatalf("load historical rule: %v", err)
	}
	if stored.Action != entity.ReviewRebateRuleActionManual {
		t.Fatalf("historical rule action = %q, want manual (never auto-decide on upgrade)", stored.Action)
	}

	// 幂等：再跑一次不报错，且不改变历史行。
	if err := ensureReviewRebateSchema(db); err != nil {
		t.Fatalf("idempotent re-run: %v", err)
	}
	var again entity.ReviewRebateRule
	if err := db.Order("id asc").First(&again).Error; err != nil {
		t.Fatalf("reload rule: %v", err)
	}
	if again.Action != entity.ReviewRebateRuleActionManual {
		t.Fatalf("action after idempotent re-run = %q, want manual", again.Action)
	}
}

// TODO.md §16.5：通知表是后加的表，一次性标记写过之后 AutoMigrate 不会再跑，
// 必须在老库上单独建出来 —— 否则升级后 Enqueue 直接报表不存在。
func TestEnsureReviewRebateSchemaCreatesNotificationTableOnMarkedDatabase(t *testing.T) {
	db := newReviewRebateMigrationTestDB(t)
	if err := db.AutoMigrate(&entity.User{}, &entity.SystemSetting{}); err != nil {
		t.Fatalf("migrate base: %v", err)
	}
	if err := ensureReviewRebateSchema(db); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	if err := db.Migrator().DropTable(entity.TableNameReviewRebateNotification); err != nil {
		t.Skipf("this sqlite build cannot drop tables: %v", err)
	}
	if !systemSettingFlagIsSet(db, reviewRebateSchemaReadyKey) {
		t.Fatal("precondition: the one-shot migration flag must already be written")
	}
	if err := ensureReviewRebateSchema(db); err != nil {
		t.Fatalf("re-run must create the notification table even when the flag is set: %v", err)
	}
	if !db.Migrator().HasTable(entity.TableNameReviewRebateNotification) {
		t.Fatal("expected review_rebate_notifications to be created")
	}
	// 幂等：再跑一次不报错。
	if err := ensureReviewRebateSchema(db); err != nil {
		t.Fatalf("idempotent re-run: %v", err)
	}
}
