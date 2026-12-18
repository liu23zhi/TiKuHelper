//go:build !linux

package extensionlogs

import (
	"os"
)

func enableWindowsLogBind(_ bool) (bool, error) { return false, nil }
func diagnosticPermissions(_ string, info os.FileInfo) (os.FileMode, error) {
	return info.Mode().Perm(), nil
}
