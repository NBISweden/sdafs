package gofuseadapter

import (
	"syscall"

	gofs "github.com/hanwen/go-fuse/v3/fs"
)

func platformOptions(c MountConfig) []string {
	options := []string{"ro"}

	return options
}

func mount(mountPoint string, root gofs.InodeEmbedder, options *gofs.Options, _ MountConfig) (server, error) {
	// Try mounting directly first (works when root or with CAP_SYS_ADMIN,
	// e.g. in a user namespace) and fall back to fusermount, like
	// jacobsa/fuse did. Direct mounts take read-only as a flag rather than
	// through the "ro" option.
	options.DirectMount = true
	options.DirectMountFlags = syscall.MS_RDONLY | syscall.MS_NOSUID | syscall.MS_NODEV

	return gofs.Mount(mountPoint, root, options)
}
