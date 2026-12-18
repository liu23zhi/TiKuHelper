package registry

import (
	"encoding/base64"
	"errors"
	"strconv"
	"sync"
	"time"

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
)

var signingMu sync.Mutex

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

// InitializeSigningKeys uses an insert claim rather than racing two readers
// of a missing settings row. The version is committed with all four keys.
func InitializeSigningKeys(db *gorm.DB) error {
	signingMu.Lock()
	defer signingMu.Unlock()
	values := map[string]string{}
	var migrated int64
	err := db.Transaction(func(tx *gorm.DB) error {
		marker := entity.SystemSetting{Key: signingGeneration, Value: strconv.FormatInt(time.Now().Unix(), 10)}
		if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; e != nil {
			return e
		}
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(map[string]any{"key": signingGeneration}).Take(&marker).Error; e != nil {
			return e
		}
		var err error
		if marker.Value != "ready" {
			// Only a newly claimed marker is allowed to initialize the keyset.
			if _, e := strconv.ParseInt(marker.Value, 10, 64); e != nil {
				return errors.New("签名版本损坏")
			}
			prev, e := readSigningSetting(tx, JWTSecretSettingKey)
			if e != nil {
				return e
			}
			if util.ValidateJWTSecret(prev) == nil {
				if e := saveSigningKey(tx, legacySigningKey, prev); e != nil {
					return e
				}
			}
			for _, key := range []string{JWTSecretSettingKey, ActivationSigningKey, "web_browser_key", "registration_browser_key"} {
				fresh, e := util.GenerateJWTSecret()
				if e != nil {
					return e
				}
				if e = saveSigningKey(tx, key, fresh); e != nil {
					return e
				}
			}
			if e := saveSigningKey(tx, "signing_migrated_at", marker.Value); e != nil {
				return e
			}
			if e := saveSigningKey(tx, signingGeneration, "ready"); e != nil {
				return e
			}
		}
		for _, k := range []string{JWTSecretSettingKey, ActivationSigningKey, "web_browser_key", "registration_browser_key", legacySigningKey, "signing_migrated_at"} {
			values[k], err = readSigningSetting(tx, k)
			if err != nil {
				return err
			}
			if k != legacySigningKey && k != "signing_migrated_at" && !generatedKeyOK(values[k]) {
				return errors.New("签名密钥缺失或损坏，请恢复数据库备份")
			}
		}
		migrated, err = strconv.ParseInt(values["signing_migrated_at"], 10, 64)
		return err
	})
	if err != nil {
		return errors.New("签名密钥初始化失败，请检查数据库及备份")
	}
	util.ConfigureBrowserKeys(values["web_browser_key"], values["registration_browser_key"], values[legacySigningKey], time.Unix(migrated, 0))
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
		marker, e := readSigningSetting(tx, signingGeneration)
		if e != nil || marker != "ready" {
			return errors.New("签名密钥未初始化")
		}
		return saveSigningKey(tx, JWTSecretSettingKey, key)
	})
	if err != nil {
		return err
	}
	return util.ConfigureJWT(key)
}
