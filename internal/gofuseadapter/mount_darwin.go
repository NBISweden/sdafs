package gofuseadapter

import (
	"fmt"

	gofs "github.com/hanwen/go-fuse/v3/fs"

	"github.com/hanwen/go-fuse/v3/fskit"
)

func platformOptions(c MountConfig) []string {
	options := []string{"ro"}

	if c.VolumeName != "" {
		options = append(options, "volname="+c.VolumeName)
	}

	return options
}

func mount(mountPoint string, root gofs.InodeEmbedder, options *gofs.Options, _ MountConfig) (server, error) {

	if !fskit.Available() {
		return nil, fmt.Errorf("MacFuse fskit setup not complete, please install MacFuse (https://macfuse.github.io/)")
	}

	return fskit.Mount(mountPoint, root, options)
}
