package extensionlogs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	dockerLogBind = "/app/logs"
	dockerVolume  = "/app/diagnostics"
	DockerStore   = dockerVolume + "/store"
)

// ContainerLogRoot also selects the target of the offline diagnostic repair
// command. Never accept a caller-supplied path or guess from the host mode.
func ContainerLogRoot() (string, error) {
	switch os.Getenv("TIKU_DIAGNOSTIC_STORAGE") {
	case "", "windows-bind":
		return dockerLogBind, nil
	case "volume":
		return DockerStore, nil
	default:
		return "", fmt.Errorf("unknown TIKU_DIAGNOSTIC_STORAGE, expected windows-bind, volume or unset")
	}
}

// InitContainerStorage runs before any handlers or cleanup goroutines. Keep
// the existing Store pointer shared by the controllers and the scheduler.
func InitContainerStorage() error {
	root, err := ContainerLogRoot()
	if err != nil {
		return err
	}
	if root == dockerLogBind {
		enabled, err := enableWindowsLogBind(os.Getenv("TIKU_DIAGNOSTIC_STORAGE") == "windows-bind", true)
		if enabled {
			Default.dir = dockerLogBind
		}
		return err
	}
	if err := prepareDockerVolume(); err != nil {
		return fmt.Errorf("cannot initialize diagnostic volume %s: %w", dockerVolume, err)
	}
	Default.dir = root
	return nil
}

// WindowsLogBind verifies the fixed mount before startup or a repair command.
func WindowsLogBind() (bool, error) {
	return enableWindowsLogBind(os.Getenv("TIKU_DIAGNOSTIC_STORAGE") == "windows-bind", false)
}

func diagnosticModeAllowed(path string, info os.FileInfo, forbidden os.FileMode) bool {
	mode, err := diagnosticPermissions(path, info)
	return err == nil && mode&forbidden == 0
}

// Validate existing nodes before legacy path-based reads, writes and cleanup.
// A missing suffix is fine for a first write. A link, alternate mount below
// the approved shared root, or malformed relative path is not.
func validateDiagnosticPath(root, name string, regular bool) error {
	if name == "" || !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return ErrReceiptPath
	}
	path := root
	segments := strings.Split(name, string(os.PathSeparator))
	for i := -1; i < len(segments); i++ {
		if i >= 0 {
			path = filepath.Join(path, segments[i])
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		file := regular && i == len(segments)-1
		if file && !info.Mode().IsRegular() || !file && !info.IsDir() || !diagnosticModeAllowed(path, info, 0) {
			return ErrReceiptPath
		}
	}
	return nil
}
