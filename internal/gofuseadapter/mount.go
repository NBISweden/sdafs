package gofuseadapter

import (
	"context"
	"fmt"

	"github.com/NBISweden/sdafs/internal/sdafs"
	gofs "github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

// MountConfig holds the settings for a mount
type MountConfig struct {
	// FSName is the name of the file system as shown e.g. in mount(8)
	FSName string
	// VolumeName is the name of the volume where supported (macOS and
	// Windows)
	VolumeName string
	// AllowOther allows others than the mounting user to access the mount
	AllowOther bool
	// Debug enables logging of all FUSE requests
	Debug bool
}

// MountedFS is the interface to abstract a filesystem once mounted
type MountedFS interface {
	// Join waits until the file system is unmounted or the context expires
	Join(context.Context) error
	// Unmount unmounts the file system
	Unmount() error
}

// server is what the platform specific mount gives us back
type server interface {
	Wait()
	Unmount() error
}

type mounted struct {
	server server
}

// Join waits until the file system is unmounted or the context expires
func (m *mounted) Join(ctx context.Context) error {
	done := make(chan struct{})

	go func() {
		m.server.Wait()
		close(done)
	}()

	select {
	case <-ctx.Done():
		return fmt.Errorf("timeout while waiting for unmount: %w", ctx.Err())
	case <-done:
		return nil
	}
}

// Unmount unmounts the file system
func (m *mounted) Unmount() error {
	return m.server.Unmount()
}

// Mount mounts the SDAfs at the mountpoint and starts serving requests. It
// returns once the file system is mounted.
func Mount(mountPoint string, s *sdafs.SDAfs, c MountConfig) (MountedFS, error) {
	return mountSDA(mountPoint, s, c)
}

func mountSDA(mountPoint string, s sda, c MountConfig) (MountedFS, error) {
	options := &gofs.Options{
		MountOptions: fuse.MountOptions{
			AllowOther: c.AllowOther,
			FsName:     c.FSName,
			Name:       "sdafs",
			Options:    platformOptions(c),
			Debug:      c.Debug,
		},
	}

	srv, err := mount(mountPoint, newRoot(s), options, c)
	if err != nil {
		return nil, fmt.Errorf("mount at %s failed: %w", mountPoint, err)
	}

	return &mounted{server: srv}, nil
}
