package main

import (
	"fmt"
	"os"
)

// no known specific failures for Linux
func checkMountPoint(mountPoint string) error {

	st, err := os.Stat(mountPoint)

	if err != nil {
		return fmt.Errorf("error while checking desired mount point %s: %v",
			mountPoint, err)
	}

	if !st.IsDir() {
		return fmt.Errorf("error while checking mount point %s: not a directory", mountPoint)
	}

	// TODO: Can we define an appropriate test to see if we have the correct
	// permissions for the mount point?

	return nil
}
