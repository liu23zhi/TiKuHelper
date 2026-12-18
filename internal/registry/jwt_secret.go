package registry

import (
	"encoding/base64"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	JWTSecretSettingKey  = "jwt_secret"
	ActivationSigningKey = "activation_signing_key"
	legacySigningKey     = "legacy_signing_key"
	signingGeneration    = "signing_keys_v2"
	webBrowserKey        = "web_browser_key"
	registrationKey      = "registration_browser_key"
	signingMigratedAt    = "signing_migrated_at"
)

var signingMu sync.Mutex
var signingKeys = []string{JWTSecretSettingKey, ActivationSigningKey, webBrowserKey, registrationKey}
var signingRecords = []string{JWTSecretSettingKey, ActivationSigningKey, webBrowserKey, registrationKey, legacySigningKey, signingMigratedAt}
var errInvalidSigningKeys = errors.New("签名密钥缺失或损坏，请检查数据库及备份")

func readSigningSetting(tx *gorm.DB, key string) (string, error) {
	var value entity.SystemSetting
	err := tx.Where(map[string]any{"key": key}).Take(&value).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return value.Value, err
}

func generatedKeyOK(s string) bool {
	buf, e := base64.RawURLEncoding.Strict().DecodeString(s)
	return e == nil && len(buf) == 32 && len(s) == 43
}

func saveSigningKey(tx *gorm.DB, key, value string) error {
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"})}).Create(&entity.SystemSetting{Key: key, Value: value, Remark: "内部签名材料"}).Error
}

// The claim is unique to this transaction. Numeric values from interrupted
// or damaged upgrades never confer permission to replace persisted keys.
// RowsAffected isn't portable for duplicate MySQL inserts.
func claimSigningKeys(tx *gorm.DB) error {
	claim := uuid.NewString()
	marker := entity.SystemSetting{Key: signingGeneration, Value: claim}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
		return err
	}
	current, err := readSigningSetting(tx.Clauses(clause.Locking{Strength: "UPDATE"}), signingGeneration)
	if err != nil {
		return err
	}
	if current == "ready" {
		return nil
	}
	if current != claim {
		return errInvalidSigningKeys
	}

	// A pre-upgrade DB may have only jwt_secret. Any v2 record, including
	// an empty value, means a missing marker cannot be treated as a fresh DB.
	var existing []entity.SystemSetting
	if err := tx.Where(map[string]any{"key": signingRecords}).Find(&existing).Error; err != nil {
		return err
	}
	if len(existing) > 1 || (len(existing) == 1 && existing[0].Key != JWTSecretSettingKey) {
		return errInvalidSigningKeys
	}
	if len(existing) == 1 && util.ValidateJWTSecret(existing[0].Value) == nil {
		if err := saveSigningKey(tx, legacySigningKey, existing[0].Value); err != nil {
			return err
		}
	}
	for _, key := range signingKeys {
		fresh, err := util.GenerateJWTSecret()
		if err != nil {
			return err
		}
		if err := saveSigningKey(tx, key, fresh); err != nil {
			return err
		}
	}
	if err := saveSigningKey(tx, signingMigratedAt, strconv.FormatInt(time.Now().Unix(), 10)); err != nil {
		return err
	}
	return saveSigningKey(tx, signingGeneration, "ready")
}

// Bootstrap and rotation both acquire the same marker lock before the
// first snapshot read. No second writer may replace these records in between.
func lockedSigningKeys(tx *gorm.DB) (map[string]string, time.Time, error) {
	var rows []entity.SystemSetting
	if err := tx.Where(map[string]any{"key": signingRecords}).Find(&rows).Error; err != nil {
		return nil, time.Time{}, err
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	migrated, err := strconv.ParseInt(values[signingMigratedAt], 10, 64)
	if err != nil || migrated <= 0 {
		return nil, time.Time{}, errInvalidSigningKeys
	}
	if legacy, exists := values[legacySigningKey]; exists && util.ValidateJWTSecret(legacy) != nil {
		return nil, time.Time{}, errInvalidSigningKeys
	}
	seen := map[string]bool{values[legacySigningKey]: true}
	for _, key := range signingKeys {
		if !generatedKeyOK(values[key]) || seen[values[key]] {
			return nil, time.Time{}, errInvalidSigningKeys
		}
		seen[values[key]] = true
	}
	return values, time.Unix(migrated, 0), nil
}

// InnoDB can deadlock on the unique index when a competing marker insert
// locks the gap needed to preserve the previous receipt key. Only retry
// a confirmed transaction rollback (1213), never an ambiguous commit.
func initializeSigningState(db *gorm.DB) (map[string]string, time.Time, error) {
	for attempt := 0; ; attempt++ {
		var values map[string]string
		var migrated time.Time
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := claimSigningKeys(tx); err != nil {
				return err
			}
			var err error
			values, migrated, err = lockedSigningKeys(tx)
			return err
		})
		if err == nil {
			return values, migrated, nil
		}
		var deadlock *mysql.MySQLError
		if attempt >= 3 || !errors.As(err, &deadlock) || deadlock.Number != 1213 {
			return nil, time.Time{}, err
		}
		select {
		case <-db.Statement.Context.Done():
			return nil, time.Time{}, db.Statement.Context.Err()
		case <-time.After((10 * time.Millisecond) << (2 * attempt)):
		}
	}
}

func InitializeSigningKeys(db *gorm.DB) error {
	signingMu.Lock()
	defer signingMu.Unlock()
	values, migrated, err := initializeSigningState(db)
	if err != nil {
		return errors.New("签名密钥初始化失败，请检查数据库及备份")
	}
	util.ConfigureBrowserKeys(values[webBrowserKey], values[registrationKey], values[legacySigningKey], migrated)
	return util.ConfigureJWT(values[JWTSecretSettingKey])
}

// Never publish a key before its transaction commits.
func RotateJWT(db *gorm.DB) error {
	signingMu.Lock()
	defer signingMu.Unlock()
	key, err := util.GenerateJWTSecret()
	if err != nil {
		return err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		// Match the bootstrap lock order even when another process starts.
		marker, e := readSigningSetting(tx.Clauses(clause.Locking{Strength: "UPDATE"}), signingGeneration)
		if e != nil || marker != "ready" {
			return errInvalidSigningKeys
		}
		if _, _, e := lockedSigningKeys(tx); e != nil {
			return e
		}
		return saveSigningKey(tx, JWTSecretSettingKey, key)
	})
	if err != nil {
		return err
	}
	return util.ConfigureJWT(key)
}
