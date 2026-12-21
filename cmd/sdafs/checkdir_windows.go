package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// on Windows, check that the mount point does not exist
func checkMountPoint(mountPoint string) error {
	_, err := os.Stat(mountPoint)
	if err == nil {
		return fmt.Errorf("on Windows, mountpoint must not exist, but %q does so", mountPoint)
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("unexpected error when checking mountpoint %s: %v",
			mountPoint,
			err)
	}

	return nil
}
