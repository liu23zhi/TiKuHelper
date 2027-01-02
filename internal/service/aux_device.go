package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const AuxDevicePolicySettingsKey = "aux_device_policy_v1"

var (
	auxDeviceSNPattern = regexp.MustCompile(`^[0-9A-F]{8}$`)

	ErrAuxDeviceSNInvalid     = errors.New("辅助设备 SN 格式无效（须为 8 位十六进制芯片唯一 ID）")
	ErrAuxDeviceNotFound      = errors.New("辅助设备记录不存在")
	ErrAuxDeviceStatusInvalid = errors.New("辅助设备状态无效（仅支持 normal / whitelist / blacklist）")
	ErrAuxDevicePolicyInvalid = errors.New("授权模式无效（仅支持 whitelist_only / blacklist_only）")
	ErrAuxDeviceDenied        = errors.New("该辅助设备未获授权")
	ErrAuxFirmwareNotFound    = errors.New("当前无可用的 CH552 固件版本")
	ErrAuxFirmwareFileInvalid = errors.New("不支持请求的固件分段文件")
)

var (
	embeddedAuxFirmwareMu sync.RWMutex
	embeddedAuxFirmwareFS fs.FS
)

// RegisterEmbeddedAuxFirmwareFS supplies the embedded dist/firmware/ch552-webhid
// tree built during Docker/frontend build so /api/aux-firmware/current always
// works even before an administrator uploads a custom firmware release.
func RegisterEmbeddedAuxFirmwareFS(files fs.FS) {
	embeddedAuxFirmwareMu.Lock()
	embeddedAuxFirmwareFS = files
	embeddedAuxFirmwareMu.Unlock()
}

// NormalizeAuxDeviceSN validates and canonicalizes a CH552 chip unique ID
// (4 bytes -> 8 uppercase hex chars, rejecting all-zero/all-FF placeholders).
func NormalizeAuxDeviceSN(raw string) (string, bool) {
	sn := strings.ToUpper(strings.TrimSpace(raw))
	if !auxDeviceSNPattern.MatchString(sn) {
		return "", false
	}
	if sn == "00000000" || sn == "FFFFFFFF" {
		return "", false
	}
	return sn, true
}

type AuxDevicePolicy struct {
	AuthMode string `json:"authMode"`
}

func defaultAuxDevicePolicy() AuxDevicePolicy {
	return AuxDevicePolicy{AuthMode: entity.AuxDeviceAuthModeBlacklistOnly}
}

func GetAuxDevicePolicyWithDB(db *gorm.DB) (AuxDevicePolicy, error) {
	policy := defaultAuxDevicePolicy()
	if db == nil {
		return policy, nil
	}
	var row entity.SystemSetting
	err := db.Session(&gorm.Session{NewDB: true}).
		Where(&entity.SystemSetting{Key: AuxDevicePolicySettingsKey}).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	var parsed AuxDevicePolicy
	if json.Unmarshal([]byte(row.Value), &parsed) == nil {
		if parsed.AuthMode == entity.AuxDeviceAuthModeBlacklistOnly || parsed.AuthMode == entity.AuxDeviceAuthModeWhitelistOnly {
			policy.AuthMode = parsed.AuthMode
		}
	}
	return policy, nil
}

func UpdateAuxDevicePolicyWithDB(db *gorm.DB, authMode string) (AuxDevicePolicy, error) {
	authMode = strings.TrimSpace(authMode)
	if authMode != entity.AuxDeviceAuthModeBlacklistOnly && authMode != entity.AuxDeviceAuthModeWhitelistOnly {
		return AuxDevicePolicy{}, ErrAuxDevicePolicyInvalid
	}
	if db == nil {
		return AuxDevicePolicy{}, errors.New("数据库不可用")
	}
	policy := AuxDevicePolicy{AuthMode: authMode}
	raw, err := json.Marshal(policy)
	if err != nil {
		return AuxDevicePolicy{}, err
	}
	row := entity.SystemSetting{
		Key:    AuxDevicePolicySettingsKey,
		Value:  string(raw),
		Remark: "CH552 辅助设备授权模式",
	}
	if err := db.Session(&gorm.Session{NewDB: true}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "remark", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return AuxDevicePolicy{}, err
	}
	return policy, nil
}

type AuxDeviceAuthorizeInput struct {
	SN           string `json:"sn"`
	Boot0Version int    `json:"boot0Version"`
	Boot0Abi     int    `json:"boot0Abi"`
	Boot1Version int    `json:"boot1Version"`
	AppVersion   int    `json:"appVersion"`
	ForFlash     bool   `json:"forFlash"`
}

type AuxDeviceAuthorizeResult struct {
	Allowed      bool   `json:"allowed"`
	Reason       string `json:"reason,omitempty"`
	SN           string `json:"sn"`
	AuthMode     string `json:"authMode"`
	DeviceStatus string `json:"deviceStatus"`
	Label        string `json:"label,omitempty"`
}

// AuthorizeAuxDeviceWithDB records/updates the device in aux_devices and
// enforces the global whitelist_only / blacklist_only authorization policy.
func AuthorizeAuxDeviceWithDB(db *gorm.DB, operator entity.User, input AuxDeviceAuthorizeInput) (AuxDeviceAuthorizeResult, error) {
	sn, ok := NormalizeAuxDeviceSN(input.SN)
	if !ok {
		return AuxDeviceAuthorizeResult{}, ErrAuxDeviceSNInvalid
	}
	if db == nil {
		return AuxDeviceAuthorizeResult{}, errors.New("数据库不可用")
	}
	policy, err := GetAuxDevicePolicyWithDB(db)
	if err != nil {
		return AuxDeviceAuthorizeResult{}, err
	}
	now := time.Now()
	var dev entity.AuxDevice
	err = db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("sn = ?", sn).First(&dev).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			dev = entity.AuxDevice{
				SN:               sn,
				Status:           entity.AuxDeviceStatusNormal,
				LastBoot0Version: input.Boot0Version,
				LastBoot0Abi:     input.Boot0Abi,
				LastBoot1Version: input.Boot1Version,
				LastAppVersion:   input.AppVersion,
				LastSeenAt:       &now,
				CreatedBy:        operator.ID,
			}
			if input.ForFlash && operator.ID > 0 {
				dev.LastFlashAt = &now
				uid := operator.ID
				dev.LastFlashUserID = &uid
				dev.LastFlashUsername = operator.Username
			}
			return tx.Create(&dev).Error
		}
		if findErr != nil {
			return findErr
		}
		updates := map[string]any{"last_seen_at": now}
		if input.Boot0Version > 0 {
			updates["last_boot0_version"] = input.Boot0Version
		}
		if input.Boot0Abi > 0 {
			updates["last_boot0_abi"] = input.Boot0Abi
		}
		if input.Boot1Version > 0 {
			updates["last_boot1_version"] = input.Boot1Version
		}
		if input.AppVersion > 0 {
			updates["last_app_version"] = input.AppVersion
		}
		if input.ForFlash && operator.ID > 0 {
			updates["last_flash_at"] = now
			updates["last_flash_user_id"] = operator.ID
			updates["last_flash_username"] = operator.Username
		}
		return tx.Model(&entity.AuxDevice{}).Where("id = ?", dev.ID).Updates(updates).Error
	})
	if err != nil {
		return AuxDeviceAuthorizeResult{}, err
	}

	res := AuxDeviceAuthorizeResult{
		SN:           sn,
		AuthMode:     policy.AuthMode,
		DeviceStatus: dev.Status,
		Label:        dev.Label,
	}
	switch policy.AuthMode {
	case entity.AuxDeviceAuthModeWhitelistOnly:
		if dev.Status == entity.AuxDeviceStatusWhitelist {
			res.Allowed = true
		} else {
			res.Allowed = false
			res.Reason = "当前授权模式为「仅允许白名单设备」，该设备（SN: " + sn + "）尚未加入白名单，请联系管理员授权"
		}
	default: // blacklist_only
		if dev.Status == entity.AuxDeviceStatusBlacklist {
			res.Allowed = false
			res.Reason = "该设备（SN: " + sn + "）已被加入黑名单，禁止烧录或使用"
		} else {
			res.Allowed = true
		}
	}
	return res, nil
}

type AuxDeviceUpsertInput struct {
	SN     string `json:"sn"`
	Status string `json:"status"`
	Label  string `json:"label"`
	Remark string `json:"remark"`
}

func validateAuxDeviceStatus(status string) (string, bool) {
	status = strings.TrimSpace(status)
	if status == "" {
		return entity.AuxDeviceStatusNormal, true
	}
	switch status {
	case entity.AuxDeviceStatusNormal, entity.AuxDeviceStatusWhitelist, entity.AuxDeviceStatusBlacklist:
		return status, true
	default:
		return "", false
	}
}

func UpsertAuxDeviceWithDB(db *gorm.DB, admin entity.User, input AuxDeviceUpsertInput) (entity.AuxDevice, error) {
	sn, ok := NormalizeAuxDeviceSN(input.SN)
	if !ok {
		return entity.AuxDevice{}, ErrAuxDeviceSNInvalid
	}
	status, ok := validateAuxDeviceStatus(input.Status)
	if !ok {
		return entity.AuxDevice{}, ErrAuxDeviceStatusInvalid
	}
	label := strings.TrimSpace(input.Label)
	if len(label) > 128 {
		label = label[:128]
	}
	remark := strings.TrimSpace(input.Remark)
	if len(remark) > 255 {
		remark = remark[:255]
	}
	var dev entity.AuxDevice
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("sn = ?", sn).First(&dev).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			dev = entity.AuxDevice{
				SN:        sn,
				Status:    status,
				Label:     label,
				Remark:    remark,
				CreatedBy: admin.ID,
			}
			return tx.Create(&dev).Error
		}
		if err != nil {
			return err
		}
		dev.Status = status
		dev.Label = label
		dev.Remark = remark
		return tx.Model(&entity.AuxDevice{}).Where("id = ?", dev.ID).Updates(map[string]any{
			"status": status,
			"label":  label,
			"remark": remark,
		}).Error
	})
	return dev, err
}

func UpdateAuxDeviceByIDWithDB(db *gorm.DB, id int64, input AuxDeviceUpsertInput) (entity.AuxDevice, error) {
	if id <= 0 {
		return entity.AuxDevice{}, ErrAuxDeviceNotFound
	}
	var dev entity.AuxDevice
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&dev, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAuxDeviceNotFound
			}
			return err
		}
		updates := map[string]any{}
		if strings.TrimSpace(input.Status) != "" {
			st, ok := validateAuxDeviceStatus(input.Status)
			if !ok {
				return ErrAuxDeviceStatusInvalid
			}
			dev.Status = st
			updates["status"] = st
		}
		label := strings.TrimSpace(input.Label)
		if len(label) > 128 {
			label = label[:128]
		}
		remark := strings.TrimSpace(input.Remark)
		if len(remark) > 255 {
			remark = remark[:255]
		}
		dev.Label = label
		dev.Remark = remark
		updates["label"] = label
		updates["remark"] = remark
		return tx.Model(&entity.AuxDevice{}).Where("id = ?", dev.ID).Updates(updates).Error
	})
	return dev, err
}

func DeleteAuxDeviceWithDB(db *gorm.DB, id int64) error {
	res := db.Session(&gorm.Session{NewDB: true}).Delete(&entity.AuxDevice{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrAuxDeviceNotFound
	}
	return nil
}

type AuxDeviceListFilter struct {
	Keyword string
	Status  string
	Page    int
	Size    int
}

type AuxDeviceListResult struct {
	Items  []entity.AuxDevice `json:"items"`
	Total  int64              `json:"total"`
	Policy AuxDevicePolicy    `json:"policy"`
}

func ListAuxDevicesWithDB(db *gorm.DB, filter AuxDeviceListFilter) (AuxDeviceListResult, error) {
	policy, err := GetAuxDevicePolicyWithDB(db)
	if err != nil {
		return AuxDeviceListResult{}, err
	}
	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.Size <= 0 || filter.Size > 100 {
		filter.Size = 20
	}
	q := db.Session(&gorm.Session{NewDB: true}).Model(&entity.AuxDevice{})
	if kw := strings.TrimSpace(filter.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("sn LIKE ? OR label LIKE ? OR remark LIKE ? OR last_flash_username LIKE ?", strings.ToUpper(like), like, like, like)
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		q = q.Where("status = ?", st)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return AuxDeviceListResult{}, err
	}
	items := make([]entity.AuxDevice, 0)
	if err := q.Order("id DESC").Offset((filter.Page - 1) * filter.Size).Limit(filter.Size).Find(&items).Error; err != nil {
		return AuxDeviceListResult{}, err
	}
	return AuxDeviceListResult{Items: items, Total: total, Policy: policy}, nil
}

// RecordAuxDeviceUsageWithDB upserts a usage association linking a detected
// CH552 chip SN to a user, script, ScriptRunSession, and optional ClientRunLog.
func RecordAuxDeviceUsageWithDB(db *gorm.DB, sn string, userID, scriptID int32, sessionID int64, clientRunLogID *int64, launchID, source string, detectedAt time.Time) error {
	normSN, ok := NormalizeAuxDeviceSN(sn)
	if !ok || db == nil || userID <= 0 {
		return nil
	}
	if detectedAt.IsZero() {
		detectedAt = time.Now()
	}
	// Ensure the device appears in aux_devices inventory (best effort).
	now := time.Now()
	_ = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "sn"}},
		DoUpdates: clause.Assignments(map[string]any{"last_seen_at": now}),
	}).Create(&entity.AuxDevice{
		SN:         normSN,
		Status:     entity.AuxDeviceStatusNormal,
		LastSeenAt: &now,
	}).Error

	if sessionID > 0 {
		var existing entity.AuxDeviceUsageLog
		err := db.Where("sn = ? AND script_run_session_id = ?", normSN, sessionID).First(&existing).Error
		if err == nil {
			updates := map[string]any{}
			if clientRunLogID != nil && *clientRunLogID > 0 && existing.ClientRunLogID == nil {
				updates["client_run_log_id"] = *clientRunLogID
			}
			if launchID != "" && existing.LaunchID == "" {
				updates["launch_id"] = launchID
			}
			if len(updates) > 0 {
				return db.Model(&entity.AuxDeviceUsageLog{}).Where("id = ?", existing.ID).Updates(updates).Error
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	entry := entity.AuxDeviceUsageLog{
		SN:                 normSN,
		UserID:             userID,
		ScriptID:           scriptID,
		ScriptRunSessionID: sessionID,
		ClientRunLogID:     clientRunLogID,
		LaunchID:           strings.TrimSpace(launchID),
		Source:             strings.TrimSpace(source),
		DetectedAt:         detectedAt.UTC(),
	}
	return db.Create(&entry).Error
}

type AuxDeviceUsageLogFilter struct {
	SN       string
	UserID   int32
	ScriptID int32
	Page     int
	Size     int
}

type AuxDeviceUsageLogItem struct {
	entity.AuxDeviceUsageLog
	Username     string `json:"username,omitempty"`
	ScriptName   string `json:"scriptName,omitempty"`
	ShortCode    string `json:"shortCode,omitempty"`
	DeviceLabel  string `json:"deviceLabel,omitempty"`
	DeviceStatus string `json:"deviceStatus,omitempty"`
}

type AuxDeviceUsageLogListResult struct {
	Items []AuxDeviceUsageLogItem `json:"items"`
	Total int64                   `json:"total"`
}

func ListAuxDeviceUsageLogsWithDB(db *gorm.DB, filter AuxDeviceUsageLogFilter) (AuxDeviceUsageLogListResult, error) {
	if filter.Page <= 0 {
		filter.Page = 1
	}
	if filter.Size <= 0 || filter.Size > 100 {
		filter.Size = 20
	}
	q := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameAuxDeviceUsageLog + " AS ul")
	if sn := strings.ToUpper(strings.TrimSpace(filter.SN)); sn != "" {
		q = q.Where("ul.sn LIKE ?", "%"+sn+"%")
	}
	if filter.UserID > 0 {
		q = q.Where("ul.user_id = ?", filter.UserID)
	}
	if filter.ScriptID > 0 {
		q = q.Where("ul.script_id = ?", filter.ScriptID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return AuxDeviceUsageLogListResult{}, err
	}
	rows := make([]AuxDeviceUsageLogItem, 0)
	err := q.Select("ul.*, COALESCE(u.username, '') AS username, COALESCE(s.name, '') AS script_name, COALESCE(s.short_code, '') AS short_code, COALESCE(d.label, '') AS device_label, COALESCE(d.status, 'normal') AS device_status").
		Joins("LEFT JOIN " + entity.TableNameUser + " AS u ON u.id = ul.user_id").
		Joins("LEFT JOIN " + entity.TableNameUserScript + " AS s ON s.id = ul.script_id").
		Joins("LEFT JOIN " + entity.TableNameAuxDevice + " AS d ON d.sn = ul.sn").
		Order("ul.id DESC").
		Offset((filter.Page - 1) * filter.Size).
		Limit(filter.Size).
		Scan(&rows).Error
	if err != nil {
		return AuxDeviceUsageLogListResult{}, err
	}
	return AuxDeviceUsageLogListResult{Items: rows, Total: total}, nil
}

// loadEmbeddedAuxFirmware reads the build-time compiled CH552 v3 firmware from
// the embedded dist/firmware/ch552-webhid FS (or workspace fallback in dev).
func loadEmbeddedAuxFirmware() (*ParsedAuxFirmware, error) {
	readFile := func(name string) ([]byte, error) {
		embeddedAuxFirmwareMu.RLock()
		efs := embeddedAuxFirmwareFS
		embeddedAuxFirmwareMu.RUnlock()
		if efs != nil {
			if data, err := fs.ReadFile(efs, name); err == nil && len(data) > 0 {
				return data, nil
			}
		}
		for _, base := range []string{
			filepath.Join("web", "public", "firmware", "ch552-webhid"),
			filepath.Join("firmware", "Ch552WebHid"),
			filepath.Join("cmd", "adapter-service", "dist", "firmware", "ch552-webhid"),
		} {
			if data, err := os.ReadFile(filepath.Join(base, name)); err == nil && len(data) > 0 {
				return data, nil
			}
		}
		return nil, os.ErrNotExist
	}

	boot0, err1 := readFile("Boot0.bin")
	onlyA, err2 := readFile("OnlyA.bin")
	copier, err3 := readFile("Boot0Copier.bin")
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, ErrAuxFirmwareNotFound
	}
	ver := ""
	if mraw, err := readFile("manifest.json"); err == nil {
		var m struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(mraw, &m) == nil {
			ver = strings.TrimSpace(m.Version)
		}
	}
	// Construct a tiny JSON bundle so ParseAuxFirmwareUpload verifies all headers & digests identically.
	bundle, _ := json.Marshal(map[string]any{
		"manifest": map[string]any{"version": ver},
		"boot0":    boot0,
		"onlyA":    onlyA,
		"copier":   copier,
	})
	parsed, err := ParseAuxFirmwareUpload("embedded.json", bundle, ver, nil)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

type CurrentAuxFirmwareBundle struct {
	Source   string `json:"source"` // "uploaded" | "embedded"
	ID       int32  `json:"id"`
	Filename string `json:"filename"`
	ParsedAuxFirmware
}

func CurrentAuxFirmwareWithDB(db *gorm.DB) (CurrentAuxFirmwareBundle, error) {
	if db != nil {
		var row entity.AuxFirmwareVersion
		err := db.Session(&gorm.Session{NewDB: true}).
			Where("is_current = ?", true).
			Order("id DESC").
			First(&row).Error
		if err == nil && len(row.Boot0Data) == Ch552Boot0Size && len(row.OnlyAData) == Ch552OnlyASize && len(row.CopierData) == Ch552CopierSize {
			parsed := ParsedAuxFirmware{
				Version:        row.Version,
				Board:          row.Board,
				Protocol:       row.ProtocolVersion,
				LayoutID:       row.LayoutID,
				Boot0Version:   row.Boot0Version,
				Boot0ABI:       row.Boot0Abi,
				Boot1Version:   row.Boot1Version,
				AppVersion:     row.AppVersion,
				CopierVersion:  row.CopierVersion,
				Boot0Data:      row.Boot0Data,
				OnlyAData:      row.OnlyAData,
				CopierData:     row.CopierData,
				FullData:       row.FullData,
				Boot0SHA256:    row.Boot0SHA256,
				OnlyASHA256:    row.OnlyASHA256,
				CopierSHA256:   row.CopierSHA256,
				FullSHA256:     row.FullSHA256,
				Boot0DigestHex: ch552SegmentDigestHex(row.Boot0Data, Ch552Boot0HdrOff),
				OnlyADigestHex: ch552SegmentDigestHex(row.OnlyAData, Ch552OnlyATrlOff),
				ManifestJSON:   row.ManifestJSON,
			}
			if parsed.ManifestJSON == "" || !strings.Contains(parsed.ManifestJSON, `"boot0DigestHex"`) {
				parsed.ManifestJSON = buildAuxFirmwareManifestJSON(parsed)
			}
			return CurrentAuxFirmwareBundle{
				Source:            "uploaded",
				ID:                row.ID,
				Filename:          row.Filename,
				ParsedAuxFirmware: parsed,
			}, nil
		}
	}
	embedded, err := loadEmbeddedAuxFirmware()
	if err != nil {
		return CurrentAuxFirmwareBundle{}, err
	}
	return CurrentAuxFirmwareBundle{
		Source:            "embedded",
		ID:                0,
		Filename:          "Ch552WebHid.zip",
		ParsedAuxFirmware: *embedded,
	}, nil
}

func UploadAuxFirmwareVersionWithDB(db *gorm.DB, admin entity.User, version, filename, remark string, raw []byte, publishNow bool) (entity.AuxFirmwareVersion, error) {
	if db == nil {
		return entity.AuxFirmwareVersion{}, errors.New("数据库不可用")
	}
	var fallback *ParsedAuxFirmware
	if cur, err := CurrentAuxFirmwareWithDB(db); err == nil {
		cp := cur.ParsedAuxFirmware
		fallback = &cp
	}
	parsed, err := ParseAuxFirmwareUpload(filename, raw, version, fallback)
	if err != nil {
		return entity.AuxFirmwareVersion{}, err
	}
	remark = strings.TrimSpace(remark)
	if len(remark) > 255 {
		remark = remark[:255]
	}
	row := entity.AuxFirmwareVersion{
		Version:         parsed.Version,
		Filename:        filepath.Base(strings.TrimSpace(filename)),
		Board:           parsed.Board,
		ProtocolVersion: parsed.Protocol,
		LayoutID:        parsed.LayoutID,
		Boot0Version:    parsed.Boot0Version,
		Boot0Abi:        parsed.Boot0ABI,
		Boot1Version:    parsed.Boot1Version,
		AppVersion:      parsed.AppVersion,
		CopierVersion:   parsed.CopierVersion,
		Boot0SHA256:     parsed.Boot0SHA256,
		OnlyASHA256:     parsed.OnlyASHA256,
		CopierSHA256:    parsed.CopierSHA256,
		FullSHA256:      parsed.FullSHA256,
		Boot0Data:       parsed.Boot0Data,
		OnlyAData:       parsed.OnlyAData,
		CopierData:      parsed.CopierData,
		FullData:        parsed.FullData,
		ManifestJSON:    parsed.ManifestJSON,
		IsCurrent:       publishNow,
		Remark:          remark,
		CreatedBy:       admin.ID,
	}
	err = db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if publishNow {
			if err := tx.Model(&entity.AuxFirmwareVersion{}).Where("is_current = ?", true).Update("is_current", false).Error; err != nil {
				return err
			}
		}
		return tx.Create(&row).Error
	})
	return row, err
}

func ListAuxFirmwareVersionsWithDB(db *gorm.DB) ([]entity.AuxFirmwareVersion, error) {
	items := make([]entity.AuxFirmwareVersion, 0)
	err := db.Session(&gorm.Session{NewDB: true}).
		Select("id, version, filename, board, protocol_version, layout_id, boot0_version, boot0_abi, boot1_version, app_version, copier_version, boot0_sha256, onlya_sha256, copier_sha256, full_sha256, is_current, remark, created_by, created_at").
		Order("id DESC").
		Find(&items).Error
	return items, err
}

func PublishAuxFirmwareVersionWithDB(db *gorm.DB, id int32) (entity.AuxFirmwareVersion, error) {
	var row entity.AuxFirmwareVersion
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAuxFirmwareNotFound
			}
			return err
		}
		if err := tx.Model(&entity.AuxFirmwareVersion{}).Where("is_current = ?", true).Update("is_current", false).Error; err != nil {
			return err
		}
		row.IsCurrent = true
		return tx.Model(&entity.AuxFirmwareVersion{}).Where("id = ?", row.ID).Update("is_current", true).Error
	})
	return row, err
}

func DeleteAuxFirmwareVersionWithDB(db *gorm.DB, id int32) error {
	var row entity.AuxFirmwareVersion
	return db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAuxFirmwareNotFound
			}
			return err
		}
		return tx.Delete(&entity.AuxFirmwareVersion{}, id).Error
	})
}

// AuxFirmwareFileBytes returns the exact requested firmware binary segment.
// Non-admins may only download WebHID update segments (Boot0.bin, OnlyA.bin, Boot0Copier.bin).
// Full 14 KiB Ch552WebHid.bin / .hex is strictly restricted to administrators.
func (b CurrentAuxFirmwareBundle) FileBytes(name string, isAdmin bool) ([]byte, string, error) {
	switch name {
	case "Boot0.bin":
		return b.Boot0Data, "application/octet-stream", nil
	case "OnlyA.bin":
		return b.OnlyAData, "application/octet-stream", nil
	case "Boot0Copier.bin":
		return b.CopierData, "application/octet-stream", nil
	case "Ch552WebHid.bin":
		if !isAdmin {
			return nil, "", ErrScriptForbidden
		}
		return b.FullData, "application/octet-stream", nil
	default:
		return nil, "", fmt.Errorf("%w: %s", ErrAuxFirmwareFileInvalid, name)
	}
}
