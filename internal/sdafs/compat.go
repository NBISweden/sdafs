package sdafs

// Types used for the operations SDAfs provides. These are independent of any
// FUSE library, the translation to the FUSE layer in use is done by
// internal/gofuseadapter.

import (
	"os"
	"syscall"
	"time"
)

// Dirent is a directory entry
type Dirent struct {
	Offset DirOffset

	Inode InodeID
	Name  string
}

// InodeAttributes holds the attributes we present for an inode
type InodeAttributes struct {
	Size uint64

	Nlink uint32

	Mode os.FileMode

	Rdev uint32

	Atime  time.Time // Time of last access
	Mtime  time.Time // Time of last modification
	Ctime  time.Time // Time of last modification to inode
	Crtime time.Time // Time of creation (OS X only)

	Uid uint32
	Gid uint32
}

type InodeID = uint64
type DirOffset = uint64
type HandleID = uint64

const RootInodeID uint64 = 1

const EIO = syscall.EIO
const ENOENT = syscall.ENOENT
const EEXIST = syscall.EEXIST
const EINVAL = syscall.EINVAL
const EACCES = syscall.EACCES
const EAGAIN = syscall.EAGAIN

// OpContext carries information about the caller of an operation
type OpContext struct {
	Uid uint32
}

// ReadDirOp lists the entries of a directory, starting at Offset. The
// entries are returned in Entries.
type ReadDirOp struct {
	Inode   InodeID
	Handle  HandleID
	Offset  DirOffset
	Entries []Dirent
}

type OpenDirOp struct {
	Inode     InodeID
	Handle    HandleID
	OpContext OpContext
}

type OpenFileOp struct {
	Inode     InodeID
	Handle    HandleID
	OpContext OpContext
}

type ReadFileOp struct {
	Inode     InodeID
	Handle    HandleID
	Offset    int64
	Size      int64
	Dst       []byte
	BytesRead int
}

type ReleaseFileHandleOp struct {
	Inode     InodeID
	Handle    HandleID
	OpContext OpContext
}

type StatFSOp struct {
	BlockSize uint32
}

type ChildInodeEntry struct {
	Attributes InodeAttributes
	Child      InodeID
}

type LookUpInodeOp struct {
	Inode  InodeID
	Parent InodeID
	Name   string
	Entry  ChildInodeEntry
}

type GetInodeAttributesOp struct {
	Inode      InodeID
	Attributes InodeAttributes
}
