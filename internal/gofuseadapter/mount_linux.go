package gofuseadapter

import (
	gofs "github.com/hanwen/go-fuse/v3/fs"
)

func platformOptions(c MountConfig) []string {
	options := []string{"ro"}

	return options
}

func mount(mountPoint string, root gofs.InodeEmbedder, options *gofs.Options, _ MountConfig) (server, error) {
	return gofs.Mount(mountPoint, root, options)
}
