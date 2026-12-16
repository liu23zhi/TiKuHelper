//go:build !linux

package extensionlogs

import (
	"errors"
	"os"
)

func enableWindowsLogBind(explicit, _ bool) (bool, error) {
	if explicit {
		return false, errors.New("windows-bind requires a Linux container")
	}
	return false, nil
}
func diagnosticPermissions(_ string, info os.FileInfo) (os.FileMode, error) {
	return info.Mode().Perm(), nil
}
