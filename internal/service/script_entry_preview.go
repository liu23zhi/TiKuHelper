package service

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"net/url"
	"time"

	"gorm.io/gorm"
)

var errScriptFullAuthorizationInactive = fmt.Errorf("%w：长命令尚未生效、已过期、次数已用完或已撤销", ErrScriptNotFound)

// PublicScriptStartAddressWithDB validates an entry without issuing a ticket,
// counting a run or acquiring a lease. POST repeats the checks under lock.
func PublicScriptStartAddressWithDB(db *gorm.DB, host, path, capability string) (string, error) {
	db = db.Session(&gorm.Session{NewDB: true})
	if capability == "" {
		_, address, _, err := resolveScriptShortEntry(db, host, path, false)
		if err == nil {
			return address, nil
		}
		if errors.Is(err, ErrScriptShortAuthorizationInactive) || !errors.Is(err, ErrScriptNotFound) {
			return "", err
		}
	}
	script, err := ResolvePublicScriptWithDB(db, host, path)
	if err != nil {
		return "", err
	}
	if !scriptLauncherSchemeAllowed(script) {
		return "", ErrScriptNotFound
	}
	if capability != "" {
		expected := scriptLauncherCapability(script)
		if expected == "" || subtle.ConstantTimeCompare([]byte(expected), []byte(capability)) != 1 {
			return "", ErrScriptNotFound
		}
	} else if script.LauncherLocator == nil || !script.LauncherBearerEnabled {
		return "", ErrScriptNotFound
	}
	if status, _ := storedScriptAuthorizationStatus(script, false, time.Now()); status != "active" {
		return "", errScriptFullAuthorizationInactive
	}
	path, _ = cleanScriptRequestPath(path)
	return (&url.URL{Scheme: normalizeScriptScheme(script.Scheme), Host: normalizeScriptLauncherHost(host), Path: path}).String(), nil
}
