package service

import (
	"encoding/json"
	"errors"
	"net"
	"strings"

	"github.com/itihey/tikuAdapter/internal/proxysource"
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
	values := []string{}
	if exists && (json.Unmarshal([]byte(row.Value), &values) != nil || values == nil) {
		return nil, ErrRuntimeSettings
	}
	return normalizeSiteHosts(values)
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
		return err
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
