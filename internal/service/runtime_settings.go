package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/itihey/tikuAdapter/internal/proxysource"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const siteHostsKey = "site_hosts"
const recordEmptyAnswerKey = "record_empty_answer"

var ErrRuntimeSettings = errors.New("站点或可信代理配置无效")

func normalizeSiteHosts(list []string) ([]string, error) {
	result := make([]string, 0, len(list))
	seen := map[string]bool{}
	for _, value := range list {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if ip := net.ParseIP(value); ip != nil && strings.Contains(value, ":") {
			value = "[" + ip.String() + "]"
		}
		host := normalizeScriptLauncherHost(value)
		if host == "" {
			return nil, ErrRuntimeSettings
		}
		host = normalizePublicScriptHost(host)
		if !seen[host] {
			seen[host] = true
			result = append(result, host)
		}
	}
	return result, nil
}

func SiteHostsWithDB(db *gorm.DB) ([]string, error) {
	row, exists, err := getSystemSettingByKey(db, siteHostsKey)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []string{}, nil
	}
	if strings.TrimSpace(row.Value) == "" {
		logger.SysWarn("系统设置 site_hosts 为空字符串，已按空列表处理")
		return []string{}, nil
	}
	var values []string
	if err := json.Unmarshal([]byte(row.Value), &values); err != nil || values == nil {
		logger.SysWarn("系统设置 site_hosts JSON 无法解析，已按空列表处理")
		return []string{}, nil
	}
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		candidate := trimmed
		if ip := net.ParseIP(candidate); ip != nil && strings.Contains(candidate, ":") {
			candidate = "[" + ip.String() + "]"
		}
		host := normalizeScriptLauncherHost(candidate)
		if host == "" {
			logger.SysWarn(fmt.Sprintf("系统设置 site_hosts 包含无效主机名 %q，读取时已忽略", trimmed))
			continue
		}
		host = normalizePublicScriptHost(host)
		if !seen[host] {
			seen[host] = true
			result = append(result, host)
		}
	}
	return result, nil
}

func LoadSiteHosts(db *gorm.DB) error {
	hosts, e := SiteHostsWithDB(db)
	if e != nil {
		return e
	}
	// The offline settings importer can change the list between restarts.
	if len(hosts) > 0 {
		if e := db.Transaction(func(tx *gorm.DB) error { return pauseConflictingShortLinks(tx, hosts) }); e != nil {
			return e
		}
	}
	return ConfigureSiteHosts(hosts)
}

func GetRecordEmptyAnswerWithDB(db *gorm.DB) bool {
	return db != nil && getSystemSettingStringWithDefault(db, recordEmptyAnswerKey, "false") == "true"
}

func runtimeSettings(db *gorm.DB, detail *SystemSettingDetail) error {
	hosts, err := SiteHostsWithDB(db)
	if err != nil {
		return err
	}
	proxies, err := proxysource.Load(db)
	if err != nil {
		if !errors.Is(err, proxysource.ErrInvalidPolicy) {
			return err
		}
		logger.SysWarn("系统设置 trusted_proxies 配置无效，管理页将显示空列表与失败状态（运行期保持严格拒绝转发头），请重新保存：" + err.Error())
		detail.SiteHosts = hosts
		detail.TrustedProxies = []string{}
		detail.TrustedProxiesStatus = "failed"
		detail.RecordEmptyAnswer = GetRecordEmptyAnswerWithDB(db)
		return nil
	}
	detail.SiteHosts = hosts
	detail.TrustedProxies = proxies
	detail.TrustedProxiesStatus = proxysource.Status(proxies)
	detail.RecordEmptyAnswer = GetRecordEmptyAnswerWithDB(db)
	return nil
}

func UpdateSystemSettingDetailWithDB(db *gorm.DB, input UpdateSystemSettingInput) (SystemSettingDetail, error) {
	if input.BlacklistOnly {
		if input.BlacklistEnabled == nil {
			return SystemSettingDetail{}, ErrRuntimeSettings
		}
		var detail SystemSettingDetail
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := SetBlacklistEnabledWithDB(tx, *input.BlacklistEnabled); err != nil {
				return err
			}
			// 保留旧 PUT 的响应形态，只读回配置，不走整份表单归一化和写入。
			var err error
			detail, err = GetSystemSettingDetailWithDB(tx)
			return err
		})
		return detail, err
	}
	var err error
	var hosts, proxies []string
	if input.SiteHosts != nil {
		hosts, err = normalizeSiteHosts(*input.SiteHosts)
		if err != nil {
			return SystemSettingDetail{}, err
		}
		linkPolicyMu.Lock()
		defer linkPolicyMu.Unlock()
	}
	if input.TrustedProxies != nil {
		proxies, err = proxysource.Normalize(*input.TrustedProxies)
		if err != nil {
			return SystemSettingDetail{}, ErrRuntimeSettings
		}
	}
	var out SystemSettingDetail
	err = db.Transaction(func(tx *gorm.DB) error {
		if input.SiteHosts != nil {
			if e := pauseConflictingShortLinks(tx, hosts); e != nil {
				return e
			}
			data, _ := json.Marshal(hosts)
			if e := saveSystemSettingValue(tx, siteHostsKey, string(data), "保留站点 Host"); e != nil {
				return e
			}
		}
		if input.TrustedProxies != nil {
			data, _ := json.Marshal(proxies)
			if e := saveSystemSettingValue(tx, proxysource.SettingKey, string(data), "可信代理 IP"); e != nil {
				return e
			}
		}
		if input.RecordEmptyAnswer != nil {
			value := "false"
			if *input.RecordEmptyAnswer {
				value = "true"
			}
			if e := saveSystemSettingValue(tx, recordEmptyAnswerKey, value, "记录无答案的问题"); e != nil {
				return e
			}
		}
		var e error
		out, e = updateSystemSettingDetailInTx(tx, input)
		return e
	})
	if err != nil {
		return SystemSettingDetail{}, err
	}
	if input.SiteHosts != nil {
		err = ConfigureSiteHosts(hosts)
	}
	return out, err
}
