package gofuseadapter

import (
	"fmt"

	gofs "github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/winfsp"
)

func platformOptions(c MountConfig) []string {
	// Kernel mount options don't apply for WinFsp
	return nil
}

func mount(mountPoint string, root gofs.InodeEmbedder, options *gofs.Options, c MountConfig) (server, error) {
	if !winfsp.Available() {
		return nil, fmt.Errorf("WinFsp is not installed, see https://winfsp.dev/")
	}

	// For WinFsp, FsName gives the volume label
	if c.VolumeName != "" {
		options.FsName = c.VolumeName
	}

	return winfsp.Mount(mountPoint, root, options)
}
