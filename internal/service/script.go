package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ScriptReservationFee = 10.0
	// ScriptExchangeMinimumBalance is the spendable balance that must remain
	// after a script's reservation before another launcher ticket can be issued.
	// The reservation itself is returned only when the script is deleted.
	ScriptExchangeMinimumBalance = 9.0
	ScriptExchangeTokenTTL       = 5 * time.Minute
	// ScriptPublicExchangeTokenTTL bounds the automated public launcher
	// handshake (POST START_URL -> immediate POST /exchange-script, 15s HTTP
	// timeout). Keeping this short prevents a weak-network or aborted launch
	// from locking the script out for 5 minutes while leaving the downstream
	// activation ticket at ScriptExchangeTokenTTL (5m) for EXE download/start.
	ScriptPublicExchangeTokenTTL       = 30 * time.Second
	ScriptRunSessionTTL                = 150 * time.Minute
	ScriptVersionMaxBytes        int64 = 64 << 20
	scriptCreateOperation              = "script-create"
	scriptVersionPublishLockKey        = "script_version_publish_lock_v1"
	scriptNameMaxCharacters            = 128 // entity.UserScript.Name is varchar(128).
	ScriptDebugModeParameterKey        = "script.ui.debugMode"
)

// ScriptParametersDebugMode reports whether a script's persisted parameters
// JSON has administrator-enabled developer debug mode turned on.
func ScriptParametersDebugMode(rawJSON string) bool {
	if strings.TrimSpace(rawJSON) == "" {
		return false
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &params); err != nil {
		return false
	}
	return params[ScriptDebugModeParameterKey] == true
}

// sanitizeScriptParametersForOperator enforces that script.ui.debugMode is
// strictly administrator-controlled:
//   - Administrators may explicitly enable (true) or disable (false/absent) it.
//   - Non-administrators can never enable it on create or edit; when editing an
//     existing script whose debug mode was turned on by an administrator, the
//     stored debug flag is preserved untouched.
func sanitizeScriptParametersForOperator(operator entity.User, incoming map[string]any, existingRaw string) map[string]any {
	cleaned := make(map[string]any, len(incoming)+1)
	for key, value := range incoming {
		if key == ScriptDebugModeParameterKey {
			continue
		}
		cleaned[key] = value
	}
	if isAdminUser(operator) {
		if incoming[ScriptDebugModeParameterKey] == true {
			cleaned[ScriptDebugModeParameterKey] = true
		}
		return cleaned
	}
	if ScriptParametersDebugMode(existingRaw) {
		cleaned[ScriptDebugModeParameterKey] = true
	}
	return cleaned
}

func redactAdminOnlyScriptParameters(item *ScriptListItem, operator entity.User) {
	if item == nil || isAdminUser(operator) || strings.TrimSpace(item.Parameters) == "" {
		return
	}
	var params map[string]any
	if err := json.Unmarshal([]byte(item.Parameters), &params); err != nil {
		return
	}
	if _, ok := params[ScriptDebugModeParameterKey]; !ok {
		return
	}
	delete(params, ScriptDebugModeParameterKey)
	if raw, err := json.Marshal(params); err == nil {
		item.Parameters = string(raw)
	}
}

var (
	ErrScriptForbidden                = errors.New("无权限操作脚本")
	ErrScriptBindingsRequired         = errors.New("创建脚本前请绑定手机号和微信")
	ErrScriptNotFound                 = errors.New("脚本不存在")
	ErrScriptVersionNotFound          = errors.New("脚本版本不存在")
	ErrScriptNameRequired             = errors.New("脚本名称不能为空")
	ErrScriptNameTooLong              = errors.New("脚本名称最多 128 个字符")
	ErrScriptDomainRequired           = errors.New("脚本域名不能为空")
	ErrScriptLauncherHTTPSRequired    = errors.New("当前站点无法生成 HTTPS 脚本地址，请通过 HTTPS 打开控制台后重试")
	ErrScriptVersionInvalid           = errors.New("脚本版本无效")
	ErrScriptNativeVersionRequired    = errors.New("请先发布已验证支持新版脚本租约的原生 C 客户端")
	ErrScriptBalanceInsufficient      = errors.New("余额不足，创建脚本需要预扣 ¥10")
	ErrScriptExchangeAlreadyIssued    = errors.New("该脚本已有未使用的兑换令牌，请先使用、等待过期或在控制台点击「销毁客户端」清理")
	ErrScriptTokenBalanceInsufficient = errors.New("可用余额不足 ¥9，暂不能下发脚本兑换令牌；请充值后重试")
	ErrScriptTokenInvalid             = errors.New("脚本兑换令牌无效或已过期")
	ErrScriptTokenRequired            = errors.New("脚本兑换令牌不能为空")
	ErrScriptPriceInvalid             = errors.New("脚本答题计费金额超出可存储范围")
	ErrScriptBillingModeInvalid       = errors.New("脚本计费模式无效")
	ErrScriptEscrowClosePending       = errors.New("冻结金脚本尚需安全结算后关闭")
)

var ErrScriptAgreementRequired = errors.New("current script agreement required")

type ScriptAgreementAcceptance struct {
	Accepted    bool   `json:"accepted"`
	Version     string `json:"version"`
	ContentHash string `json:"content_hash"`
}

type CreateUserScriptInput struct {
	Agreement      *ScriptAgreementAcceptance `json:"agreement,omitempty"`
	IdempotencyKey string                     `json:"-"`
	Name           string                     `json:"name"`
	Instruction    string                     `json:"instruction"`
	Command        string                     `json:"command"`
	VersionID      int32                      `json:"versionId"`
	// UseCurrentRelease is set by the HTTP boundary. Keep VersionID in the
	// fingerprint to replay receipts written for older clients.
	UseCurrentRelease     bool                  `json:"-"`
	Parameters            map[string]any        `json:"parameters"`
	ParametersSchema      int                   `json:"parametersSchema"`
	Description           string                `json:"description"`
	BaseDomain            string                `json:"baseDomain"`
	Scheme                string                `json:"scheme"`
	UseWildcardDomain     *bool                 `json:"useWildcardDomain"`
	DomainFormat          string                `json:"domainFormat,omitempty"`
	LauncherOrigin        *ScriptLauncherOrigin `json:"-"`
	Enabled               *bool                 `json:"enabled"`
	BillingEnabled        *bool                 `json:"billingEnabled"`
	UseTikuPrice          *bool                 `json:"useTikuPrice"`
	BillingUseTikuPrice   *bool                 `json:"billingUseTikuPrice"`
	PresetParams          map[string]any        `json:"presetParams"`
	PriceMultiplier       *float64              `json:"priceMultiplier"`
	AnswerPriceMultiplier *float64              `json:"answerPriceMultiplier"`
	AnswerPrice           float64               `json:"answerPrice"`
	BillingMode           string                `json:"billingMode,omitempty"`
	EntitlementID         int64                 `json:"entitlementId,omitempty"`
	AutoTopUp             bool                  `json:"autoTopUp,omitempty"`
	RunDurationMinutes    int                   `json:"runDurationMinutes,omitempty"`
	NotifyOnDenied        bool                  `json:"notifyOnDenied,omitempty"`
	// RequestSkipBindingCheck 是**客户端可传**的「请跳过绑定门槛」意图
	// （2026-11-17 用户需求：管理员在「我的脚本」里点按钮跳过）。
	//
	// ⚠️ 它本身**不构成**授权 —— 只是一个请求。控制器必须再过一次
	// isAdminUser，通过后才把它翻译成下面的 SkipOwnerBindingCheck。
	// 这是两个字段而不是一个的原因正是要区分「用户的意图」与「已批准的决定」：
	// 合成一个字段会让「客户端塞了值」与「服务端批准了」在代码上无法区分，
	// 那是这类越权缺陷最常见的来源。
	RequestSkipBindingCheck bool `json:"skipBindingCheck,omitempty"`
	// SkipOwnerBindingCheck 由**管理员管理视图**的调用方置真（诉求 ②）。
	//
	// 「脚本管理」是管理员看的运维视图，给用户设手机的合规门槛放这里没有意义：
	// 管理员一旦没绑手机/微信就整块功能不可用，而他做的是账号侧的管理动作。
	//
	// ⚠️ 它**不是**从请求体读的（json:"-"），必须由控制器在确认「调用者确为管理员
	// 且走的是管理入口」之后显式置真。否则用户只要在 payload 里加一个字段
	// 就能绕过自己的绑定约束 —— 那正是这一条最容易写错的地方。
	SkipOwnerBindingCheck bool `json:"-"`
}

type UpdateUserScriptInput struct {
	Renewal                 *ScriptRenewalInput `json:"renewal,omitempty"`
	IdempotencyKey          string              `json:"-"`
	RequestSkipBindingCheck bool                `json:"skipBindingCheck,omitempty"`
	SkipOwnerBindingCheck   bool                `json:"-"`

	Name                  string         `json:"name"`
	Instruction           string         `json:"instruction"`
	Command               string         `json:"command"`
	Parameters            map[string]any `json:"parameters"`
	ParametersSchema      int            `json:"parametersSchema"`
	PresetParams          map[string]any `json:"presetParams"`
	Description           *string        `json:"description"`
	BaseDomain            string         `json:"baseDomain"`
	Scheme                string         `json:"scheme"`
	UseWildcardDomain     *bool          `json:"useWildcardDomain"`
	Enabled               *bool          `json:"enabled"`
	BillingEnabled        *bool          `json:"billingEnabled"`
	UseTikuPrice          *bool          `json:"useTikuPrice"`
	BillingUseTikuPrice   *bool          `json:"billingUseTikuPrice"`
	PriceMultiplier       *float64       `json:"priceMultiplier"`
	AnswerPriceMultiplier *float64       `json:"answerPriceMultiplier"`
	AnswerPrice           *float64       `json:"answerPrice"`
	AutoTopUp             *bool          `json:"autoTopUp,omitempty"`
	RunDurationMinutes    *int           `json:"runDurationMinutes,omitempty"`
	NotifyOnDenied        *bool          `json:"notifyOnDenied,omitempty"`
}

type ScriptListItem struct {
	ShortRemainingSupported bool   `gorm:"-" json:"shortRemainingSupported"`
	LinkRevision            string `gorm:"-" json:"linkRevision"`
	AgreementSigned         bool   `gorm:"-" json:"agreementSigned"`
	entity.UserScript
	Username              string                        `json:"username,omitempty"`
	Version               string                        `json:"version"`
	VersionSHA256         string                        `json:"versionSha256"`
	Command               string                        `json:"command"`
	Commands              *ScriptCommandSet             `gorm:"-" json:"commands,omitempty"`
	CompatibilityCommand  string                        `gorm:"-" json:"compatibilityCommand,omitempty"`
	HTACommand            string                        `gorm:"-" json:"htaCommand,omitempty"`
	DownloadURL           string                        `json:"downloadUrl"`
	ShortAuthorization    *ScriptShortAuthorizationView `gorm:"-" json:"shortAuthorization,omitempty"`
	LauncherAuthorization *ScriptShortAuthorizationView `gorm:"-" json:"launcherAuthorization,omitempty"`
	EscrowAvailableMicros *int64                        `json:"escrowAvailableMicros,omitempty"`
	EscrowBalance         string                        `json:"escrowBalance,omitempty"`
	RunConsumedAt         *time.Time                    `gorm:"-" json:"runConsumedAt,omitempty"`

	EscrowNeedsReconciliation bool   `gorm:"-" json:"escrowNeedsReconciliation,omitempty"`
	EscrowSettlementState     string `gorm:"-" json:"escrowSettlementState,omitempty"`

	// RevokeNotice 是「我的脚本」通知区的一条提示；nil = 无需提示。
	//
	// 用指针而不是值：前端要能区分「后端说没事」（字段存在且为空）
	// 与「后端漏了这个字段」（undefined）。前者不该渲染任何东西，
	// 后者应该在前端测试里被发现 —— 用值类型两者会被 JSON 省略成一样。
	//
	// 取值见 service.BuildScriptRevokeNotice。
	//
	// ⚠️ `gorm:"-"` 不可省：本结构体被 GORM 直接 Find(&[]ScriptListItem) 用作
	// 查询目标，没有这个标记时 GORM 会把 RevokeNotice 当成**关联字段**去推断
	// 外键，报 "define a valid foreign key for relations"。本字段完全由
	// attachScriptRevokeNotices 在查询之后填充，不参与任何 SQL。
	RevokeNotice *ScriptRevokeNotice `gorm:"-" json:"revokeNotice,omitempty"`
}

type ScriptExchangeGrant struct {
	ShortCode    string    `json:"shortCode"`
	Token        string    `json:"token"`
	ExpiresAt    time.Time `json:"expiresAt"`
	LaunchOrigin string    `json:"-"`
}

type ScriptExchangeResult struct {
	ScriptID            int32                     `json:"scriptId"`
	Name                string                    `json:"name"`
	Instruction         string                    `json:"instruction"`
	Parameters          map[string]any            `json:"parameters"`
	VersionID           int32                     `json:"-"`
	OptionsSchema       int                       `json:"-"`
	Capabilities        ScriptReleaseCapabilities `json:"-"`
	Version             string                    `json:"version"`
	Filename            string                    `json:"filename"`
	DownloadURL         string                    `json:"downloadUrl"`
	ActivationToken     string                    `json:"activationToken"`
	ActivationExpiresAt time.Time                 `json:"activationExpiresAt"`
	CommandURL          string                    `json:"commandUrl"`
	BootstrapURL        string                    `json:"bootstrapUrl"`
	LaunchOrigin        string                    `json:"-"`
	ExecutableSHA256    string                    `json:"-"`
	BillingMode         string                    `json:"-"`
	NotifyOnDenied      bool                      `json:"-"`
	HTAHTTP             bool                      `json:"-"`
}

const scriptVersionListColumns = "sv.id, sv.version, sv.filename, sv.sha256, sv.size_bytes, sv.is_current, sv.native_lease_protocol, sv.created_by, sv.created_at"

func scriptVersionListQuery(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameScriptVersion+" AS sv").
		Where("(sv.is_current = ? OR sv.upload_history_hidden_at IS NULL)", true).Order("sv.id DESC")
}

func ListScriptVersionsWithDB(db *gorm.DB) ([]entity.ScriptVersion, error) {
	versions := make([]entity.ScriptVersion, 0)
	err := scriptVersionListQuery(db).Select(scriptVersionListColumns).Find(&versions).Error
	return versions, err
}

type ScriptVersionUploadRecord struct {
	entity.ScriptVersion
	UploaderUsername    string `json:"uploaderUsername,omitempty"`
	UploadHistoryHidden bool   `json:"uploadHistoryHidden,omitempty"`
}

// ListScriptVersionUploadsWithDB enriches the admin list without dropping releases
// whose uploader no longer has a visible user record.
func ListScriptVersionUploadsWithDB(db *gorm.DB) ([]ScriptVersionUploadRecord, error) {
	versions := make([]ScriptVersionUploadRecord, 0)
	err := scriptVersionListQuery(db).
		Select(scriptVersionListColumns + ", COALESCE(uploader.username, '') AS uploader_username, (sv.upload_history_hidden_at IS NOT NULL) AS upload_history_hidden").
		Joins("LEFT JOIN " + entity.TableNameUser + " AS uploader ON uploader.id = sv.created_by AND uploader.deleted_at IS NULL").
		Find(&versions).Error
	return versions, err
}

// HideScriptVersionUploadsWithDB removes one or all rows from the upload
// history. Release rows (and their current flags) stay intact so already-issued
// download tickets can still resolve their immutable EXE by ID.
func HideScriptVersionUploadsWithDB(db *gorm.DB, admin entity.User, id *int32) error {
	if !isAdminUser(admin) {
		return ErrScriptForbidden
	}
	uploads := db.Session(&gorm.Session{NewDB: true}).Model(&entity.ScriptVersion{}).Where("upload_history_hidden_at IS NULL")
	if id != nil {
		uploads = uploads.Where("id = ?", *id)
	}
	return uploads.UpdateColumn("upload_history_hidden_at", time.Now()).Error
}

// The publishing upsert creates or locks a shared database row, including
// during first publication. Creation locks the same row without writing to it.
func lockScriptVersionPublication(tx *gorm.DB) error {
	lock := entity.SystemSetting{Key: scriptVersionPublishLockKey}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"key"}),
	}).Create(&lock).Error
}

func lockScriptVersionForCreation(tx *gorm.DB) error {
	// Production SQLite opens write transactions with BEGIN IMMEDIATE, so a
	// publisher cannot interleave. MySQL locks the shared row before user rows.
	if tx.Dialector.Name() == "sqlite" {
		return nil
	}
	var lock entity.SystemSetting
	// No row is normal before first publication (or on a historical catalog);
	// the later locking read also protects the selected release in that case.
	return tx.Select("key").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where(&entity.SystemSetting{Key: scriptVersionPublishLockKey}).Limit(1).Find(&lock).Error
}

func UploadScriptVersionWithDB(db *gorm.DB, admin entity.User, version, filename string, data []byte, nativeLease ...bool) (entity.ScriptVersion, error) {
	native := len(nativeLease) == 1 && nativeLease[0]
	return UploadScriptVersionWithManifestWithDB(db, admin, version, filename, data, native, nil)
}

// UploadScriptVersionWithManifestWithDB stores an immutable executable release
// and, when supplied for a native release, the build-generated parameter
// capability manifest whose digest must match this exact executable.
func UploadScriptVersionWithManifestWithDB(db *gorm.DB, admin entity.User, version, filename string, data []byte, native bool, manifestData []byte) (entity.ScriptVersion, error) {
	if !isAdminUser(admin) {
		return entity.ScriptVersion{}, ErrScriptForbidden
	}
	filename = strings.TrimSpace(filename)
	if !strings.EqualFold(filepathExt(filename), ".exe") || len(data) < 2 || data[0] != 'M' || data[1] != 'Z' || int64(len(data)) > ScriptVersionMaxBytes {
		return entity.ScriptVersion{}, ErrScriptVersionInvalid
	}
	sum := sha256.Sum256(data)
	exeSHA := hex.EncodeToString(sum[:])
	optionsSchema := 0
	capabilitiesJSON := ""
	capabilitiesSHA := ""
	var capabilities ScriptReleaseCapabilities
	if native && len(manifestData) == 0 {
		embedded, found, extractErr := extractEmbeddedScriptOptionsManifest(data)
		if extractErr != nil {
			return entity.ScriptVersion{}, fmt.Errorf("%w：%v", ErrScriptManifestInvalid, extractErr)
		}
		if found {
			manifestData = embedded
		}
	}
	if native && len(manifestData) > 0 {
		parsed, digest, err := ParseScriptOptionsManifest(manifestData, exeSHA)
		if err != nil {
			return entity.ScriptVersion{}, err
		}
		rawCapabilities, err := json.Marshal(parsed)
		if err != nil {
			return entity.ScriptVersion{}, err
		}
		capabilities = parsed
		optionsSchema = parsed.SnapshotSchema
		capabilitiesJSON = string(rawCapabilities)
		capabilitiesSHA = digest
	}
	upload := entity.ScriptVersion{Version: version, Filename: safeScriptFilename(filename), SHA256: exeSHA, SizeBytes: int64(len(data)), IsCurrent: true, NativeLeaseProtocol: native, OptionsSchema: optionsSchema, CapabilitiesJSON: capabilitiesJSON, CapabilitiesSHA256: capabilitiesSHA, CreatedBy: admin.ID}
	result := upload
	result.Data = append([]byte(nil), data...)
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if err := lockScriptVersionPublication(tx); err != nil {
			return err
		}
		// The release switch is all-or-nothing. Refuse to move scripts whose
		// schema-1 interaction snapshot the new executable cannot represent;
		// otherwise a successful publish would silently discard their intent.
		var affected []struct {
			ID               int32
			Parameters       string
			ParametersSchema int
		}
		affectedQuery := tx.Model(&entity.UserScript{}).Select("id, parameters, parameters_schema").Where("deleted_at IS NULL")
		if native {
			affectedQuery = affectedQuery.Where("billing_mode IN ?", []string{entity.ScriptBillingModeEscrow, entity.ScriptBillingModeActivation})
		} else {
			affectedQuery = affectedQuery.Where("billing_mode = ?", "")
		}
		if err := affectedQuery.Find(&affected).Error; err != nil {
			return err
		}
		if native {
			incompatible := 0
			for _, item := range affected {
				if item.ParametersSchema != ScriptParametersSchemaCurrent {
					continue
				}
				var parameters map[string]any
				if strings.TrimSpace(item.Parameters) != "" {
					if err := json.Unmarshal([]byte(item.Parameters), &parameters); err != nil {
						incompatible++
						continue
					}
				}
				if err := ValidateScriptParametersForRelease(parameters, item.ParametersSchema, capabilities); err != nil {
					incompatible++
				}
			}
			if incompatible > 0 {
				return fmt.Errorf("%w：新版 EXE 不支持 %d 个已有脚本的参数配置，发布已取消", ErrScriptParametersIncompatible, incompatible)
			}
		}
		if err := tx.Model(&entity.ScriptVersion{}).
			Where("is_current = ? AND native_lease_protocol = ?", true, native).
			UpdateColumn("is_current", false).Error; err != nil {
			return err
		}
		// Even identical uploads get their own immutable ID, timestamp and
		// uploader. The optional label does not identify an artifact or lane.
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		// Only advance the compatible lane. Uploading a frozen/legacy binary
		// cannot silently replace the native runtime for managed scripts.
		target := tx.Model(&entity.UserScript{}).Where("deleted_at IS NULL AND version_id <> ?", result.ID)
		if native {
			target = target.Where("billing_mode IN ?", []string{entity.ScriptBillingModeEscrow, entity.ScriptBillingModeActivation})
		} else {
			target = target.Where("billing_mode = ?", "")
		}
		return target.Updates(map[string]any{"version_id": result.ID, "updated_at": time.Now()}).Error
	})
	return result, err
}

func CreateUserScriptWithDB(db *gorm.DB, operator entity.User, input CreateUserScriptInput) (ScriptListItem, error) {
	if db == nil {
		return ScriptListItem{}, errors.New("数据库不可用")
	}
	mode := input.BillingMode
	if mode != "" && mode != entity.ScriptBillingModeEscrow && mode != entity.ScriptBillingModeActivation {
		return ScriptListItem{}, ErrScriptBillingModeInvalid
	}
	if input.RunDurationMinutes < 0 || input.RunDurationMinutes > int(ScriptRunSessionTTL/time.Minute) {
		return ScriptListItem{}, ErrScriptDurationInvalid
	}
	if mode != "" && input.LauncherOrigin == nil && normalizeScriptScheme(input.Scheme) != "https" {
		return ScriptListItem{}, ErrScriptDomainUnavailable
	}
	if mode == entity.ScriptBillingModeActivation && input.EntitlementID <= 0 {
		return ScriptListItem{}, ErrScriptBillingModeInvalid
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return ScriptListItem{}, ErrScriptNameRequired
	}
	if utf8.RuneCountInString(name) > scriptNameMaxCharacters {
		return ScriptListItem{}, ErrScriptNameTooLong
	}
	baseDomain := normalizeScriptDomain(input.BaseDomain)
	if input.LauncherOrigin == nil {
		if baseDomain == "" {
			return ScriptListItem{}, ErrScriptDomainRequired
		}
		if err := validateScriptBaseDomain(baseDomain); err != nil {
			return ScriptListItem{}, err
		}
	}
	if !input.UseCurrentRelease && input.VersionID <= 0 {
		return ScriptListItem{}, ErrScriptVersionNotFound
	}
	if math.IsNaN(input.AnswerPrice) || math.IsInf(input.AnswerPrice, 0) || input.AnswerPrice < 0 {
		return ScriptListItem{}, errors.New("脚本答题单价必须是大于或等于 0 的有效金额")
	}
	if input.AnswerPrice >= 1_000_000_000_000 {
		return ScriptListItem{}, errors.New("脚本答题单价超出可存储范围")
	}
	multiplier := 1.0
	if input.PriceMultiplier != nil {
		multiplier = *input.PriceMultiplier
	} else if input.AnswerPriceMultiplier != nil {
		multiplier = *input.AnswerPriceMultiplier
	}
	if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier < 0 {
		return ScriptListItem{}, errors.New("脚本答题倍率必须是大于或等于 0 的有效数字")
	}
	if multiplier >= 1_000_000_000_000 {
		return ScriptListItem{}, errors.New("脚本答题倍率超出可存储范围")
	}
	rawParameterValues := input.Parameters
	if rawParameterValues == nil {
		rawParameterValues = input.PresetParams
	}
	parametersSchema := 0
	if input.ParametersSchema != 0 {
		if input.ParametersSchema != ScriptParametersSchemaCurrent {
			return ScriptListItem{}, scriptParameterError("脚本交互设置版本不受支持，请刷新页面后重试。")
		}
		normalized, err := NormalizeScriptInteractionParameters(rawParameterValues)
		if err != nil {
			return ScriptListItem{}, err
		}
		rawParameterValues = normalized
		parametersSchema = ScriptParametersSchemaCurrent
	}
	parameterValues := sanitizeScriptParametersForOperator(operator, rawParameterValues, "")
	parameters, err := json.Marshal(parameterValues)
	if err != nil {
		return ScriptListItem{}, err
	}
	var requestFingerprint []byte
	idempotencyKey := strings.TrimSpace(input.IdempotencyKey)
	if idempotencyKey != "" {
		// Serialize the bound input before replacing the legacy address fields,
		// so a completed pre-upgrade receipt can match the same request.
		requestFingerprint, err = json.Marshal(input)
		if err != nil {
			return ScriptListItem{}, err
		}
	}
	if input.LauncherOrigin != nil {
		input.Scheme, input.Description = "https", ""
	}
	var result ScriptListItem
	err = db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if err := lockScriptVersionForCreation(tx); err != nil {
			return err
		}
		var user entity.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, operator.ID).Error; err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(user.Status), "enabled") {
			return ErrScriptForbidden
		}
		scope := fmt.Sprintf("script-create:user:%d", user.ID)
		// 诉求 ②：管理员管理视图不校验被管理账号的手机/微信绑定。
		//
		// 这是一条**共享**的服务层校验，所以按调用来源（SkipOwnerBindingCheck）
		// 分流，而不是一刀切删掉 —— 用户侧「我的脚本」的绑定门槛保留，
		// 理由见 ValidateScriptOwnerBinding 的注释。
		if !input.SkipOwnerBindingCheck && !scriptOwnerBound(user) {
			// A binding can change after authentication. A matching completed
			// receipt is a read, but an expired/missing receipt cannot create a
			// claim or mutate the wallet while the account is unbound.
			result, err = readScriptCreationReceiptWithDB(tx, user.ID, scope, idempotencyKey, requestFingerprint)
			return err
		}
		var claimID int64
		if idempotencyKey != "" {
			claim, created, err := ClaimIdempotencyWithDB(tx, scope, scriptCreateOperation, idempotencyKey, requestFingerprint)
			if err != nil {
				return err
			}
			if !created {
				// Store only the object ID, not parameters or the launcher
				// capability. Read the same owner's current object on replay.
				result, err = replayScriptCreationReceiptWithDB(tx, user.ID, claim)
				return err
			}
			claimID = claim.ID
		}
		var version entity.ScriptVersion
		releases := tx.Omit("Data").Clauses(clause.Locking{Strength: "UPDATE"})
		if input.UseCurrentRelease {
			releases = releases.Where("is_current = ? AND native_lease_protocol = ?", true, mode != "").Order("id DESC")
		} else {
			releases = releases.Where("id = ?", input.VersionID)
		}
		if err := releases.First(&version).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptVersionNotFound
			}
			return err
		}
		if !version.IsCurrent {
			return ErrScriptVersionInvalid
		}
		if mode != "" && !version.NativeLeaseProtocol {
			return ErrScriptNativeVersionRequired
		}
		if parametersSchema == ScriptParametersSchemaCurrent {
			var capabilities ScriptReleaseCapabilities
			if version.OptionsSchema == ScriptParametersSchemaCurrent && strings.TrimSpace(version.CapabilitiesJSON) != "" {
				if err := json.Unmarshal([]byte(version.CapabilitiesJSON), &capabilities); err != nil {
					return fmt.Errorf("%w：发布能力清单损坏", ErrScriptParameterCapability)
				}
			}
			if err := ValidateScriptParametersForRelease(parameterValues, parametersSchema, capabilities); err != nil {
				return err
			}
		}
		var locator *string
		var useWildcard bool
		launcherScheme := normalizeScriptScheme(input.Scheme)
		authorizationSettings, err := GetScriptDomainSettingsWithDB(tx)
		if err != nil {
			return err
		}
		if input.LauncherOrigin != nil {
			baseDomain, locator, useWildcard, launcherScheme, err = generateScriptLauncherAddress(tx, authorizationSettings, input.DomainFormat, *input.LauncherOrigin)
			if err != nil {
				return err
			}
			input.Scheme = launcherScheme
		} else {
			if err := authorizationSettings.validateDomainAllowed(baseDomain); err != nil {
				return err
			}
			useWildcard = defaultScriptUseWildcardWithDB(tx, baseDomain)
			if input.UseWildcardDomain != nil {
				useWildcard = *input.UseWildcardDomain
			}
		}
		before := util.RoundMoney(user.Balance)
		after := before
		if mode == "" {
			if before < ScriptReservationFee {
				return ErrScriptBalanceInsufficient
			}
			after = util.RoundMoney(before - ScriptReservationFee)
			updated := tx.Model(&entity.User{}).Where("id = ? AND balance = ?", user.ID, user.Balance).Update("balance", after)
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return errors.New("脚本预扣余额已变化，请重试")
			}
		}
		key, err := randomScriptSecret(32)
		if err != nil {
			return err
		}
		shortCode, err := uniqueScriptShortCode(tx)
		if err != nil {
			return err
		}
		linkID, err := randomScriptSecret(16)
		if err != nil {
			return err
		}
		script := entity.UserScript{LongAddressID: linkID, UserID: user.ID, VersionID: version.ID, Name: name, Parameters: string(parameters), ParametersSchema: parametersSchema, Description: strings.TrimSpace(input.Description), BaseDomain: baseDomain, Scheme: normalizeScriptScheme(input.Scheme), UseWildcardDomain: useWildcard, LauncherLocator: locator, LauncherBearerEnabled: locator != nil, Enabled: true, BillingEnabled: true, UseTikuPrice: true, AnswerPriceMultiplier: util.RoundMoney(multiplier), AnswerPrice: util.RoundMoney(input.AnswerPrice), ShortCode: shortCode, AccessKey: key, ReservedFee: ScriptReservationFee}
		if !*authorizationSettings.AllowFullNeverExpire {
			expires := time.Now().Add(24 * time.Hour)
			script.LauncherExpiresAt = &expires
		}
		if input.Enabled != nil {
			script.Enabled = *input.Enabled
		}
		if input.BillingEnabled != nil {
			script.BillingEnabled = *input.BillingEnabled
		}
		if useTikuPrice := input.UseTikuPrice; useTikuPrice != nil {
			script.UseTikuPrice = *useTikuPrice
		} else if input.BillingUseTikuPrice != nil {
			script.UseTikuPrice = *input.BillingUseTikuPrice
		}
		if mode != "" {
			script.BillingMode = mode
			script.EscrowWorkTracked = mode == entity.ScriptBillingModeEscrow
			script.RunDurationMinutes = input.RunDurationMinutes
			script.NotifyOnDenied = input.NotifyOnDenied
			script.AutoTopUp = mode == entity.ScriptBillingModeEscrow && input.AutoTopUp
			script.BillingEnabled = mode == entity.ScriptBillingModeEscrow
			script.UseTikuPrice = false
			script.AnswerPrice, script.AnswerPriceMultiplier = 0, 0
		}
		// Store only the locator. The owner view derives the purpose-separated
		// launcher capability; a one-use exchange must never disclose it.
		script.LauncherProtocolVersion = 2
		script.Instruction = BuildScriptCommandURL(script)
		if scriptLauncherLocalHTTP(script) {
			if err := authorizationSettings.validateLocalHTTPLauncherAddress(script.Instruction); err != nil {
				return err
			}
		} else if err := authorizationSettings.validateAddressNotDenied(script.Instruction); err != nil {
			return err
		}
		if err := checkScriptAddressAvailable(tx, script.Instruction, scriptAddressFull, 0); err != nil {
			return err
		}
		// Bind this creation to an immutable release, independently of login
		// consent and binding exemptions. Completed replays return above.
		releaseID, err := verifyScriptAgreement(tx, input.Agreement)
		if err != nil {
			return err
		}
		script.AgreementReleaseID = &releaseID
		if err := tx.Create(&script).Error; err != nil {
			return err
		}
		if err := reserveScriptAddress(tx, script.Instruction, scriptAddressFull, script.ID); err != nil {
			return err
		}
		if mode != "" {
			// GORM's legacy default is 10. Clear it explicitly before commit;
			// the new holds are tracked only in the dedicated ledger.
			if err := tx.Model(&script).UpdateColumn("reserved_fee", 0).Error; err != nil {
				return err
			}
			script.ReservedFee = 0
			switch mode {
			case entity.ScriptBillingModeEscrow:
				if _, err := FreezeScriptEscrowOnCreateInTx(tx, script.ID, user.ID); err != nil {
					return err
				}
			case entity.ScriptBillingModeActivation:
				if err := BindScriptActivationEntitlementInTx(tx, user.ID, input.EntitlementID, script.ID); err != nil {
					return err
				}
			}
		}
		plainToken := "tk_" + key
		tokenPrefix := plainToken
		if len(tokenPrefix) > 12 {
			tokenPrefix = tokenPrefix[:12]
		}
		accessToken := entity.AccessToken{UserID: user.ID, ScriptID: script.ID, Name: "script:" + fmt.Sprint(script.ID), TokenHash: hashScriptSecret(plainToken), TokenPrefix: tokenPrefix, TokenValue: plainToken, Status: "enabled", Remark: "脚本专用令牌"}
		if err := tx.Create(&accessToken).Error; err != nil {
			return err
		}
		if err := tx.Model(&script).Update("access_token_id", accessToken.ID).Error; err != nil {
			return err
		}
		script.AccessTokenID = accessToken.ID
		ledger := entity.BillingRecord{UserID: user.ID, Type: "script_reservation", Provider: "script", Amount: ScriptReservationFee, BalanceBefore: before, BalanceAfter: after, RequestID: fmt.Sprintf("script_create_%d", script.ID), Remark: "创建脚本预扣费用"}
		if mode == "" {
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
		}
		cat, _ := GetBootstrapReleaseCatalogWithDB(tx)
		result = decorateScriptItem(ScriptListItem{UserScript: script, Username: user.Username, Version: version.Version, VersionSHA256: version.SHA256}, authorizationSettings, cat)
		result.LauncherAuthorization = scriptLauncherAuthorizationView(script, authorizationSettings, cat)
		if mode == entity.ScriptBillingModeEscrow {
			if err := attachScriptEscrowBalanceWithDB(tx, &result); err != nil {
				return err
			}
		}
		if claimID > 0 {
			return CompleteIdempotencyWithDB(tx, claimID, 200, []byte(fmt.Sprintf("{\"ID\":%d}", script.ID)))
		}
		return nil
	})
	if err == nil {
		redactAdminOnlyScriptParameters(&result, operator)
	}
	if err == nil && mode == "" {
		if _, levelErr := ReconcileUserLevelWithDB(db, operator.ID, entity.UserLevelTriggerConsumption); levelErr != nil {
			logger.SysWarn(fmt.Sprintf("脚本预扣后等级重评失败（不影响创建）userId=%d: %v", operator.ID, levelErr))
		}
	}
	return result, err
}

func readScriptCreationReceiptWithDB(db *gorm.DB, ownerID int32, scope, key string, request []byte) (ScriptListItem, error) {
	if key == "" || len(key) > 256 {
		return ScriptListItem{}, ErrScriptBindingsRequired
	}
	var receipt entity.IdempotencyRecord
	err := db.Where("scope_hash = ? AND operation = ? AND key_hash = ? AND status = ? AND expires_at > ?",
		hashIdempotencyValue(scope), scriptCreateOperation, hashIdempotencyValue(key), IdempotencyStatusSucceeded, time.Now()).First(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ScriptListItem{}, ErrScriptBindingsRequired
	}
	if err != nil {
		return ScriptListItem{}, err
	}
	if receipt.RequestHash != hashIdempotencyValue(string(request)) {
		return ScriptListItem{}, ErrIdempotencyConflict
	}
	return replayScriptCreationReceiptWithDB(db, ownerID, receipt)
}

func replayScriptCreationReceiptWithDB(db *gorm.DB, ownerID int32, claim entity.IdempotencyRecord) (ScriptListItem, error) {
	var receipt struct{ ID int32 }
	if claim.Status != IdempotencyStatusSucceeded || json.Unmarshal([]byte(claim.ResponseJSON), &receipt) != nil || receipt.ID <= 0 {
		return ScriptListItem{}, ErrIdempotencyPending
	}
	return loadScriptListItemWithDB(db, receipt.ID, ownerID)
}

func loadScriptListItemWithDB(db *gorm.DB, scriptID, userID int32) (ScriptListItem, error) {
	var item ScriptListItem
	err := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameUserScript+" AS user_scripts").
		Select("user_scripts.*, users.username AS username, script_versions.version AS version, script_versions.sha256 AS version_sha256").
		Joins("LEFT JOIN users ON users.id = user_scripts.user_id").
		Joins("LEFT JOIN script_versions ON script_versions.id = user_scripts.version_id").
		Where("user_scripts.id = ? AND user_scripts.user_id = ? AND user_scripts.deleted_at IS NULL", scriptID, userID).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ScriptListItem{}, ErrScriptNotFound
	}
	if err != nil {
		return ScriptListItem{}, err
	}
	if err := attachScriptEscrowBalanceWithDB(db, &item); err != nil {
		return ScriptListItem{}, err
	}
	displaySettings := scriptDisplaySettings(db)
	cat, _ := GetBootstrapReleaseCatalogWithDB(db)
	item = decorateScriptItem(item, displaySettings, cat)
	item.ShortAuthorization = scriptShortAuthorizationView(item.UserScript, displaySettings, cat)
	item.LauncherAuthorization = scriptLauncherAuthorizationView(item.UserScript, displaySettings, cat)
	items := []ScriptListItem{item}
	if err := checkScriptListAgreements(db, items); err != nil {
		return ScriptListItem{}, err
	}
	if err := attachScriptRunConsumption(db, items); err != nil {
		return ScriptListItem{}, err
	}
	if err := attachEscrowSettlementStates(db, items); err != nil {
		return ScriptListItem{}, err
	}
	return items[0], nil
}

func attachScriptEscrowBalanceWithDB(db *gorm.DB, item *ScriptListItem) error {
	if item.BillingMode != entity.ScriptBillingModeEscrow {
		return nil
	}
	var escrow entity.ScriptEscrow
	if err := db.Session(&gorm.Session{NewDB: true}).Select("available_micros").
		Where("script_id = ? AND user_id = ?", item.ID, item.UserID).Take(&escrow).Error; err != nil {
		return err
	}
	item.EscrowAvailableMicros = &escrow.AvailableMicros
	item.EscrowBalance = formatScriptEscrowMicros(escrow.AvailableMicros)
	return nil
}

func scriptListScope(db *gorm.DB, operator entity.User, all bool) *gorm.DB {
	query := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameUserScript + " AS user_scripts").
		Where("user_scripts.deleted_at IS NULL")
	if !(all && isAdminUser(operator)) {
		query = query.Where("user_scripts.user_id = ?", operator.ID)
	}
	return query
}

func scriptListProjection(query *gorm.DB) *gorm.DB {
	return query.Select("user_scripts.*, users.username AS username, script_versions.version AS version, script_versions.sha256 AS version_sha256").
		Joins("LEFT JOIN users ON users.id = user_scripts.user_id").
		Joins("LEFT JOIN script_versions ON script_versions.id = user_scripts.version_id").
		Order("user_scripts.id DESC")
}

func ListUserScriptsWithDB(db *gorm.DB, operator entity.User, all bool) ([]ScriptListItem, error) {
	query := scriptListProjection(scriptListScope(db, operator, all))
	return loadUserScriptListItems(db, query, operator)
}

func ListUserScriptPageWithDB(db *gorm.DB, operator entity.User, all bool, page, pageSize int) (ConsoleListPage[ScriptListItem], error) {
	result := ConsoleListPage[ScriptListItem]{Items: []ScriptListItem{}, Page: page, PageSize: pageSize}
	offset, err := ConsoleListOffset(page, pageSize)
	if err != nil {
		return result, err
	}
	var ids []int32
	if err := scriptListScope(db, operator, all).Order("user_scripts.id DESC").
		Limit(pageSize+1).Offset(offset).Pluck("user_scripts.id", &ids).Error; err != nil {
		return result, err
	}
	ids, result.HasNext = splitConsolePageIDs(ids, pageSize)
	if len(ids) > 0 {
		query := scriptListProjection(scriptListScope(db, operator, all)).Where("user_scripts.id IN ?", ids)
		result.Items, err = loadUserScriptListItems(db, query, operator)
	}
	return result, err
}

type ScriptListSummary struct {
	Total    int64   `json:"total"`
	Enabled  int64   `json:"enabled"`
	Reserved float64 `json:"reserved"`
}

func GetUserScriptListSummaryWithDB(db *gorm.DB, operator entity.User, all bool) (ScriptListSummary, error) {
	var summary ScriptListSummary
	err := scriptListScope(db, operator, all).Select(`COUNT(*) AS total,
		COALESCE(SUM(CASE WHEN user_scripts.enabled THEN 1 ELSE 0 END),0) AS enabled,
		COALESCE(SUM(user_scripts.reserved_fee),0) AS reserved`).Scan(&summary).Error
	return summary, err
}

func loadUserScriptListItems(db, query *gorm.DB, operator entity.User) ([]ScriptListItem, error) {
	result := make([]ScriptListItem, 0)
	if err := query.Find(&result).Error; err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return result, nil
	}
	escrowIDs := make([]int32, 0)
	for _, item := range result {
		if item.BillingMode == entity.ScriptBillingModeEscrow {
			escrowIDs = append(escrowIDs, item.ID)
		}
	}
	escrowByID := make(map[int32]entity.ScriptEscrow, len(escrowIDs))
	if len(escrowIDs) > 0 {
		var balances []entity.ScriptEscrow
		if err := db.Session(&gorm.Session{NewDB: true}).Select("script_id", "user_id", "available_micros").
			Where("script_id IN ?", escrowIDs).Find(&balances).Error; err != nil {
			return nil, err
		}
		for _, balance := range balances {
			escrowByID[balance.ScriptID] = balance
		}
	}
	settings := scriptDisplaySettings(db)
	cat, _ := GetBootstrapReleaseCatalogWithDB(db)
	for i := range result {
		result[i] = decorateScriptItem(result[i], settings, cat)
		redactAdminOnlyScriptParameters(&result[i], operator)
		if balance, ok := escrowByID[result[i].ID]; ok && balance.UserID == result[i].UserID {
			result[i].EscrowAvailableMicros = &balance.AvailableMicros
			result[i].EscrowBalance = formatScriptEscrowMicros(balance.AvailableMicros)
		}
		if result[i].UserID != operator.ID && !isAdminUser(operator) {
			result[i].Command, result[i].Instruction, result[i].CompatibilityCommand, result[i].HTACommand = "", "", "", ""
			result[i].Commands = nil
			result[i].DownloadURL = ""
		} else {
			result[i].ShortAuthorization = scriptShortAuthorizationView(result[i].UserScript, settings, cat)
			result[i].LauncherAuthorization = scriptLauncherAuthorizationView(result[i].UserScript, settings, cat)
		}
	}
	if err := checkScriptListAgreements(db, result); err != nil {
		return nil, err
	}
	if err := attachScriptRunConsumption(db, result); err != nil {
		return nil, err
	}
	if err := attachEscrowSettlementStates(db, result); err != nil {
		return nil, err
	}
	// 撤销通知（2026-11-17）：一次批量查询覆盖全部脚本，不做 N+1。
	//
	// 只取**最近一条**会话（按 id 倒序）作为该脚本的当前状态：
	// 通知区要回答的是「我上一次跑的那场怎么了」，
	// 更早的历史会话与当前操作无关，显示出来只会让人困惑。
	if err := attachScriptRevokeNotices(db, result); err != nil {
		// 失败不阻断列表：通知是辅助信息，读不到就不显示。
		// 与「设备池 fail-open」同一条纪律 —— 辅助功能不该让主功能 500。
		return result, nil
	}
	return result, nil
}

// attachScriptRevokeNotices 在同一条查询内按脚本取最新会话。
func attachScriptRevokeNotices(db *gorm.DB, items []ScriptListItem) error {
	if db == nil || len(items) == 0 {
		return nil
	}
	ids := make([]int32, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	var sessions []entity.ScriptRunSession
	sessionTable := entity.TableNameScriptRunSession
	if err := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameUserScript+" AS notice_scripts").
		Select("latest.id, latest.script_id, latest.revoked_at, latest.revoked_reason, latest.expires_at").
		Joins("JOIN "+sessionTable+" AS latest ON latest.id = (SELECT history.id FROM "+sessionTable+
			" AS history WHERE history.script_id = notice_scripts.id ORDER BY history.id DESC LIMIT 1)").
		Where("notice_scripts.id IN ?", ids).Find(&sessions).Error; err != nil {
		return err
	}
	latest := make(map[int32]entity.ScriptRunSession, len(ids))
	for _, session := range sessions {
		latest[session.ScriptID] = session
	}
	now := time.Now()
	for i := range items {
		session, ok := latest[items[i].ID]
		if !ok {
			continue
		}
		notice := BuildScriptRevokeNotice(ScriptRevokeNoticeInput{
			RevokedAt:     session.RevokedAt,
			RevokedReason: session.RevokedReason,
			ExpiresAt:     session.ExpiresAt,
			Now:           now,
			RequestKey:    fmt.Sprintf("session-%d", session.ID),
		})
		if notice.Level == ScriptNoticeNone {
			continue
		}
		// 循环变量取地址会全部指向同一个值，必须拷一份。
		attached := notice
		items[i].RevokeNotice = &attached
	}
	return nil
}

func UpdateUserScriptWithDB(db *gorm.DB, operator entity.User, scriptID int32, input UpdateUserScriptInput) (ScriptListItem, error) {
	if db == nil {
		return ScriptListItem{}, errors.New("数据库不可用")
	}
	if input.Renewal != nil {
		linkPolicyMu.RLock()
		defer linkPolicyMu.RUnlock()
	}
	var item ScriptListItem
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND deleted_at IS NULL", scriptID)
		if input.Renewal != nil || !isAdminUser(operator) {
			query = query.Where("user_id = ?", operator.ID)
		}
		if err := query.First(&script).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptNotFound
			}
			return err
		}
		var renewalClaimID int64
		if input.Renewal != nil {
			fingerprint, err := json.Marshal(input)
			if err != nil {
				return err
			}
			scope := fmt.Sprintf("script-renew:user:%d:script:%d", operator.ID, script.ID)
			claim, created, err := ClaimIdempotencyWithDB(tx, scope, "script-renew", input.IdempotencyKey, fingerprint)
			if err != nil {
				return err
			}
			if !created {
				item, err = replayScriptCreationReceiptWithDB(tx, operator.ID, claim)
				return err
			}
			renewalClaimID = claim.ID
		}
		if script.EscrowClosingAt != nil {
			return ErrScriptEscrowClosePending
		}
		name := strings.TrimSpace(input.Name)
		if utf8.RuneCountInString(name) > scriptNameMaxCharacters {
			return ErrScriptNameTooLong
		}
		updates := map[string]any{}
		if input.Description != nil {
			updates["description"] = strings.TrimSpace(*input.Description)
		}
		if input.Renewal != nil && (input.BaseDomain != "" || input.Scheme != "" || input.UseWildcardDomain != nil) {
			return ErrScriptBillingModeInvalid
		}
		if script.LauncherLocator == nil {
			if err := updateLegacyScriptAddress(tx, script, input, updates); err != nil {
				return err
			}
		}
		if name != "" {
			updates["name"] = name
		}
		parameterValues := input.Parameters
		if parameterValues == nil {
			parameterValues = input.PresetParams
		}
		if parameterValues != nil {
			parametersSchema := 0
			if input.ParametersSchema != 0 {
				if input.ParametersSchema != ScriptParametersSchemaCurrent {
					return scriptParameterError("脚本交互设置版本不受支持，请刷新页面后重试。")
				}
				normalized, err := NormalizeScriptInteractionParameters(parameterValues)
				if err != nil {
					return err
				}
				parameterValues = normalized
				parametersSchema = ScriptParametersSchemaCurrent
			}
			sanitized := sanitizeScriptParametersForOperator(operator, parameterValues, script.Parameters)
			if parametersSchema == ScriptParametersSchemaCurrent {
				var version entity.ScriptVersion
				if err := tx.Select("id", "options_schema", "capabilities_json").First(&version, script.VersionID).Error; err != nil {
					return ErrScriptVersionNotFound
				}
				var capabilities ScriptReleaseCapabilities
				if version.OptionsSchema == ScriptParametersSchemaCurrent && strings.TrimSpace(version.CapabilitiesJSON) != "" {
					if err := json.Unmarshal([]byte(version.CapabilitiesJSON), &capabilities); err != nil {
						return fmt.Errorf("%w：发布能力清单损坏", ErrScriptParameterCapability)
					}
				}
				if err := ValidateScriptParametersForRelease(sanitized, parametersSchema, capabilities); err != nil {
					return err
				}
			}
			raw, err := json.Marshal(sanitized)
			if err != nil {
				return err
			}
			updates["parameters"] = string(raw)
			updates["parameters_schema"] = parametersSchema
		}
		if input.Enabled != nil {
			updates["enabled"] = *input.Enabled
		}
		if input.BillingEnabled != nil {
			updates["billing_enabled"] = *input.BillingEnabled
		}
		if useTikuPrice := input.UseTikuPrice; useTikuPrice != nil {
			updates["use_tiku_price"] = *useTikuPrice
		} else if input.BillingUseTikuPrice != nil {
			updates["use_tiku_price"] = *input.BillingUseTikuPrice
		}
		if input.AnswerPrice != nil {
			if math.IsNaN(*input.AnswerPrice) || math.IsInf(*input.AnswerPrice, 0) || *input.AnswerPrice < 0 || *input.AnswerPrice >= 1_000_000_000_000 {
				return errors.New("脚本答题单价必须为有效的非负金额")
			}
			updates["answer_price"] = util.RoundMoney(*input.AnswerPrice)
		}
		if input.PriceMultiplier != nil || input.AnswerPriceMultiplier != nil {
			multiplier := input.PriceMultiplier
			if multiplier == nil {
				multiplier = input.AnswerPriceMultiplier
			}
			if math.IsNaN(*multiplier) || math.IsInf(*multiplier, 0) || *multiplier < 0 || *multiplier >= 1_000_000_000_000 {
				return errors.New("脚本答题倍率必须是有效的非负数字")
			}
			updates["answer_price_multiplier"] = util.RoundMoney(*multiplier)
		}
		if script.BillingMode != "" {
			for _, field := range []string{"billing_enabled", "use_tiku_price", "answer_price", "answer_price_multiplier"} {
				delete(updates, field)
			}
			if input.RunDurationMinutes != nil {
				if *input.RunDurationMinutes < 0 || *input.RunDurationMinutes > int(ScriptRunSessionTTL/time.Minute) {
					return ErrScriptDurationInvalid
				}
				updates["run_duration_minutes"] = *input.RunDurationMinutes
			}
			if input.NotifyOnDenied != nil {
				updates["notify_on_denied"] = *input.NotifyOnDenied
			}
			if script.BillingMode == entity.ScriptBillingModeEscrow && input.AutoTopUp != nil {
				updates["auto_top_up"] = *input.AutoTopUp
			}
		}
		if input.Renewal != nil {
			if err := renewConsumedScriptInTx(tx, script, input, updates); err != nil {
				return err
			}
		}
		if err := tx.Model(&script).Updates(updates).Error; err != nil {
			return err
		}
		if input.Renewal != nil {
			if input.Renewal.BillingMode == entity.ScriptBillingModeActivation {
				// Capture the new name only after writing metadata. The archived
				// use record retains the name at the previous binding.
				if err := BindScriptActivationEntitlementInTx(tx, script.UserID, input.Renewal.EntitlementID, script.ID); err != nil {
					return err
				}
			}
			if err := CompleteIdempotencyWithDB(tx, renewalClaimID, 200, []byte(fmt.Sprintf(`{"ID":%d}`, script.ID))); err != nil {
				return err
			}
		}
		var err error
		item, err = loadScriptListItemWithDB(tx, script.ID, script.UserID)
		if err == nil && !item.AgreementSigned {
			item.hideObsoleteLaunchers()
		}
		if err == nil {
			redactAdminOnlyScriptParameters(&item, operator)
		}
		return err
	})
	return item, err
}

func updateLegacyScriptAddress(tx *gorm.DB, script entity.UserScript, input UpdateUserScriptInput, updates map[string]any) error {
	if input.BaseDomain == "" && input.Scheme == "" && input.UseWildcardDomain == nil {
		return nil
	}
	settings, err := GetScriptDomainSettingsWithDB(tx)
	if err != nil {
		return err
	}
	previous := BuildScriptCommandURL(script)
	if input.BaseDomain != "" {
		baseDomain := normalizeScriptDomain(input.BaseDomain)
		if baseDomain == "" {
			return ErrScriptDomainRequired
		}
		if baseDomain != script.BaseDomain {
			if err := validateScriptBaseDomain(baseDomain); err != nil {
				return err
			}
			if err := settings.validateDomainAllowed(baseDomain); err != nil {
				return err
			}
			script.BaseDomain = baseDomain
			updates["base_domain"] = baseDomain
		}
	}
	if input.Scheme != "" {
		scheme := normalizeScriptScheme(input.Scheme)
		if script.BillingMode != "" && scheme != "https" {
			return ErrScriptDomainUnavailable
		}
		script.Scheme = scheme
		updates["scheme"] = scheme
	}
	if input.UseWildcardDomain != nil {
		script.UseWildcardDomain = *input.UseWildcardDomain
		updates["use_wildcard_domain"] = script.UseWildcardDomain
	}
	if input.BaseDomain != "" || input.Scheme != "" || input.UseWildcardDomain != nil {
		address := BuildScriptCommandURL(script)
		if err := settings.validateAddressNotDenied(address); err != nil {
			return err
		}
		if _, _, previousKey := parseScriptReservedAddress(previous); previousKey != "" {
			if _, _, key := parseScriptReservedAddress(address); key != previousKey {
				if err := preservePreviousScriptAddress(tx, previous, scriptAddressFull, script.ID); err != nil {
					return err
				}
				if err := checkScriptAddressAvailable(tx, address, scriptAddressFull, script.ID); err != nil {
					return err
				}
				if err := reserveScriptAddress(tx, address, scriptAddressFull, script.ID); err != nil {
					return err
				}
			}
		}
		updates["instruction"] = address
	}
	return nil
}

func DeleteUserScriptWithDB(db *gorm.DB, operator entity.User, scriptID int32) error {
	_, err := CloseUserScriptWithDB(db, operator, scriptID, 0)
	if errors.Is(err, ErrScriptActiveCloseConfirmationRequired) {
		return ErrScriptEscrowClosePending
	}
	return err
}

func IssueScriptExchangeTokenWithDB(db *gorm.DB, operator entity.User, scriptID int32, ttl time.Duration) (ScriptExchangeGrant, error) {
	return issueScriptExchangeTokenAt(db, operator, scriptID, ttl, "")
}

// shortAddress is populated only by the locked short-address resolver.
func issueScriptExchangeTokenAt(db *gorm.DB, operator entity.User, scriptID int32, ttl time.Duration, shortAddress string) (ScriptExchangeGrant, error) {
	if ttl <= 0 || ttl > ScriptExchangeTokenTTL {
		ttl = ScriptExchangeTokenTTL
	}
	token, err := randomScriptSecret(24)
	if err != nil {
		return ScriptExchangeGrant{}, err
	}
	expires := time.Now().Add(ttl)
	shortCode := ""
	if err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND deleted_at IS NULL AND enabled = ?", scriptID, operator.ID, true)
		if err := query.First(&script).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptNotFound
			}
			return err
		}
		shortCode = strings.TrimSpace(script.ShortCode)
		var user entity.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, script.UserID).Error; err != nil {
			return err
		}
		// A launcher ticket is a capability to consume the reserved script
		// balance. Keep at least ¥9 available after prior script answers so a
		// user cannot keep minting tickets while their account is overdrawn.
		if !strings.EqualFold(strings.TrimSpace(user.Status), "enabled") {
			return ErrScriptTokenInvalid
		}
		if err := validateScriptLaunchKeyWithDB(tx, script, shortAddress); err != nil {
			return err
		}
		if err := validateScriptEntitlementUnusedWithDB(tx, script); err != nil {
			return err
		}
		if script.BillingMode == "" && util.RoundMoney(user.Balance) < ScriptExchangeMinimumBalance {
			return ErrScriptTokenBalanceInsufficient
		}
		if err := deleteExpiredScriptExchangeTokens(tx, script.ID); err != nil {
			return err
		}
		var active []entity.ScriptExchangeToken
		// Use a current locking read even when this transaction already has a
		// MySQL REPEATABLE READ snapshot from resolving a public entry.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("script_id = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?", script.ID, "exchange", time.Now()).
			Limit(1).Find(&active).Error; err != nil {
			return err
		}
		if len(active) > 0 {
			return ErrScriptExchangeAlreadyIssued
		}
		return tx.Create(&entity.ScriptExchangeToken{ScriptID: script.ID, VersionID: script.VersionID, Purpose: "exchange", TokenHash: hashScriptSecret(token), ExpiresAt: expires}).Error
	}); err != nil {
		return ScriptExchangeGrant{}, err
	}
	return ScriptExchangeGrant{ShortCode: shortCode, Token: token, ExpiresAt: expires}, nil
}

// ScriptHasActiveLeaseWithDB reports whether a script currently holds a usable
// exclusive device lease without modifying ticket or session state.
func ScriptHasActiveLeaseWithDB(db *gorm.DB, scriptID int32) (bool, error) {
	if db == nil || scriptID <= 0 {
		return false, nil
	}
	var session entity.ScriptRunSession
	err := db.Session(&gorm.Session{NewDB: true}).Where("lease_slot = ?", scriptID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return ScriptRunSessionUsableAt(session, time.Now()), nil
}

func ExchangeScriptTokenWithDB(db *gorm.DB, shortCode, token string) (ScriptExchangeResult, error) {
	return exchangeScriptTokenWithDB(db, shortCode, token, false, false, false)
}

// ExchangeScriptTokenWithTransportDB enforces HTA plaintext-HTTP token binding
// so PS1 or HTTPS-minted tokens cannot be downgraded to cleartext HTTP.
func ExchangeScriptTokenWithTransportDB(db *gorm.DB, shortCode, token string, plainPublicHTTP, htaFormat bool) (ScriptExchangeResult, error) {
	return exchangeScriptTokenWithDB(db, shortCode, token, plainPublicHTTP, htaFormat, false)
}

// ExchangeScriptTokenV2WithDB redeems a protocol-v2 exchange token for
// TikuBootstrap.exe, checks single-device lease availability, binds optional
// auxDeviceSN to the one-time activation token, and returns the launch manifest.
func ExchangeScriptTokenV2WithDB(db *gorm.DB, shortCode, token, auxDeviceSN string) (ScriptExchangeResult, error) {
	return exchangeScriptTokenWithDB(db, shortCode, token, false, false, true, true, auxDeviceSN)
}

// ExchangeScriptTokenWithLeaseCheckDB atomically verifies single-device lease
// availability and redeems the one-time exchange token inside one transaction.
// If another live device already holds the slot, the transaction rolls back
// without consuming the exchange token or creating an activation ticket.
func ExchangeScriptTokenWithLeaseCheckDB(db *gorm.DB, shortCode, token string, plainPublicHTTP, htaFormat bool) (ScriptExchangeResult, error) {
	return exchangeScriptTokenWithDB(db, shortCode, token, plainPublicHTTP, htaFormat, true, false, "")
}

func exchangeScriptTokenWithDB(db *gorm.DB, shortCode, token string, plainPublicHTTP, htaFormat, checkLease bool, v2OnlyAndAux ...any) (ScriptExchangeResult, error) {
	requireV2 := false
	auxSN := ""
	if len(v2OnlyAndAux) >= 1 {
		requireV2, _ = v2OnlyAndAux[0].(bool)
	}
	if len(v2OnlyAndAux) >= 2 {
		if raw, ok := v2OnlyAndAux[1].(string); ok {
			if norm, valid := NormalizeAuxDeviceSN(raw); valid {
				auxSN = norm
			}
		}
	}
	shortCode, token = strings.TrimSpace(shortCode), strings.TrimSpace(token)
	if shortCode == "" || token == "" {
		return ScriptExchangeResult{}, ErrScriptTokenRequired
	}
	var result ScriptExchangeResult
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var grant entity.ScriptExchangeToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ?", hashScriptSecret(token)).First(&grant).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logger.SysWarn(fmt.Sprintf("脚本兑换令牌查询失败 shortCode=%s err=%v", shortCode, err))
			}
			return ErrScriptTokenInvalid
		}
		now := time.Now()
		if grant.Purpose != "exchange" || grant.UsedAt != nil || !now.Before(grant.ExpiresAt) {
			logger.SysWarn(fmt.Sprintf("脚本兑换令牌不可用 shortCode=%s scriptId=%d purpose=%s used=%t expired=%t",
				shortCode, grant.ScriptID, grant.Purpose, grant.UsedAt != nil, !now.Before(grant.ExpiresAt)))
			return ErrScriptTokenInvalid
		}
		if plainPublicHTTP && (!htaFormat || !grant.HTAHTTP || !AllowHTAHTTPWithDB(tx)) {
			return ErrScriptLauncherHTTPSRequired
		}
		if requireV2 && grant.ProtocolVersion < 2 {
			return ErrScriptTokenInvalid
		}
		var script entity.UserScript
		if err := tx.Where("id = ? AND short_code = ? AND deleted_at IS NULL AND enabled = ?", grant.ScriptID, shortCode, true).First(&script).Error; err != nil {
			return ErrScriptTokenInvalid
		}
		if err := validateScriptLaunchActorWithDB(tx, script, grant.LaunchAddress); err != nil {
			return err
		}
		if err := validateIssuedScriptAuthorization(script, grant, now); err != nil {
			return err
		}
		versionID := grant.VersionID
		if versionID <= 0 {
			versionID = script.VersionID
		}
		var version entity.ScriptVersion
		// The exchange response only needs release metadata. Avoid loading a
		// potentially 64 MiB executable into memory before the actual download.
		if err := tx.Select("id", "version", "filename", "sha256", "native_lease_protocol", "options_schema", "capabilities_json").First(&version, versionID).Error; err != nil {
			return ErrScriptTokenInvalid
		}
		if script.BillingMode != "" && !version.NativeLeaseProtocol {
			return ErrScriptNativeVersionRequired
		}
		if checkLease {
			var liveSessions []entity.ScriptRunSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
				Where("lease_slot = ? AND revoked_at IS NULL AND expires_at > ? AND last_heartbeat_at IS NOT NULL AND last_heartbeat_at > ?",
					script.ID, now, now.Add(-ScriptHeartbeatTimeout)).
				Limit(1).Find(&liveSessions).Error; err != nil {
				return err
			}
			if len(liveSessions) > 0 {
				return ErrScriptDeviceBusy
			}
		}
		if err := consumeScriptExchangeTokenWithDB(tx, grant.ID, now); err != nil {
			return err
		}
		var parameters map[string]any
		if strings.TrimSpace(script.Parameters) != "" && json.Unmarshal([]byte(script.Parameters), &parameters) != nil {
			return errors.New("脚本参数损坏")
		}
		if parameters == nil {
			parameters = map[string]any{}
		}
		capabilities := ScriptReleaseCapabilities{}
		if script.BillingMode != "" {
			if version.OptionsSchema == ScriptParametersSchemaCurrent && strings.TrimSpace(version.CapabilitiesJSON) != "" {
				if err := json.Unmarshal([]byte(version.CapabilitiesJSON), &capabilities); err != nil {
					return fmt.Errorf("%w：发布能力清单损坏", ErrScriptParametersIncompatible)
				}
			}
			if err := ValidateScriptParametersForRelease(parameters, script.ParametersSchema, capabilities); err != nil {
				return fmt.Errorf("%w：%v", ErrScriptParametersIncompatible, err)
			}
		}
		activationToken, err := randomScriptSecret(24)
		if err != nil {
			return err
		}
		activationExpiresAt := now.Add(ScriptExchangeTokenTTL)
		launchOrigin := ScriptCommandOrigin(script)
		commandURL := BuildScriptCommandURL(script)
		if script.LauncherBearerEnabled && grant.AuthorizationKind == "" {
			// A one-time owner ticket must not reveal a reusable launcher. For
			// wildcard deployments use the existing non-capability API host;
			// the public entry resolver does not launch generated scripts there.
			apiScript := script
			apiScript.LauncherLocator = nil
			if script.UseWildcardDomain {
				launchOrigin = ScriptCommandOrigin(apiScript)
			}
			commandURL = ""
		}
		if grant.LaunchAddress != "" {
			address, err := url.Parse(grant.LaunchAddress)
			if err != nil {
				return ErrScriptTokenInvalid
			}
			_, origin, err := validateScriptShortAddressForUseWithDB(tx, grant.LaunchAddress, address.Host, true)
			if err != nil {
				return ErrScriptTokenInvalid
			}
			launchOrigin = origin
			commandURL = grant.LaunchAddress
		}
		protoVer := grant.ProtocolVersion
		if requireV2 && protoVer < 2 {
			protoVer = 2
		}
		if err := tx.Create(&entity.ScriptExchangeToken{ScriptID: script.ID, VersionID: version.ID, Purpose: "activation", EndOriginHash: scriptEndOriginHash(launchOrigin), TokenHash: hashScriptSecret(activationToken), ExpiresAt: activationExpiresAt, LaunchAddress: grant.LaunchAddress, AuthorizationKind: grant.AuthorizationKind, AuthorizationGeneration: grant.AuthorizationGeneration, ProtocolVersion: protoVer, AuxDeviceSN: auxSN, HTAHTTP: false}).Error; err != nil {
			return err
		}
		cleanShortCode := strings.TrimSpace(script.ShortCode)
		result = ScriptExchangeResult{ScriptID: script.ID, Name: script.Name, Instruction: commandURL, Parameters: parameters, VersionID: version.ID, OptionsSchema: script.ParametersSchema, Capabilities: capabilities, Version: version.Version, Filename: version.Filename, DownloadURL: "/api/script-command/" + cleanShortCode + "/file", ActivationToken: activationToken, ActivationExpiresAt: activationExpiresAt, CommandURL: commandURL, BootstrapURL: "/api/script-command/" + cleanShortCode + "/bootstrap", LaunchOrigin: launchOrigin, ExecutableSHA256: version.SHA256, BillingMode: script.BillingMode, NotifyOnDenied: script.NotifyOnDenied, HTAHTTP: grant.HTAHTTP}
		return nil
	})
	return result, err
}

// PreflightScriptExchangeTokenWithDB verifies that the one-time exchange
// token could currently produce a launch payload for a free single-device
// slot, then rolls the whole exchange back. The authoritative exchange still
// runs afterwards; older native builds also receive this gate because their
// final payload is fetched from this server.
func PreflightScriptExchangeTokenWithDB(db *gorm.DB, shortCode, token string) error {
	return PreflightScriptExchangeTokenWithTransportDB(db, shortCode, token, false, false)
}

func PreflightScriptExchangeTokenWithTransportDB(db *gorm.DB, shortCode, token string, plainPublicHTTP, htaFormat bool) error {
	if db == nil {
		return errors.New("数据库未初始化")
	}
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	result, exchangeErr := exchangeScriptTokenWithDB(tx, shortCode, token, plainPublicHTTP, htaFormat, false)
	var busyErr error
	if exchangeErr == nil {
		busyErr = claimScriptLeaseSlot(tx, result.ScriptID, time.Now())
	}
	rollbackErr := tx.Rollback().Error
	if exchangeErr != nil {
		return exchangeErr
	}
	if busyErr != nil {
		return busyErr
	}
	return rollbackErr
}

func verifyScriptAgreement(tx *gorm.DB, signature *ScriptAgreementAcceptance) (int64, error) {
	if signature == nil || !signature.Accepted {
		return 0, ErrScriptAgreementRequired
	}
	head, err := agreementDecisionHead(tx, ClientKindExamClient)
	if err != nil {
		return 0, err
	}
	release, err := agreementDecisionRelease(tx, head)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, ErrScriptAgreementRequired
	}
	if err != nil {
		return 0, err
	}
	if release.Version != signature.Version || AgreementContentHash(release.Body) != signature.ContentHash {
		return 0, ErrScriptAgreementRequired
	}
	return release.ID, nil
}

func scriptAgreementSigned(script entity.UserScript) bool {
	return script.AgreementReleaseID != nil && *script.AgreementReleaseID > 0
}

func validateScriptLaunchKeyWithDB(db *gorm.DB, script entity.UserScript, launchAddresses ...string) error {
	if !scriptAgreementCurrent(db, script) {
		return ErrScriptAgreementRequired
	}
	if err := validateScriptLauncherDomainWithDB(db, script, launchAddresses...); err != nil {
		return err
	}
	var key entity.AccessToken
	if err := db.Session(&gorm.Session{NewDB: true}).Where("id = ? AND script_id = ? AND user_id = ? AND status = ?", script.AccessTokenID, script.ID, script.UserID, "enabled").First(&key).Error; err != nil {
		return ErrScriptTokenInvalid
	}
	if !AccessTokenQuotaLimitValid(key.TotalQuotaLimit) {
		return ErrScriptTokenInvalid
	}
	return nil
}

func validateScriptLaunchActorWithDB(db *gorm.DB, script entity.UserScript, launchAddresses ...string) error {
	if err := validateScriptLaunchKeyWithDB(db, script, launchAddresses...); err != nil {
		return err
	}
	var user entity.User
	if err := db.Session(&gorm.Session{NewDB: true}).Where("id = ? AND status = ?", script.UserID, "enabled").First(&user).Error; err != nil {
		return ErrScriptTokenInvalid
	}
	if banned, err := IsBanned(db, user.ID); err != nil || banned {
		return ErrScriptTokenInvalid
	}
	return validateScriptEntitlementUnusedWithDB(db, script)
}

func validateScriptEntitlementUnusedWithDB(db *gorm.DB, script entity.UserScript) error {
	if script.BillingMode != entity.ScriptBillingModeActivation {
		return nil
	}
	grant, found, err := GetScriptActivationEntitlementByScriptWithDB(db, script.UserID, script.ID)
	if err != nil {
		return err
	}
	if !found {
		return ErrScriptActivationEntitlementUnavailable
	}
	if scriptActivationSpent(grant) {
		return ErrScriptActivationRunConsumed
	}
	return nil
}

func consumeScriptExchangeTokenWithDB(db *gorm.DB, tokenID int64, now time.Time) error {
	used := db.Model(&entity.ScriptExchangeToken{}).Where("id = ? AND used_at IS NULL AND expires_at > ?", tokenID, now).Update("used_at", now)
	if used.Error != nil {
		return used.Error
	}
	if used.RowsAffected != 1 {
		return ErrScriptTokenInvalid
	}
	return nil
}

func normalizeScriptDomain(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return ""
	}
	host := strings.TrimRight(strings.TrimSpace(parsed.Host), ".")
	// ⚠️ 不要在这里剥 `*.`：旧实现 `strings.TrimPrefix(strings.ToLower(host), "*.")`
	// 会把 `*.a.zelly.cn` 归一化成 `a.zelly.cn`，于是「管理员允许泛域名」在入库时
	// 就退化成「只允许该精确域名」，通配语义永远无法生效
	// （45-*.md §0.25.2 / 72-*.md 三·红线 1）。`*` 的位置合法性由
	// validateScriptDomainWildcardPlacement 单独判定，这里只做小写与去空格。
	host = strings.ToLower(host)
	if host == "" || strings.ContainsAny(host, "'\"\\\r\n/?# \t") {
		return ""
	}
	return host
}
func normalizeScriptScheme(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value != "http" && value != "https" {
		return "https"
	}
	return value
}

// Automatic launcher paths are HTTPS-only except for the high-entropy
// generated path on a loopback/private host. That explicit local-test
// exception is never available to wildcard roots, short codes or public
// hostnames.
func scriptLauncherLocalHTTP(script entity.UserScript) bool {
	return normalizeScriptScheme(script.Scheme) == "http" && script.LauncherLocator != nil &&
		!script.UseWildcardDomain && IsPrivateScriptHost(script.BaseDomain)
}

func scriptLauncherSchemeAllowed(script entity.UserScript) bool {
	return normalizeScriptScheme(script.Scheme) == "https" || scriptLauncherLocalHTTP(script)
}

// ScriptLauncherAddressAllowed is shared with generated PowerShell loaders.
// Only https:// or http:// on an explicit loopback/private Host is accepted.
func ScriptLauncherAddressAllowed(address string) bool {
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return false
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return true
	}
	return strings.EqualFold(parsed.Scheme, "http") && IsPrivateScriptHost(parsed.Host)
}

// BuildScriptCommandURL returns the address used by the authenticated launcher.
func BuildScriptCommandURL(script entity.UserScript) string {
	origin := ScriptCommandOrigin(script)
	if origin == "" {
		return "/api/script-command/" + url.PathEscape(strings.TrimSpace(script.ShortCode)) + "/bootstrap"
	}
	if script.UseWildcardDomain {
		return origin
	}
	if script.LauncherLocator != nil {
		return origin + "/" + *script.LauncherLocator
	}
	return origin + "/" + url.PathEscape(strings.TrimSpace(script.ShortCode))
}

// ScriptCommandOrigin only uses the validated stored script settings. Incoming
// Host or X-Forwarded-Proto headers cannot redirect bearer tickets/downloads.
func ScriptCommandOrigin(script entity.UserScript) string {
	domain := normalizeScriptDomain(script.BaseDomain)
	shortCode := strings.TrimSpace(script.ShortCode)
	if domain == "" || shortCode == "" {
		return ""
	}
	scheme := normalizeScriptScheme(script.Scheme)
	if script.LauncherLocator != nil {
		if script.UseWildcardDomain {
			domain = *script.LauncherLocator + "." + domain
		}
		return scheme + "://" + domain
	}
	return scheme + "://" + shortCode + "." + domain
}

const ScriptLauncherHeader = "X-Script-Launcher"

func scriptLauncherCapability(script entity.UserScript) string {
	if script.AccessKey == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(script.AccessKey))
	_, _ = mac.Write([]byte("tikuhelper/script-launcher/v1\x00" + strings.TrimSpace(script.ShortCode)))
	if script.LauncherGeneration > 0 {
		_, _ = mac.Write([]byte("\x00" + fmt.Sprint(script.LauncherGeneration)))
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Generated UUID addresses are high-entropy launcher capabilities. Legacy
// short-code addresses retain their header check and compatibility command.
func BuildScriptCommand(script entity.UserScript) string {
	commandURL := BuildScriptCommandURL(script)
	capability := scriptLauncherCapability(script)
	if !ScriptLauncherAddressAllowed(commandURL) || capability == "" {
		return ""
	}
	if script.LauncherNeedsReplacement || script.LauncherDisabled || strings.ContainsAny(commandURL, "'\";`$\\\r\n") {
		return ""
	}
	if script.LauncherLocator == nil || !script.LauncherBearerEnabled {
		return BuildScriptCompatibilityCommand(script)
	}
	return buildScriptAddressCommand(commandURL)
}

// ScriptHTAAddressAllowed validates an HTA launcher/start URL without
// weakening ScriptLauncherAddressAllowed for PowerShell launchers.
// Public plaintext HTTP is allowed only when allowHTTP is true and no
// explicit non-standard port is specified (standard port 80/443 only).
func ScriptHTAAddressAllowed(address string, allowHTTP bool) bool {
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawPath != "" {
		return false
	}
	if strings.EqualFold(parsed.Scheme, "https") {
		return true
	}
	if !strings.EqualFold(parsed.Scheme, "http") {
		return false
	}
	return IsPrivateScriptHost(parsed.Host) || (allowHTTP && parsed.Port() == "")
}

// ScriptHTADowngradeAddress rewrites a portless https:// launcher address to
// http:// when allowHTTP is enabled, while preserving explicit HTTPS ports
// (such as :9043) so plaintext HTTP is never directed at a TLS listener.
func ScriptHTADowngradeAddress(address string, allowHTTP bool) string {
	parsed, err := url.Parse(strings.TrimSpace(address))
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	if allowHTTP && strings.EqualFold(parsed.Scheme, "https") && parsed.Port() == "" {
		parsed.Scheme = "http"
	}
	return parsed.String()
}

func buildScriptAddressCommand(address string) string {
	return BuildScriptCommandSet(address, DefaultBootstrapReleaseCatalog()).BootstrapHTTP
}

func buildScriptAddressHTACommand(_ string, _ bool) string {
	return ""
}

// BuildScriptHTACommand returns "" because legacy mshta launchers are disabled.
func BuildScriptHTACommand(_ entity.UserScript, _ ...ScriptDomainSettings) string {
	return ""
}

// BuildScriptCompatibilityCommand retains PowerShell 2 support, including
// redirect rejection and bounded network reads for managed scripts.
func BuildScriptCompatibilityCommand(script entity.UserScript) string {
	commandURL := BuildScriptCommandURL(script)
	capability := scriptLauncherCapability(script)
	if script.LauncherNeedsReplacement || script.LauncherDisabled || !ScriptLauncherAddressAllowed(commandURL) || capability == "" {
		return ""
	}
	commandURL = strings.ReplaceAll(commandURL, "'", "''")
	program := "$w=New-Object Net.WebClient;$w.Headers.Add('" + ScriptLauncherHeader + "','" + capability + "');iex ($w.DownloadString('" + commandURL + "'))"
	if script.BillingMode != "" {
		program = BuildManagedScriptTextLoader(commandURL, ScriptLauncherHeader, capability)
		if program == "" {
			return ""
		}
	}
	units := utf16.Encode([]rune(program))
	wire := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(wire[i*2:], unit)
	}
	return "powershell -EncodedCommand " + base64.StdEncoding.EncodeToString(wire)
}

// BuildManagedScriptTextLoader never carries a script credential across an
// HTTP redirect, even if the configured origin returns one unexpectedly.
// State-mutating token redemption (X-Script-Token) uses POST so CDNs/proxies
// never replay or hedge the request as an idempotent GET.
func BuildManagedScriptTextLoader(address, header, credential string) string {
	if !ScriptLauncherAddressAllowed(address) || credential == "" ||
		(header != ScriptLauncherHeader && header != "X-Script-Token") {
		return ""
	}
	quote := func(value string) string { return strings.ReplaceAll(value, "'", "''") }
	if header == "X-Script-Token" {
		return "try{[Net.ServicePointManager]::SecurityProtocol=[Net.ServicePointManager]::SecurityProtocol -bor 3072}catch{};" +
			"$code=0;$body=$null;$errMsg=$null;" +
			"for($i=0;$i -lt 4;$i++){" +
			"$q=[Net.HttpWebRequest]::Create('" + quote(address) + "');$q.Method='POST';$q.ContentLength=0;" +
			"$q.AllowAutoRedirect=$false;$q.Timeout=15000;$q.ReadWriteTimeout=15000;" +
			"$q.Headers.Add('" + header + "','" + quote(credential) + "');$r=$null;$body=$null;$errMsg=$null;" +
			"try{$r=$q.GetResponse()}catch{$e=$_.Exception;$r=$_.Exception.Response;while($e -and !$r){if($e.Message){$errMsg=$e.Message};if($e.Response){$r=$e.Response};$e=$e.InnerException}};" +
			"if(!$r){if($errMsg){throw $errMsg};throw 'Script response rejected'};" +
			"$code=[int]$r.StatusCode;" +
			"try{$s=New-Object IO.StreamReader($r.GetResponseStream());try{$body=$s.ReadToEnd()}finally{$s.Close()}}finally{$r.Close()};" +
			"if($code -eq 409 -and $body -match 'SCRIPT_DEVICE_BUSY' -and $i -lt 3){Start-Sleep -Milliseconds 1200;continue};break};" +
			"if($code -ne 200){if($body -match '\"message\":\"([^\"]+)\"'){throw $Matches[1]};throw 'Script response rejected'};iex $body"
	}
	return "try{[Net.ServicePointManager]::SecurityProtocol=[Net.ServicePointManager]::SecurityProtocol -bor 3072}catch{};" +
		"$q=[Net.HttpWebRequest]::Create('" + quote(address) + "');" +
		"$q.AllowAutoRedirect=$false;$q.Timeout=15000;$q.ReadWriteTimeout=15000;" +
		"$q.Headers.Add('" + header + "','" + quote(credential) + "');$r=$null;$body=$null;$errMsg=$null;" +
		"try{$r=$q.GetResponse()}catch{$e=$_.Exception;$r=$_.Exception.Response;while($e -and !$r){if($e.Message){$errMsg=$e.Message};if($e.Response){$r=$e.Response};$e=$e.InnerException}};" +
		"if(!$r){if($errMsg){throw $errMsg};throw 'Script response rejected'};" +
		"try{$s=New-Object IO.StreamReader($r.GetResponseStream());try{$body=$s.ReadToEnd()}finally{$s.Close()}}finally{$r.Close()};" +
		"if([int]$r.StatusCode -ne 200){if($body -match '\"message\":\"([^\"]+)\"'){throw $Matches[1]};throw 'Script response rejected'};iex $body"
}

// Display configuration cannot grant access. If it is unreadable, omit the
// address instead of preventing a list read, an edit or an idempotent replay.
func scriptDisplaySettings(db *gorm.DB) ScriptDomainSettings {
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return ScriptDomainSettings{}
	}
	return settings
}

func decorateScriptItem(item ScriptListItem, settings ScriptDomainSettings, catalogs ...BootstrapReleaseCatalog) ScriptListItem {
	cat := DefaultBootstrapReleaseCatalog()
	if len(catalogs) > 0 {
		cat = catalogs[0]
	}
	item.ShortRemainingSupported = true
	item.LinkRevision = scriptLinkRevision(item.UserScript)
	// A reserved wildcard root cannot host a launcher. Present the existing
	// reissue action without disabling unrelated short entries or the API.
	item.LauncherNeedsReplacement = item.LauncherNeedsReplacement || scriptLauncherRootReserved(item.UserScript) || item.LauncherProtocolVersion < 2
	item.ShortEntryNeedsReplacement = item.ShortEntryNeedsReplacement || (item.ShortEntryAddress != "" && item.ShortEntryProtocolVersion < 2)
	item.AgreementSigned = scriptAgreementSigned(item.UserScript)
	item.DownloadURL = BuildScriptCommandURL(item.UserScript)
	if !item.LauncherNeedsReplacement && !item.LauncherDisabled && item.LauncherProtocolVersion >= 2 && ScriptLauncherAddressAllowed(item.DownloadURL) {
		cmds := BuildScriptCommandSet(item.DownloadURL, cat)
		item.Commands = &cmds
		item.Command = cmds.BootstrapHTTP
	} else {
		item.Commands = nil
		item.Command = ""
	}
	item.CompatibilityCommand = ""
	item.HTACommand = ""
	if status, _ := storedScriptAuthorizationStatus(item.UserScript, false, time.Now()); status != "active" && status != "scheduled" && status != "paused" {
		item.DownloadURL, item.Command, item.CompatibilityCommand, item.HTACommand = "", "", "", ""
		item.Commands = nil
	}
	item.Instruction = item.Command
	return item
}

// ResolvePublicScriptWithDB maps a request host/path to an enabled script.
// It intentionally compares normalized values in Go so wildcard and regular
// domain behavior remains identical on SQLite and MySQL.
//
// 匹配顺序（顺序本身就是安全边界，改顺序前先读 45-*.md §0.25.3）：
//
//  1. 请求路径规范化：`..` 段直接判不匹配（不做「Clean 后放行」）；
//  2. **保留前缀优先**：`/adapter-service/...` `/sqp/...` `/assets/...` 等命中即返回
//     ErrScriptNotFound —— 即使管理员配了 `*/*` 也不交给脚本入口；
//  3. 推导 shortCode：根路径用 host 首段（泛域名模式），否则用路径**最后一段**
//     （段级 glob 允许 `a.com/a/*` 这类更深的公开路径）；
//  4. 命中 shortCode 的脚本再校验 host == `<shortCode>.<baseDomain>`；
//  5. 最后过管理员域名规则（含路径 glob）——多段路径必须有显式规则才放行。
func ResolvePublicScriptWithDB(db *gorm.DB, requestHost, requestPath string) (entity.UserScript, error) {
	host := normalizePublicScriptHost(requestHost)
	cleanPath, pathErr := cleanScriptRequestPath(requestPath)
	if pathErr != nil {
		// 含 `..` 或非绝对路径：一律当作「不是脚本入口」，不给穿越任何机会。
		return entity.UserScript{}, ErrScriptNotFound
	}
	// 保留前缀判定必须在任何通配匹配之前：`/a/**` 不能吞掉 `/adapter-service`。
	if segment := scriptFirstPathSegment(cleanPath); segment != "" && scriptReservedPrefix(segment) {
		return entity.UserScript{}, ErrScriptNotFound
	}
	shortCode, wildcard := "", false
	if cleanPath == "" {
		separator := strings.IndexByte(host, '.')
		if separator <= 0 || separator == len(host)-1 {
			return entity.UserScript{}, ErrScriptNotFound
		}
		shortCode, wildcard = host[:separator], true
	} else {
		segments := scriptPathSegments(cleanPath)
		shortCode = segments[len(segments)-1]
	}
	if isScriptLauncherLocator(shortCode) {
		script, err := findGeneratedScriptLauncherWithDB(db, requestHost, cleanPath, shortCode)
		if err != nil {
			return entity.UserScript{}, err
		}
		if script.LauncherNeedsReplacement || !script.Enabled || script.DeletedAt != nil {
			return entity.UserScript{}, ErrScriptNotFound
		}
		if err := validateScriptLauncherDomainWithDB(db, script); err != nil {
			if errors.Is(err, ErrScriptDomainUnavailable) {
				return entity.UserScript{}, ErrScriptNotFound
			}
			return entity.UserScript{}, err
		}
		return script, nil
	}
	if !wildcard {
		// 短码只可能是字母数字（uniqueScriptShortCode 的字母表是 a-z0-9），
		// 这里顺手挡掉 `/a/b/`、`/a/%2e%2e` 之类的畸形末段。
		if !isScriptShortCodeSegment(shortCode) {
			return entity.UserScript{}, ErrScriptNotFound
		}
	}
	var script entity.UserScript
	if err := db.Session(&gorm.Session{NewDB: true}).Where("short_code = ? AND launcher_locator IS NULL AND use_wildcard_domain = ? AND deleted_at IS NULL AND enabled = ? AND launcher_needs_replacement = ?", shortCode, wildcard, true, false).First(&script).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return entity.UserScript{}, ErrScriptNotFound
		}
		return entity.UserScript{}, err
	}
	cleanShortCode := strings.TrimSpace(script.ShortCode)
	domain := normalizeScriptDomain(script.BaseDomain)
	scriptHost := normalizePublicScriptHost(strings.ToLower(cleanShortCode) + "." + domain)
	if domain == "" || !strings.EqualFold(host, scriptHost) {
		return entity.UserScript{}, ErrScriptNotFound
	}
	// 公共主机名比较会忽略端口，但旧路径命令若明确绑定端口，也不能由其他端口访问。
	if !wildcard && strings.Contains(domain, ":") {
		actualAuthority := normalizeScriptLauncherHost(requestHost)
		if actualAuthority == "" || actualAuthority != normalizeScriptLauncherHost(cleanShortCode+"."+domain) {
			return entity.UserScript{}, ErrScriptNotFound
		}
	}
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return entity.UserScript{}, err
	}
	if settings.validateHostNotDenied(host) != nil || !authorizeScriptPublicPath(settings.issuerPolicy().Formats(), domain, cleanPath) {
		return entity.UserScript{}, ErrScriptNotFound
	}
	return script, nil
}

func isScriptLauncherLocator(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.Version() == 4 && id.String() == value
}

func findGeneratedScriptLauncherWithDB(db *gorm.DB, requestHost, cleanPath, locator string) (entity.UserScript, error) {
	var script entity.UserScript
	if err := db.Session(&gorm.Session{NewDB: true}).Where("launcher_locator = ?", locator).Take(&script).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return entity.UserScript{}, ErrScriptNotFound
		}
		return entity.UserScript{}, err
	}
	if normalizeScriptScheme(script.Scheme)+"://"+normalizeScriptLauncherHost(requestHost)+cleanPath != BuildScriptCommandURL(script) {
		return entity.UserScript{}, ErrScriptNotFound
	}
	return script, nil
}

// isScriptShortCodeSegment 判断路径末段能否充当 shortCode。
// 与 uniqueScriptShortCode 的字母表保持一致（a-z0-9，最长 12 位）。
func isScriptShortCodeSegment(segment string) bool {
	if segment == "" || len(segment) > 16 {
		return false
	}
	for _, char := range segment {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') {
			continue
		}
		return false
	}
	return true
}

func normalizePublicScriptHost(value string) string {
	value = strings.TrimSpace(value)
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	} else {
		value = strings.TrimPrefix(value, "[")
		value = strings.TrimSuffix(value, "]")
	}
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(value)), ".")
}

// IssuePublicScriptExchangeTokenWithDB requires an owner-held launcher
// capability. Neither the short path nor the request Host is authentication.
func IssuePublicScriptExchangeTokenWithDB(db *gorm.DB, shortCode, capability string, ttl time.Duration) (ScriptExchangeGrant, error) {
	if ttl <= 0 || ttl > ScriptExchangeTokenTTL {
		ttl = ScriptExchangeTokenTTL
	}
	var token, resolvedShortCode string
	var expires time.Time
	if err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("short_code = ? AND deleted_at IS NULL AND enabled = ?", strings.TrimSpace(shortCode), true).First(&script).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptNotFound
			}
			return err
		}
		expected := scriptLauncherCapability(script)
		if !scriptLauncherSchemeAllowed(script) || expected == "" || subtle.ConstantTimeCompare([]byte(expected), []byte(capability)) != 1 {
			return ErrScriptNotFound
		}
		if status, _ := storedScriptAuthorizationStatus(script, false, time.Now()); status != "active" {
			return ErrScriptNotFound
		}
		grant, err := IssueScriptExchangeTokenWithDB(tx, entity.User{ID: script.UserID}, script.ID, ttl)
		if err != nil {
			return err
		}
		if err := tx.Model(&entity.ScriptExchangeToken{}).Where("token_hash = ?", hashScriptSecret(grant.Token)).Updates(map[string]any{"authorization_kind": scriptAuthorizationFullRun, "authorization_generation": script.LauncherGeneration}).Error; err != nil {
			return err
		}
		token, expires, resolvedShortCode = grant.Token, grant.ExpiresAt, grant.ShortCode
		return nil
	}); err != nil {
		return ScriptExchangeGrant{}, err
	}
	return ScriptExchangeGrant{ShortCode: resolvedShortCode, Token: token, ExpiresAt: expires}, nil
}

func deleteExpiredScriptExchangeTokens(tx *gorm.DB, scriptID int32) error {
	return tx.Where("script_id = ? AND (expires_at < ? OR (purpose = ? AND used_at IS NOT NULL))", scriptID, time.Now(), "exchange").Delete(&entity.ScriptExchangeToken{}).Error
}

func DownloadScriptVersionWithDB(db *gorm.DB, id int32) (entity.ScriptVersion, error) {
	var version entity.ScriptVersion
	err := db.Session(&gorm.Session{NewDB: true}).First(&version, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return entity.ScriptVersion{}, ErrScriptVersionNotFound
	}
	return version, err
}

// DownloadPublicScriptVersionWithDB validates the dedicated script key before
// returning the executable bound to the active script version.
func DownloadPublicScriptVersionWithDB(db *gorm.DB, shortCode, accessKey string) (entity.ScriptVersion, error) {
	shortCode = strings.TrimSpace(shortCode)
	accessKey = strings.TrimSpace(accessKey)
	if shortCode == "" || accessKey == "" {
		return entity.ScriptVersion{}, ErrScriptTokenRequired
	}
	var script entity.UserScript
	if err := db.Session(&gorm.Session{NewDB: true}).Where("short_code = ? AND deleted_at IS NULL AND enabled = ?", shortCode, true).First(&script).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return entity.ScriptVersion{}, ErrScriptNotFound
		}
		return entity.ScriptVersion{}, err
	}
	if script.AccessTokenID <= 0 {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	var accessToken entity.AccessToken
	if err := db.Session(&gorm.Session{NewDB: true}).Where("id = ? AND script_id = ? AND status = ? AND token_hash = ?", script.AccessTokenID, script.ID, "enabled", hashScriptSecret(accessKey)).First(&accessToken).Error; err != nil {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	return DownloadScriptVersionWithDB(db, script.VersionID)
}

func randomScriptSecret(bytesLen int) (string, error) {
	b := make([]byte, bytesLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashScriptSecret(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func uniqueScriptShortCode(tx *gorm.DB) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	for length, total := 1, 36; length <= 3; length, total = length+1, total*36 {
		for index := 0; index < total; index++ {
			code := shortCodeFromIndex(index, length, alphabet)
			var count int64
			if err := tx.Model(&entity.UserScript{}).Where("short_code = ?", code).Count(&count).Error; err != nil {
				return "", err
			}
			if count == 0 {
				return code, nil
			}
		}
	}
	for i := 0; i < 8; i++ {
		code, err := randomScriptSecret(6)
		if err != nil {
			return "", err
		}
		code = code[:12]
		var count int64
		if err := tx.Model(&entity.UserScript{}).Where("short_code = ?", code).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return code, nil
		}
	}
	return "", errors.New("生成脚本短地址失败")
}

func shortCodeFromIndex(index, length int, alphabet string) string {
	result := make([]byte, length)
	for position := length - 1; position >= 0; position-- {
		result[position] = alphabet[index%len(alphabet)]
		index /= len(alphabet)
	}
	return string(result)
}

func filepathExt(name string) string {
	name = strings.TrimSpace(name)
	idx := strings.LastIndexByte(name, '.')
	if idx < 0 {
		return ""
	}
	return name[idx:]
}

func safeScriptFilename(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
		name = name[idx+1:]
	}
	if name == "" {
		return "script.exe"
	}
	return name
}
