package extensionlogs

import (
	"fmt"
	"os"
)

const (
	dockerVolume = "/app/diagnostics"
	DockerStore  = dockerVolume + "/store"
)

// ContainerLogRoot also selects the target of the offline diagnostic repair
// command. Never accept a caller-supplied path or guess from the host mode.
func ContainerLogRoot() (string, error) {
	switch os.Getenv("TIKU_DIAGNOSTIC_STORAGE") {
	case "":
		return "/app/logs", nil
	case "volume":
		return DockerStore, nil
	default:
		return "", fmt.Errorf("unknown TIKU_DIAGNOSTIC_STORAGE, expected volume or unset")
	}
}

// InitContainerStorage runs before any handlers or cleanup goroutines. Keep
// the existing Store pointer shared by the controllers and the scheduler.
func InitContainerStorage() error {
	root, err := ContainerLogRoot()
	if err != nil || root != DockerStore {
		return err
	}
	if err := prepareDockerVolume(); err != nil {
		return fmt.Errorf("cannot initialize diagnostic volume %s: %w", dockerVolume, err)
	}
	Default.dir = root
	return nil
}
