package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ScriptDomainSettingsKey = "script_domain_settings"

// ScriptDomainSettings stores the admin-configured server origin separately from
// the domain templates. Omitted fields in a partial update keep their values.
type ScriptDomainSettings struct {
	// The legacy issuer policy is not an editable field on the address form.
	// Nil indicates a pre-split deployment, not an explicitly empty policy.
	issuerDomains []string

	ReservedSiteHosts     []string `json:"reservedSiteHosts,omitempty"`
	ServerAddress         *string  `json:"serverAddress"`
	Domains               []string `json:"domains"`
	DeniedDomains         []string `json:"deniedDomains"`
	AllowFullNeverExpire  *bool    `json:"allowFullNeverExpire"`
	AllowShortNeverExpire *bool    `json:"allowShortNeverExpire"`
	AllowHTAHTTP          *bool    `json:"allowHtaHttp"`
}

func (settings ScriptDomainSettings) HTAHTTPAllowed() bool {
	return settings.AllowHTAHTTP != nil && *settings.AllowHTAHTTP
}

// AllowHTAHTTPWithDB fails closed to false on any DB error.
func AllowHTAHTTPWithDB(db *gorm.DB) bool {
	if db == nil {
		return false
	}
	settings, err := GetScriptDomainSettingsWithDB(db)
	return err == nil && settings.HTAHTTPAllowed()
}

var (
	ErrScriptDomainUnavailable      = errors.New("脚本域名不在管理员允许的列表中")
	ErrScriptDomainSettingsConflict = errors.New("脚本设置已被其他操作更新，请重试")
)

// Older versions use the stored "domains" key to enforce issuer restrictions.
// Preserve that key and use a separate key for short templates once the
// address form is saved. An empty list must survive a restart as [].
type storedScriptDomainSettings struct {
	ScriptDomainSettings
	ShortDomains *[]string `json:"shortDomains,omitempty"`
}

func (settings ScriptDomainSettings) issuerPolicy() ScriptDomainSettings {
	if settings.issuerDomains != nil {
		settings.Domains = settings.issuerDomains
	}
	return settings
}

func (settings ScriptDomainSettings) encode() ([]byte, error) {
	settings.ReservedSiteHosts = nil
	stored := storedScriptDomainSettings{ScriptDomainSettings: settings.issuerPolicy()}
	if settings.issuerDomains != nil {
		stored.ShortDomains = &settings.Domains
	}
	return json.Marshal(stored)
}

type ScriptLauncherOrigin struct {
	Host  string
	HTTPS bool
}

// Commands keep the existing issuer policy. Neither the display URL
// nor edits to the new short templates select a credential destination.
func generateScriptLauncherAddress(db *gorm.DB, settings ScriptDomainSettings, requestedFormat string, origin ScriptLauncherOrigin) (string, *string, bool, string, error) {
	domain, wildcard, err := selectScriptAddressDomain(settings.issuerPolicy(), requestedFormat, origin, 36)
	if err != nil {
		return "", nil, false, "", err
	}
	scheme := "https"
	if !origin.HTTPS && IsPrivateScriptHost(domain) {
		scheme = "http"
	}
	for i := 0; i < 10; i++ {
		id, err := uuid.NewRandom()
		if err != nil {
			return "", nil, false, "", err
		}
		locator := id.String()
		address := scriptAddressWithScheme(scheme, domain, locator, wildcard)
		if err := settings.validateLocalHTTPLauncherAddress(address); err != nil {
			return "", nil, false, "", err
		}
		if err := checkScriptAddressAvailable(db, address, scriptAddressFull, 0); err != nil {
			if errors.Is(err, ErrScriptShortAddressInUse) {
				continue
			}
			return "", nil, false, "", err
		}
		return domain, &locator, wildcard, scheme, nil
	}
	return "", nil, false, "", ErrScriptShortAddressInUse
}

func selectScriptAddressDomain(settings ScriptDomainSettings, requestedFormat string, origin ScriptLauncherOrigin, slotLength int) (string, bool, error) {
	formats := settings.Formats()
	format, specified, err := parseScriptDomainFormat(requestedFormat)
	if err != nil {
		return "", false, err
	}
	var domain string
	var wildcard bool
	if len(formats) == 0 && !specified {
		if !origin.HTTPS && !IsPrivateScriptHost(origin.Host) {
			return "", false, ErrScriptLauncherHTTPSRequired
		}
		domain = normalizeScriptLauncherHost(origin.Host)
	}
	for _, allowed := range formats {
		if !specified || allowed.Raw == format.Raw {
			domain = allowed.Host
			wildcard = allowed.SlotIsPrefix()
			break
		}
	}
	if domain == "" || (wildcard && len(domain)+slotLength+1 > 253) {
		return "", false, ErrScriptDomainUnavailable
	}
	return domain, wildcard, nil
}

func scriptAddressWithSlot(domain, slot string, wildcard bool) string {
	return scriptAddressWithScheme("https", domain, slot, wildcard)
}

func scriptAddressWithScheme(scheme, domain, slot string, wildcard bool) string {
	if wildcard {
		return scheme + "://" + slot + "." + domain
	}
	return scheme + "://" + domain + "/" + slot
}

func normalizeScriptLauncherHost(raw string) string {
	return normalizeScriptAuthority(raw, 443)
}

// Only omit the default port of the actual URL scheme. Use 0 when comparing
// literal authorities that must retain every explicitly supplied port.
func normalizeScriptAuthority(raw string, defaultPort int) string {
	if raw == "" || strings.ContainsAny(raw, "'\"\\%/?# \t\r\n") {
		return ""
	}
	parsed, err := url.Parse("https://" + raw)
	if err != nil || parsed.User != nil || parsed.Host == "" || strings.HasSuffix(parsed.Host, ":") {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else if !validScriptLauncherDNSName(host) {
		return ""
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		if n != defaultPort {
			return net.JoinHostPort(host, strconv.Itoa(n))
		}
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// NormalizeScriptHTTPRequestHost normalizes a plaintext HTTP Host header,
// stripping explicit default port :80 so it matches stored portless domains.
func NormalizeScriptHTTPRequestHost(raw string) string {
	return normalizeScriptAuthority(raw, 80)
}

func validScriptLauncherDNSName(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return false
			}
		}
	}
	return true
}

func scriptDomainEntryCovers(format ScriptDomainFormat, host, path string) bool {
	return (path == "" && scriptDomainWildcardCovers(format, host)) ||
		(path != "" && scriptDomainPathCovers(format, host))
}

func validateScriptLauncherDomainWithDB(db *gorm.DB, script entity.UserScript, launchAddresses ...string) error {
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return err
	}
	if len(launchAddresses) == 0 || launchAddresses[0] == "" {
		return settings.validateLauncherDomain(script)
	}
	// A distinct short entry is subject to its own site reservation.
	// Keep the issuer allow-list and explicit administrator denials.
	if err := settings.validateIssuerDomain(script); err != nil {
		return err
	}
	for _, address := range launchAddresses {
		if address != "" {
			if scriptLauncherLocalHTTP(script) && address == BuildScriptCommandURL(script) {
				if err := settings.validateLocalHTTPLauncherAddress(address); err != nil {
					return err
				}
				continue
			}
			if err := settings.validateAddressNotDenied(address); err != nil {
				return err
			}
		}
	}
	return nil
}

func (settings ScriptDomainSettings) validateLauncherDomain(script entity.UserScript) error {
	if scriptLauncherRootReserved(script) {
		return fmt.Errorf("%w：主站域名保留，不能分配为脚本子域名", ErrScriptDomainDenied)
	}
	return settings.validateIssuerDomain(script)
}

func scriptLauncherRootReserved(script entity.UserScript) bool {
	if !script.UseWildcardDomain || SiteHostsEmpty() {
		return false
	}
	origin, err := url.Parse(ScriptCommandOrigin(script))
	return err == nil && IsConfiguredSiteAuthority(origin.Host)
}

// Only initiating a new run on the launcher root needs ownership of that
// root. A reservation is not an administrative ban or a lease revocation.
func (settings ScriptDomainSettings) validateIssuerDomain(script entity.UserScript) error {
	address, err := url.Parse(BuildScriptCommandURL(script))
	if err != nil || address.Host == "" {
		return ErrScriptDomainUnavailable
	}
	if scriptLauncherLocalHTTP(script) {
		if err := settings.validateExplicitHostDenied(address.Host); err != nil {
			return err
		}
	} else if err := settings.validateHostNotDenied(address.Host); err != nil {
		return err
	}
	if script.LauncherLocator == nil {
		return settings.validateDomainAllowed(script.BaseDomain)
	}
	// The automatic local/LAN fallback has no administrator domain templates;
	// keep that explicit local exception valid even if templates are added later.
	if scriptLauncherLocalHTTP(script) {
		return nil
	}
	formats := settings.issuerPolicy().Formats()
	if len(formats) == 0 {
		return nil
	}
	for _, format := range formats {
		if scriptDomainEntryCovers(format, address.Host, address.Path) {
			return nil
		}
	}
	return ErrScriptDomainUnavailable
}

// GetScriptDomainSettingsWithDB 读取配置。
//
// ⚠️ 旧格式在这里**不报错**，只是读不出来 —— 真正的拦截点是写入与脚本创建。
// 原因：GET 是纯读接口，若它因为存量脏数据返回 500，管理员连
// 「看到问题、改掉它」的入口都没有。
func GetScriptDomainSettingsWithDB(db *gorm.DB) (ScriptDomainSettings, error) {
	settings := defaultScriptDomainSettings()
	if db == nil {
		return ScriptDomainSettings{}, errors.New("数据库未初始化")
	}
	var row entity.SystemSetting
	err := db.Session(&gorm.Session{NewDB: true}).Where(&entity.SystemSetting{Key: ScriptDomainSettingsKey}).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return settings, nil
	}
	if err != nil {
		return ScriptDomainSettings{}, err
	}
	decoded, err := decodeScriptDomainSettings(row.Value)
	if err != nil {
		logger.SysWarn("系统设置 script_domain_settings JSON 解析失败，已回退默认脚本域名配置：" + err.Error())
		return defaultScriptDomainSettings(), nil
	}
	return decoded, nil
}

func decodeScriptDomainSettings(value string) (ScriptDomainSettings, error) {
	settings := defaultScriptDomainSettings()
	raw := strings.TrimSpace(value)
	if raw == "" {
		return settings, nil
	}
	var stored storedScriptDomainSettings
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return ScriptDomainSettings{}, err
	}
	if stored.ServerAddress != nil {
		// Keep the administrator's settings editable if an old origin is invalid.
		if normalized, err := normalizeScriptServerAddress(*stored.ServerAddress); err == nil {
			settings.ServerAddress = &normalized
		}
	}
	settings.Domains = normalizeScriptDomainList(stored.Domains)
	if stored.ShortDomains != nil {
		settings.issuerDomains = settings.Domains
		settings.Domains = normalizeScriptDomainList(*stored.ShortDomains)
	}
	settings.DeniedDomains = normalizeScriptDeniedDomains(stored.DeniedDomains)
	if stored.AllowFullNeverExpire != nil {
		settings.AllowFullNeverExpire = stored.AllowFullNeverExpire
	}
	if stored.AllowShortNeverExpire != nil {
		settings.AllowShortNeverExpire = stored.AllowShortNeverExpire
	}
	if stored.AllowHTAHTTP != nil {
		settings.AllowHTAHTTP = stored.AllowHTAHTTP
	}
	return settings, nil
}

func defaultScriptDomainSettings() ScriptDomainSettings {
	serverAddress := ""
	allowFullNeverExpire, allowShortNeverExpire, allowHTAHTTP := true, false, false
	return ScriptDomainSettings{
		ServerAddress:         &serverAddress,
		Domains:               []string{},
		DeniedDomains:         []string{},
		AllowFullNeverExpire:  &allowFullNeverExpire,
		AllowShortNeverExpire: &allowShortNeverExpire,
		AllowHTAHTTP:          &allowHTAHTTP,
	}
}

// UpdateScriptDomainSettingsWithDB 保存配置。
//
// 逐条硬校验：任何一条是旧格式或不合法，整批拒绝并返回**指向新语法的**错误。
// 不做「跳过坏条目继续保存」——那会让管理员以为规则生效了，实际少了一条。
func UpdateScriptDomainSettingsWithDB(db *gorm.DB, input ScriptDomainSettings) (ScriptDomainSettings, error) {
	if db == nil {
		return ScriptDomainSettings{}, errors.New("数据库未初始化")
	}
	if input.ServerAddress != nil {
		normalized, err := normalizeScriptServerAddress(*input.ServerAddress)
		if err != nil {
			return ScriptDomainSettings{}, err
		}
		input.ServerAddress = &normalized
	}
	for index, value := range input.Domains {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if err := validateScriptDomainEntry(value); err != nil {
			return ScriptDomainSettings{}, fmt.Errorf("脚本可用域名第 %d 行 %q：%w", index+1, value, err)
		}
	}
	for index, value := range input.DeniedDomains {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if _, err := parseScriptDeniedDomain(value); err != nil {
			return ScriptDomainSettings{}, fmt.Errorf("禁止设置的域名第 %d 行：%w", index+1, err)
		}
	}
	db = db.Session(&gorm.Session{NewDB: true})
	for range 3 {
		var row entity.SystemSetting
		err := db.Where(&entity.SystemSetting{Key: ScriptDomainSettingsKey}).Take(&row).Error
		missing := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !missing {
			return ScriptDomainSettings{}, err
		}
		current, err := decodeScriptDomainSettings(row.Value)
		if err != nil {
			logger.SysWarn("系统设置 script_domain_settings 既有 JSON 损坏，本次保存将基于默认配置覆盖修复：" + err.Error())
			current = defaultScriptDomainSettings()
		}
		if input.ServerAddress != nil {
			if *input.ServerAddress == "" && *current.ServerAddress != "" {
				return ScriptDomainSettings{}, ErrScriptServerAddressRequired
			}
			// The address form edits short templates. Snapshot any legacy
			// issuer domains before applying those edits, even for a blank origin.
			if current.issuerDomains == nil {
				current.issuerDomains = current.Domains
			}
			current.ServerAddress = input.ServerAddress
		}
		if input.Domains != nil {
			current.Domains = normalizeScriptDomainList(input.Domains)
		}
		if input.DeniedDomains != nil {
			current.DeniedDomains = normalizeScriptDeniedDomains(input.DeniedDomains)
		}
		if input.AllowFullNeverExpire != nil {
			current.AllowFullNeverExpire = input.AllowFullNeverExpire
		}
		if input.AllowShortNeverExpire != nil {
			current.AllowShortNeverExpire = input.AllowShortNeverExpire
		}
		if input.AllowHTAHTTP != nil {
			current.AllowHTAHTTP = input.AllowHTAHTTP
		}
		encoded, err := current.encode()
		if err != nil {
			return ScriptDomainSettings{}, err
		}
		value := string(encoded)
		const remark = "脚本长地址服务器、短地址域名与有效期设置"
		if missing {
			newRow := entity.SystemSetting{Key: ScriptDomainSettingsKey, Value: value, Remark: remark}
			if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&newRow).Error; err != nil {
				return ScriptDomainSettings{}, err
			}
			// MySQL can report a duplicate-key no-op as an affected row.
			// Read the winning row on the next attempt before applying defaults.
			continue
		}
		if value == row.Value {
			return current, nil
		}
		predicate := "COALESCE(value, '') = ?"
		if db.Dialector.Name() == "mysql" {
			predicate = "BINARY COALESCE(value, '') = ?"
		}
		update := db.Model(&entity.SystemSetting{}).Where("id = ?", row.ID).Where(predicate, row.Value).Updates(map[string]any{"value": value, "remark": remark})
		if update.Error != nil {
			return ScriptDomainSettings{}, update.Error
		}
		if update.RowsAffected == 1 {
			return current, nil
		}
	}
	return ScriptDomainSettings{}, ErrScriptDomainSettingsConflict
}

// ScriptDomainFormatsWithDB 把配置解析成结构化模板，供控制器直接返回给前端。
func ScriptDomainFormatsWithDB(db *gorm.DB) ([]ScriptDomainFormat, error) {
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return nil, err
	}
	return settings.Formats(), nil
}

func (settings ScriptDomainSettings) Formats() []ScriptDomainFormat {
	formats := make([]ScriptDomainFormat, 0, len(settings.Domains))
	for _, entry := range settings.Domains {
		format, ok, err := parseScriptDomainFormat(entry)
		if err != nil || !ok {
			// 存量脏数据（旧语法）读不出来就跳过：GET 不该因为脏数据 500，
			// 详见 GetScriptDomainSettingsWithDB 的注释。
			continue
		}
		formats = append(formats, format)
	}
	return formats
}

// validateScriptDomainEntry 保存配置时的逐条校验。
func validateScriptDomainEntry(value string) error {
	_, ok, err := parseScriptDomainFormat(value)
	if err != nil {
		return err
	}
	if !ok {
		return ErrScriptDomainFormatInvalid
	}
	return nil
}

func normalizeScriptDomainList(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		format, ok, err := parseScriptDomainFormat(value)
		if err != nil || !ok {
			// 非法条目在写入路径已被拒绝；这里是读路径，跳过以保持列表可用。
			continue
		}
		normalized := format.String()
		if _, exists := seen[normalized]; exists {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	sort.Strings(result)
	return result
}

// ValidateScriptDomainWithDB 校验**脚本自身的具体域名**是否被某条格式覆盖。
//
// 语义（新语法下重新定义）：
//   - 列表为空 → 放行（保持「没配置就不限制」的既有行为）；
//   - `*.a.com` 覆盖 `x.a.com`（任意深度子域），**不覆盖** `a.com` 本身；
//   - `a.com/*` 覆盖主机和端口恰好匹配的脚本（路径部分由脚本绑定决定，
//     不在这里判定 —— 创建脚本时还没分配具体路径）。
func ValidateScriptDomainWithDB(db *gorm.DB, domain string) error {
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return err
	}
	return settings.validateDomain(domain)
}

func (settings ScriptDomainSettings) validateDomain(domain string) error {
	host := normalizeScriptDomain(domain)
	if err := settings.validateHostNotDenied(host); err != nil {
		return err
	}
	return settings.validateDomainAllowed(host)
}

// Legacy BaseDomain is a template input, not the final public hostname. Its
// allow check must not apply exact deny rules meant for the concrete address.
func (settings ScriptDomainSettings) validateDomainAllowed(domain string) error {
	host := normalizeScriptDomain(domain)
	formats := settings.issuerPolicy().Formats()
	if len(formats) == 0 {
		return nil
	}
	if host == "" {
		return ErrScriptDomainUnavailable
	}
	for _, format := range formats {
		// 复用 scriptDomainWildcardCovers / scriptDomainPathCovers —— 泛域名的 Q2 边界
		// 只在一个地方定义，避免创建期校验与运行期解析各写一份而漂移。
		if scriptDomainWildcardCovers(format, host) || scriptDomainPathCovers(format, host) {
			return nil
		}
	}
	return ErrScriptDomainUnavailable
}

// defaultScriptUseWildcardWithDB 根据**管理员配置的域名格式**推出脚本公开地址的形态。
//
// 返回 true 表示脚本住在 `<shortCode>.<baseDomain>` 独立主机上（根路径即入口）；
// false 表示脚本住在共享主机 baseDomain 下、靠 `/<shortCode>` 路径段区分。
//
// 判据优先级：`*.a.com` 覆盖到的 baseDomain 走泛域名；否则若 baseDomain 恰好是
// 某条 `a.com/*` 的固定主机，则必须走路径形态 —— 否则它的公开地址是根路径 "",
// 而路径规则要求至少一段，脚本将永远解析不到。
//
// 没有任何配置（空列表）时保持历史默认 true（泛域名短址）。
func defaultScriptUseWildcardWithDB(db *gorm.DB, baseDomain string) bool {
	settings, err := GetScriptDomainSettingsWithDB(db)
	formats := settings.issuerPolicy().Formats()
	if err != nil || len(formats) == 0 {
		return true
	}
	host := normalizeScriptDomain(baseDomain)
	if host == "" {
		return true
	}
	coveredByPath := false
	for _, format := range formats {
		// 同样复用共享判据：泛域名覆盖 ⇒ 独立主机形态；路径格式覆盖 ⇒ 共享主机形态。
		if scriptDomainWildcardCovers(format, host) {
			return true
		}
		if scriptDomainPathCovers(format, host) {
			coveredByPath = true
		}
	}
	if coveredByPath {
		return false
	}
	return true
}
