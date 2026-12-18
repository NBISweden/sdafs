//go:build !windows

package gofuseadapter

import (
	"runtime"

	gofs "github.com/hanwen/go-fuse/v3/fs"
)

func platformOptions(c MountConfig) []string {
	options := []string{"ro"}

	if runtime.GOOS == "darwin" && c.VolumeName != "" {
		options = append(options, "volname="+c.VolumeName)
	}

	return options
}

func mount(mountPoint string, root gofs.InodeEmbedder, options *gofs.Options, _ MountConfig) (server, error) {
	return gofs.Mount(mountPoint, root, options)
}
