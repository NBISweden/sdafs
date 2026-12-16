package main

import (
	"os"
)

// detachIfNeeded daemonizes if needed, not supported on Windows
func detachIfNeeded(c mainConfig) (*os.File, error) {

	return nil, nil
}
