//go:build !linux

package main

import (
	"errors"
	"os"
)

func repairLogStorage(string) (os.FileMode, os.FileMode, error) {
	return 0, 0, errors.New("only supported in the Linux container")
}

func repairDiagnosticStorage(string) error {
	return errors.New("only supported in the Linux container")
}
