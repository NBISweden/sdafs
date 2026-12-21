package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkMountPoint goes through known protected directories where mounts will
// probably fail and errors if it sees such
func checkMountPoint(mountPath string) error {

	absPath, err := filepath.Abs(mountPath)
	if err != nil {
		return err
	}

	// Get the path to mount at
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		realPath = absPath
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}

	protectedDirs := []string{
		filepath.Join(home, "Desktop"),
		filepath.Join(home, "Documents"),
		filepath.Join(home, "Downloads"),
		filepath.Join(home, "Library", "CloudStorage"),
	}

	for _, dir := range protectedDirs {

		if realPath == dir || strings.HasPrefix(realPath, dir+string(filepath.Separator)) {
			return fmt.Errorf(
				"macOS blocks mounting inside protected folder %q (TCC/Sandbox restriction on fskitd). "+
					"Please use a folder outside Desktop/Documents/Downloads etc.",
				dir,
			)
		}
	}

	return nil
}
