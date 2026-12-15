//go:build !linux

package extensionlogs

import "errors"

func prepareDockerVolume() error {
	return errors.New("diagnostic volumes require a Linux container")
}
