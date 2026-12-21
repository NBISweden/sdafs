// Package gofuseadapter exposes an SDAfs through go-fuse
// (github.com/hanwen/go-fuse/v3/fs). On Linux and macOS the file system is
// served through the FUSE kernel interface, on Windows through WinFsp.
package gofuseadapter

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"syscall"

	"github.com/NBISweden/sdafs/internal/sdafs"
	gofs "github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

// sda is the subset of SDAfs functionality we use, an interface to allow
// for testing
type sda interface {
	OpenDir(ctx context.Context, op *sdafs.OpenDirOp) error
	ReadDir(ctx context.Context, op *sdafs.ReadDirOp) error
	OpenFile(ctx context.Context, op *sdafs.OpenFileOp) error
	ReadFile(ctx context.Context, op *sdafs.ReadFileOp) error
	GetInodeAttributes(ctx context.Context, op *sdafs.GetInodeAttributesOp) error
	LookUpInode(ctx context.Context, op *sdafs.LookUpInodeOp) error
	ReleaseFileHandle(ctx context.Context, op *sdafs.ReleaseFileHandleOp) error
	StatFS(ctx context.Context, op *sdafs.StatFSOp) error
}

// node represents a file or directory in the go-fuse tree, it refers to the
// corresponding inode in SDAfs
type node struct {
	gofs.Inode

	sda sda
	id  sdafs.InodeID
}

// newRoot returns the root node for the given SDAfs
func newRoot(s sda) *node {
	return &node{sda: s, id: sdafs.RootInodeID}
}

// Force verification that these are achievable

var _ = (gofs.NodeGetattrer)((*node)(nil))
var _ = (gofs.NodeLookuper)((*node)(nil))
var _ = (gofs.NodeOpendirer)((*node)(nil))
var _ = (gofs.NodeReaddirer)((*node)(nil))
var _ = (gofs.NodeOpener)((*node)(nil))
var _ = (gofs.NodeStatfser)((*node)(nil))

// toErrno maps errors from SDAfs to an errno suitable to return through FUSE
func toErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}

	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno
	}

	return syscall.EIO
}

// callerContext extracts the information about the caller we pass on to
// SDAfs
func callerContext(ctx context.Context) sdafs.OpContext {
	caller, ok := fuse.FromContext(ctx)
	if !ok {
		return sdafs.OpContext{}
	}

	return sdafs.OpContext{Uid: caller.Uid}
}

// typeBits returns the file type bits for the attributes
func typeBits(a *sdafs.InodeAttributes) uint32 {
	if a.Mode&fs.ModeDir != 0 {
		return fuse.S_IFDIR
	}

	return fuse.S_IFREG
}

// fillAttr translates attributes from SDAfs to go-fuse
func fillAttr(a *sdafs.InodeAttributes, ino sdafs.InodeID, out *fuse.Attr) {
	out.Ino = ino
	out.Size = a.Size
	out.Blocks = (a.Size + 511) / 512
	out.Nlink = a.Nlink
	out.Rdev = a.Rdev
	out.Uid = a.Uid
	out.Gid = a.Gid
	out.Mode = uint32(a.Mode.Perm()) | typeBits(a)
	out.SetTimes(&a.Atime, &a.Mtime, &a.Ctime)
}

// Getattr provides stat(2)
func (n *node) Getattr(ctx context.Context,
	_ gofs.FileHandle,
	out *fuse.AttrOut) syscall.Errno {

	op := sdafs.GetInodeAttributesOp{Inode: n.id}

	if err := n.sda.GetInodeAttributes(ctx, &op); err != nil {
		slog.Debug("error from GetInodeAttributes", "inode", n.id, "err", err)
		return toErrno(err)
	}

	fillAttr(&op.Attributes, n.id, &out.Attr)

	return 0
}

// Lookup finds the named entry in the directory
func (n *node) Lookup(ctx context.Context,
	name string,
	out *fuse.EntryOut) (*gofs.Inode, syscall.Errno) {

	op := sdafs.LookUpInodeOp{Parent: n.id, Name: name}

	if err := n.sda.LookUpInode(ctx, &op); err != nil {
		slog.Debug("error from LookUpInode", "parent", n.id, "name", name,
			"err", err)
		return nil, toErrno(err)
	}

	child := op.Entry.Child
	fillAttr(&op.Entry.Attributes, child, &out.Attr)

	stable := gofs.StableAttr{
		Mode: typeBits(&op.Entry.Attributes),
		Ino:  child,
	}

	return n.NewInode(ctx, &node{sda: n.sda, id: child}, stable), 0
}

// Opendir checks access to the directory
func (n *node) Opendir(ctx context.Context) syscall.Errno {
	op := sdafs.OpenDirOp{Inode: n.id, OpContext: callerContext(ctx)}

	if err := n.sda.OpenDir(ctx, &op); err != nil {
		slog.Debug("error from OpenDir", "inode", n.id, "err", err)
		return toErrno(err)
	}

	return 0
}

// Readdir lists the directory
func (n *node) Readdir(ctx context.Context) (gofs.DirStream, syscall.Errno) {
	op := sdafs.ReadDirOp{Inode: n.id}

	if err := n.sda.ReadDir(ctx, &op); err != nil {
		slog.Debug("error from ReadDir", "inode", n.id, "err", err)
		return nil, toErrno(err)
	}

	entries := make([]fuse.DirEntry, 0, len(op.Entries))

	for _, e := range op.Entries {
		// Attributes are kept in memory, so this is cheap
		attrOp := sdafs.GetInodeAttributesOp{Inode: e.Inode}
		if err := n.sda.GetInodeAttributes(ctx, &attrOp); err != nil {
			slog.Debug("error from GetInodeAttributes in Readdir",
				"inode", e.Inode, "err", err)
			return nil, toErrno(err)
		}

		entries = append(entries, fuse.DirEntry{
			Name: e.Name,
			Ino:  e.Inode,
			Mode: typeBits(&attrOp.Attributes),
		})
	}

	return gofs.NewListDirStream(entries), 0
}

// Open provides open(2) for files, only reading is supported
func (n *node) Open(ctx context.Context,
	flags uint32) (gofs.FileHandle, uint32, syscall.Errno) {

	if flags&(syscall.O_WRONLY|syscall.O_RDWR) != 0 {
		return nil, 0, syscall.EROFS
	}

	op := sdafs.OpenFileOp{Inode: n.id, OpContext: callerContext(ctx)}

	if err := n.sda.OpenFile(ctx, &op); err != nil {
		slog.Debug("error from OpenFile", "inode", n.id, "err", err)
		return nil, 0, toErrno(err)
	}

	// Contents never change, so the kernel may keep its cache between opens
	return &fileHandle{sda: n.sda, inode: n.id, handle: op.Handle},
		fuse.FOPEN_KEEP_CACHE, 0
}

// Statfs provides statfs(2)
func (n *node) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	op := sdafs.StatFSOp{}

	if err := n.sda.StatFS(ctx, &op); err != nil {
		return toErrno(err)
	}

	out.Bsize = op.BlockSize
	out.Frsize = op.BlockSize
	out.NameLen = 255

	return 0
}

// fileHandle is an open file
type fileHandle struct {
	sda    sda
	inode  sdafs.InodeID
	handle sdafs.HandleID
}

var _ = (gofs.FileReader)((*fileHandle)(nil))
var _ = (gofs.FileReleaser)((*fileHandle)(nil))

// Read reads from the file
func (f *fileHandle) Read(ctx context.Context,
	dest []byte,
	off int64) (fuse.ReadResult, syscall.Errno) {

	op := sdafs.ReadFileOp{
		Inode:  f.inode,
		Handle: f.handle,
		Offset: off,
		Size:   int64(len(dest)),
		Dst:    dest,
	}

	if err := f.sda.ReadFile(ctx, &op); err != nil {
		slog.Debug("error from ReadFile", "inode", f.inode, "err", err)
		return nil, toErrno(err)
	}

	return fuse.ReadResultData(dest[:op.BytesRead]), 0
}

// Release closes the file
func (f *fileHandle) Release(ctx context.Context) syscall.Errno {
	op := sdafs.ReleaseFileHandleOp{Inode: f.inode, Handle: f.handle}

	if err := f.sda.ReleaseFileHandle(ctx, &op); err != nil {
		slog.Debug("error from ReleaseFileHandle", "inode", f.inode,
			"err", err)
		return toErrno(err)
	}

	return 0
}
