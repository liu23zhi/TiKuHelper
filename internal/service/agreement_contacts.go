package service

import (
	"encoding/json"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const agreementContactsKey = "agreement_public_support_contacts"

type AgreementContact struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type AgreementContacts struct {
	Channels []AgreementContact `json:"channels"`
}

func normalizeAgreementContact(channel AgreementContact) (AgreementContact, bool) {
	if !utf8.ValidString(channel.Value) || strings.ContainsFunc(channel.Value, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf)
	}) {
		return AgreementContact{}, false
	}
	channel.Value = strings.TrimSpace(channel.Value)
	if channel.Value == "" {
		return AgreementContact{}, false
	}
	switch channel.Kind {
	case "email":
		address, err := mail.ParseAddress(channel.Value)
		if len(channel.Value) > 254 || err != nil || address.Name != "" || address.Address != channel.Value ||
			strings.ContainsAny(channel.Value, "\"<>?/#&%:;()") {
			return AgreementContact{}, false
		}
	case "wecom", "wechat_official":
		// A display name or public account ID, not a QR URL, webhook, or HTML.
		if utf8.RuneCountInString(channel.Value) > 100 || strings.ContainsFunc(channel.Value, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune(" ._@()（）-·", r)
		}) {
			return AgreementContact{}, false
		}
	default:
		return AgreementContact{}, false
	}
	return channel, true
}

func normalizeAgreementContacts(in AgreementContacts) (AgreementContacts, error) {
	out := AgreementContacts{Channels: make([]AgreementContact, 0, 3)}
	if in.Channels == nil || len(in.Channels) > 3 {
		return out, ErrAgreementInput
	}
	seen := make(map[string]bool, 3)
	for _, channel := range in.Channels {
		normalized, ok := normalizeAgreementContact(channel)
		if !ok || seen[normalized.Kind] {
			return out, ErrAgreementInput
		}
		seen[normalized.Kind] = true
		out.Channels = append(out.Channels, normalized)
	}
	return out, nil
}

func salvageAgreementContacts(in AgreementContacts) AgreementContacts {
	out := AgreementContacts{Channels: make([]AgreementContact, 0, 3)}
	seen := make(map[string]bool, 3)
	for _, channel := range in.Channels {
		if len(out.Channels) >= 3 {
			break
		}
		normalized, ok := normalizeAgreementContact(channel)
		if !ok || seen[normalized.Kind] {
			continue
		}
		seen[normalized.Kind] = true
		out.Channels = append(out.Channels, normalized)
	}
	return out
}

// PublicContacts reads only the public, validated presentation data; the
// endpoint never projects the arbitrary system-settings collection.
func (s AgreementStore) PublicContacts() (AgreementContacts, error) {
	row, found, err := getSystemSettingByKey(s.DB, agreementContactsKey)
	if err != nil {
		return AgreementContacts{}, err
	}
	if !found {
		return AgreementContacts{Channels: []AgreementContact{}}, nil
	}
	var data AgreementContacts
	if err := json.Unmarshal([]byte(row.Value), &data); err != nil {
		logger.SysWarn("系统设置 agreement_public_support_contacts JSON 损坏，已按空联系方式处理：" + err.Error())
		return AgreementContacts{Channels: []AgreementContact{}}, nil
	}
	normalized, err := normalizeAgreementContacts(data)
	if err != nil {
		logger.SysWarn("系统设置 agreement_public_support_contacts 包含无效项，读取时已过滤无效渠道")
		return salvageAgreementContacts(data), nil
	}
	return normalized, nil
}

func (s AgreementStore) SetPublicContacts(in AgreementContacts) (AgreementContacts, error) {
	data, err := normalizeAgreementContacts(in)
	if err != nil {
		return AgreementContacts{}, err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return AgreementContacts{}, err
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		// Serialize concurrent writers (including creation of the setting).
		// The optional support catalog does not gate publication.
		if _, err := publicationHead(tx, ClientKindExtension, "UPDATE"); err != nil {
			return err
		}
		return saveSystemSettingValue(tx, agreementContactsKey, string(raw), "协议公开支持联系方式")
	})
	return data, err
}
