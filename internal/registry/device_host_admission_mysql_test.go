package registry

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

type hostCapacityProbe struct {
	gormlog.Interface
	atCount chan struct{}
	resume  <-chan struct{}
}

func (p *hostCapacityProbe) Trace(_ context.Context, _ time.Time, sql func() (string, int64), err error) {
	if err != nil || p.atCount == nil {
		return
	}
	statement, _ := sql()
	if strings.Contains(statement, "session_count") && strings.Contains(statement, "account_device_bindings") && strings.Contains(statement, "FOR UPDATE") {
		close(p.atCount)
		p.atCount = nil
		<-p.resume
	}
}

func TestMariaDBDeviceRegistrationSharesLastAccountSlot(t *testing.T) {
	for _, tc := range []struct {
		name                                        string
		firstExplicit, secondExplicit, firstRevoked bool
	}{
		{"two-ordinary", false, false, false},
		{"ordinary-rebind-versus-explicit", false, true, true},
		{"explicit-rebind-versus-ordinary", true, false, true},
		{"two-explicit", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testMariaDBHostLastAccountSlot(t, tc.firstExplicit, tc.secondExplicit, tc.firstRevoked)
		})
	}
}

func mariaDBHostAccount(t *testing.T, limit int32) (*gorm.DB, service.AccessTokenAuthContext) {
	t.Helper()
	db := mysqlTestFreshDB(t)
	mustAutoMigrate(t, db, &entity.SystemSetting{}, &entity.User{}, &entity.UserLevel{}, &entity.Log{}, &entity.BlacklistEntry{}, &entity.UserBan{}, &entity.AccessToken{})
	if err := db.Exec("ALTER TABLE users ADD COLUMN level_id INT NOT NULL DEFAULT 0").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE users ADD COLUMN device_limit_override INT NOT NULL DEFAULT -1").Error; err != nil {
		t.Fatal(err)
	}
	if err := ensureAccountDeviceBindingsSchema(db); err != nil {
		t.Fatal(err)
	}
	account := entity.User{Username: "fixture-last-slot", Status: "enabled"}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	level := entity.UserLevel{Name: "fixture-last-slot", Rank: 1, Enabled: true, DeviceLimit: limit}
	if err := db.Create(&level).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("users").Where("id = ?", account.ID).Update("level_id", level.ID).Error; err != nil {
		t.Fatal(err)
	}
	token := entity.AccessToken{UserID: account.ID, Name: "fixture", Status: "enabled", TokenHash: "fixture-test-only"}
	if err := db.Create(&token).Error; err != nil {
		t.Fatal(err)
	}
	return db, service.AccessTokenAuthContext{User: account, AccessToken: token}
}

func testMariaDBHostLastAccountSlot(t *testing.T, firstExplicit, secondExplicit, firstRevoked bool) {
	db, auth := mariaDBHostAccount(t, 1)
	account := auth.User
	if firstRevoked {
		prior := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		row := entity.AccountDeviceBinding{UserID: account.ID, DeviceID: "exe:fixture-last-a", SessionCount: 5,
			RevokedAt: &prior, RevokedReason: "idle_timeout", SessionReportedAt: &prior}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	register := func(db *gorm.DB, explicit bool, device, instance string) (service.DevicePoolDecision, error) {
		if explicit {
			_, decision, err := service.AdmitDeviceHost(db, auth, device, instance, "")
			return decision, err
		}
		return service.RegisterDeviceWithInstance(db, account.ID, device, instance)
	}
	writer := openMariaDBTestDB(t, mysqlTestDSN(t))
	type answer struct {
		decision service.DevicePoolDecision
		err      error
	}
	first, second := make(chan answer, 1), make(chan answer, 1)
	counted, resume := make(chan struct{}), make(chan struct{})
	probe := &hostCapacityProbe{Interface: db.Logger, atCount: counted, resume: resume}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		result, err := register(db.WithContext(ctx).Session(&gorm.Session{Logger: probe}), firstExplicit, "exe:fixture-last-a", "fixture-a")
		first <- answer{result, err}
	}()
	select {
	case <-counted:
	case <-ctx.Done():
		close(resume)
		t.Fatal("first registration did not read capacity")
	}
	go func() {
		result, err := register(writer.WithContext(ctx), secondExplicit, "exe:fixture-last-b", "fixture-b")
		second <- answer{result, err}
	}()
	var b answer
	finishedEarly := false
	select {
	case b = <-second:
		finishedEarly = true
	case <-time.After(150 * time.Millisecond):
	}
	close(resume)
	a := <-first
	if !finishedEarly {
		b = <-second
	}
	used, err := service.CountDevices(db, account.ID)
	if a.err != nil || b.err != nil || err != nil || !a.decision.Allowed || b.decision.Reason != "limit-exceeded" || b.decision.Allowed || used != 1 {
		t.Fatalf("competing registrations must commit only one slot: fast_writer=%v first=%+v second=%+v used=%d err=%v", finishedEarly, a, b, used, err)
	}
	var row entity.AccountDeviceBinding
	if err := db.Where("user_id = ? AND device_id = ?", account.ID, "exe:fixture-last-a").Take(&row).Error; err != nil || row.SessionCount != 0 ||
		row.SessionReportedAt != nil || row.RevokedAt != nil {
		t.Fatalf("last-slot write failed to persist a zero-session effective device: %+v %v", row, err)
	}
	if firstRevoked {
		var audit int64
		if err := db.Model(&entity.Log{}).Where("module = ? AND description = ?", "device", "保全历史设备撤销证据").Count(&audit).Error; err != nil || audit != 1 {
			t.Fatalf("required preserved removal audit missing: %d %v", audit, err)
		}
	}
}

func TestMariaDBDeviceHostAdmissionRequiresExactStoredIdentity(t *testing.T) {
	db := mysqlTestFreshDB(t)
	mustAutoMigrate(t, db, &entity.SystemSetting{}, &entity.User{}, &entity.UserLevel{}, &entity.Log{}, &entity.BlacklistEntry{}, &entity.UserBan{}, &entity.AccessToken{})
	for _, sql := range []string{
		"ALTER TABLE users ADD COLUMN level_id INT NOT NULL DEFAULT 0",
		"ALTER TABLE users ADD COLUMN device_limit_override INT NOT NULL DEFAULT -1",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := ensureAccountDeviceBindingsSchema(db); err != nil {
		t.Fatal(err)
	}
	owner := entity.User{Username: "exact-host-fixture", Status: "enabled"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	token := entity.AccessToken{UserID: owner.ID, Name: "fixture", Status: "enabled", TokenHash: "test-exact-key"}
	if err := db.Create(&token).Error; err != nil {
		t.Fatal(err)
	}
	var collation string
	if err := db.Raw("SELECT COLLATION_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='account_device_bindings' AND COLUMN_NAME='device_id'").Scan(&collation).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(collation, "_ci") {
		t.Fatalf("fixture must reproduce a case-insensitive collation, got %s", collation)
	}
	t.Logf("device_id collation: %s", collation)
	auth := service.AccessTokenAuthContext{User: owner, AccessToken: token}
	const original, alias = "exe:Review-A", "exe:Review-a"
	echo, decision, err := service.AdmitDeviceHost(db, auth, original, "fixture-original", "192.0.2.1")
	if err != nil || !decision.Allowed || echo != original {
		t.Fatalf("actual initial binding: %q %+v %v", echo, decision, err)
	}
	if err := service.ReportDeviceSessionCount(db, owner.ID, original, 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	var before, after entity.AccountDeviceBinding
	if err := db.Where("user_id = ? AND BINARY device_id = BINARY ?", owner.ID, original).Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	_, decision, err = service.AdmitDeviceHost(db, auth, alias, "fixture-alias", "192.0.2.2")
	if err := db.First(&after, before.ID).Error; err != nil {
		t.Fatal(err)
	}
	var aliasMatches, locks int64
	if err := db.Model(&entity.AccountDeviceBinding{}).Where("user_id = ? AND BINARY device_id = BINARY ?", owner.ID, alias).Count(&aliasMatches).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.DeviceLifecycleLock{}).Count(&locks).Error; err != nil {
		t.Fatal(err)
	}
	if err != nil || decision.Allowed || decision.Reason != service.DevicePoolReasonDeviceIDConflict ||
		aliasMatches != 0 || locks != 1 || !reflect.DeepEqual(before, after) {
		t.Fatalf("case-alias must 409 without modifying existing row: allowed=%t reason=%q exact_alias=%d locks=%d unchanged=%t err=%v",
			decision.Allowed, decision.Reason, aliasMatches, locks, reflect.DeepEqual(before, after), err)
	}
	// Exact idempotency still permits reusing its own legitimate key.
	echo, decision, err = service.AdmitDeviceHost(db, auth, original, "fixture-other-start", "")
	if err != nil || !decision.Allowed || echo != original {
		t.Fatalf("exact retry: %q %+v %v", echo, decision, err)
	}
	if err := db.First(&after, before.ID).Error; err != nil || after.SessionCount != 3 {
		t.Fatalf("exact retry lost its heartbeat: %d %v", after.SessionCount, err)
	}
}

func TestMariaDBReportedSessionCountDoesNotCreateBusinessCapacity(t *testing.T) {
	db, auth := mariaDBHostAccount(t, 10)
	uid := auth.User.ID
	const host = "exe:multi"
	if _, decision, err := service.AdmitDeviceHost(db, auth, host, "bootstrap", ""); err != nil || !decision.Allowed {
		t.Fatalf("initial registration: %+v %v", decision, err)
	}
	report := func(device string, count int) {
		t.Helper()
		if err := service.ReportDeviceSessionCount(db, uid, device, count, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	check := func(device string, used int64, allowed bool) {
		t.Helper()
		got := service.InspectDeviceAccessWithDB(db, uid, device)
		if got.Used != used || got.Allowed != allowed || (!allowed && got.Reason != "limit-exceeded") {
			t.Fatalf("device=%s want used=%d allowed=%v, got %+v", device, used, allowed, got)
		}
	}
	report(host, 9)
	check(host, 9, true)

	// Pause after the transactional capacity read. The concurrent heartbeat
	// must wait until that registration releases its locked account bindings.
	writer := openMariaDBTestDB(t, mysqlTestDSN(t))
	counted, resume := make(chan struct{}), make(chan struct{})
	probe := &hostCapacityProbe{Interface: db.Logger, atCount: counted, resume: resume}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	type result struct {
		decision service.DevicePoolDecision
		err      error
	}
	registered := make(chan result, 1)
	go func() {
		_, decision, err := service.AdmitDeviceHost(db.WithContext(ctx).Session(&gorm.Session{Logger: probe}), auth, "second", "another", "")
		registered <- result{decision, err}
	}()
	select {
	case <-counted:
	case <-ctx.Done():
		close(resume)
		t.Fatal("registration did not lock counted rows")
	}
	reported := make(chan error, 1)
	go func() {
		reported <- service.ReportDeviceSessionCount(writer.WithContext(ctx), uid, host, 2147483647, time.Now())
	}()
	select {
	case err := <-reported:
		close(resume)
		<-registered
		t.Fatalf("report raced the locked capacity snapshot: %v", err)
	case <-time.After(150 * time.Millisecond):
		close(resume)
	}
	if got := <-registered; got.err != nil || !got.decision.Allowed {
		t.Fatalf("last-slot registration failed: %+v", got)
	}
	if err := <-reported; err != nil {
		t.Fatal(err)
	}
	check(host, 2147483648, false)
	check("second", 2147483648, true)
	check("third", 2147483648, false)
	report("second", 2147483647)
	check("second", 4294967294, false)
	if got, err := service.CountDevices(db, uid); err != nil || got != 4294967294 {
		t.Fatalf("64-bit combined usage: %d %v", got, err)
	}
	report(host, 0)
	report("second", 9)
	check("second", 10, true)
	report("second", 0)
	check("third", 2, true)
}
