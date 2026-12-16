package gofuseadapter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/NBISweden/sdafs/internal/sdafs"
	"github.com/hanwen/go-fuse/v3/fuse"
	"github.com/tj/assert"
)

// fakeEntry is a file or directory in fakeSDA
type fakeEntry struct {
	attr     sdafs.InodeAttributes
	children []sdafs.Dirent
	contents []byte
}

// fakeSDA is a minimal in-memory implementation of the sda interface
type fakeSDA struct {
	lock    sync.Mutex
	inodes  map[sdafs.InodeID]*fakeEntry
	handles map[sdafs.HandleID]sdafs.InodeID
	next    sdafs.HandleID

	// released counts ReleaseFileHandle calls
	released int
	// failLookup makes LookUpInode fail with the given error
	failLookup error
}

func newFakeSDA() *fakeSDA {
	ts := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	dir := sdafs.InodeAttributes{Mode: 0500 | os.ModeDir, Nlink: 1,
		Uid: 1234, Gid: 4321, Atime: ts, Mtime: ts, Ctime: ts}
	file := sdafs.InodeAttributes{Mode: 0400, Nlink: 1, Uid: 1234, Gid: 4321,
		Atime: ts, Mtime: ts, Ctime: ts}

	contents := []byte("hello world, this is some content\n")
	file.Size = uint64(len(contents))

	return &fakeSDA{
		inodes: map[sdafs.InodeID]*fakeEntry{
			sdafs.RootInodeID: {attr: dir, children: []sdafs.Dirent{
				{Offset: 1, Inode: 2, Name: "dataset"},
			}},
			2: {attr: dir, children: []sdafs.Dirent{
				{Offset: 1, Inode: 3, Name: "file.txt"},
				{Offset: 2, Inode: 4, Name: "subdir"},
			}},
			3: {attr: file, contents: contents},
			4: {attr: dir},
		},
		handles: map[sdafs.HandleID]sdafs.InodeID{},
		next:    100,
	}
}

func (f *fakeSDA) get(id sdafs.InodeID) (*fakeEntry, error) {
	f.lock.Lock()
	defer f.lock.Unlock()

	e, ok := f.inodes[id]
	if !ok {
		return nil, sdafs.ENOENT
	}
	return e, nil
}

func (f *fakeSDA) OpenDir(_ context.Context, op *sdafs.OpenDirOp) error {
	_, err := f.get(op.Inode)
	return err
}

func (f *fakeSDA) ReadDir(_ context.Context, op *sdafs.ReadDirOp) error {
	e, err := f.get(op.Inode)
	if err != nil {
		return err
	}
	op.Entries = slices.Clone(e.children)
	return nil
}

func (f *fakeSDA) OpenFile(_ context.Context, op *sdafs.OpenFileOp) error {
	e, err := f.get(op.Inode)
	if err != nil {
		return err
	}
	if e.attr.Mode.IsDir() {
		return sdafs.EINVAL
	}

	f.lock.Lock()
	defer f.lock.Unlock()
	f.next++
	f.handles[f.next] = op.Inode
	op.Handle = f.next
	return nil
}

func (f *fakeSDA) ReadFile(_ context.Context, op *sdafs.ReadFileOp) error {
	f.lock.Lock()
	id, ok := f.handles[op.Handle]
	f.lock.Unlock()
	if !ok {
		return sdafs.EIO
	}

	e, err := f.get(id)
	if err != nil {
		return err
	}

	if op.Offset < int64(len(e.contents)) {
		op.BytesRead = copy(op.Dst, e.contents[op.Offset:])
	}
	return nil
}

func (f *fakeSDA) GetInodeAttributes(_ context.Context, op *sdafs.GetInodeAttributesOp) error {
	e, err := f.get(op.Inode)
	if err != nil {
		return err
	}
	op.Attributes = e.attr
	return nil
}

func (f *fakeSDA) LookUpInode(_ context.Context, op *sdafs.LookUpInodeOp) error {
	if f.failLookup != nil {
		return f.failLookup
	}

	parent, err := f.get(op.Parent)
	if err != nil {
		return err
	}

	for _, c := range parent.children {
		if c.Name == op.Name {
			child, err := f.get(c.Inode)
			if err != nil {
				return err
			}
			op.Entry.Child = c.Inode
			op.Entry.Attributes = child.attr
			return nil
		}
	}

	return sdafs.ENOENT
}

func (f *fakeSDA) ReleaseFileHandle(_ context.Context, op *sdafs.ReleaseFileHandleOp) error {
	f.lock.Lock()
	defer f.lock.Unlock()

	if _, ok := f.handles[op.Handle]; !ok {
		return sdafs.EINVAL
	}
	delete(f.handles, op.Handle)
	f.released++
	return nil
}

func (f *fakeSDA) StatFS(_ context.Context, op *sdafs.StatFSOp) error {
	op.BlockSize = 65536
	return nil
}

func TestToErrno(t *testing.T) {
	assert.Equal(t, syscall.Errno(0), toErrno(nil))
	assert.Equal(t, syscall.ENOENT, toErrno(sdafs.ENOENT))
	assert.Equal(t, syscall.EAGAIN,
		toErrno(fmt.Errorf("wrapped: %w", sdafs.EAGAIN)))
	assert.Equal(t, syscall.EIO, toErrno(errors.New("something else")))
}

func TestFillAttr(t *testing.T) {
	ts := time.Unix(1700000000, 0)
	a := sdafs.InodeAttributes{Size: 1025, Nlink: 1, Mode: 0444, Uid: 7,
		Gid: 8, Atime: ts, Mtime: ts, Ctime: ts}

	var out fuse.Attr
	fillAttr(&a, 42, &out)

	assert.Equal(t, uint64(42), out.Ino)
	assert.Equal(t, uint64(1025), out.Size)
	assert.Equal(t, uint64(3), out.Blocks)
	assert.Equal(t, uint32(fuse.S_IFREG|0444), out.Mode)
	assert.Equal(t, uint32(7), out.Uid)
	assert.Equal(t, uint32(8), out.Gid)
	assert.Equal(t, uint64(1700000000), out.Mtime)

	a.Mode = 0555 | os.ModeDir
	fillAttr(&a, 42, &out)
	assert.Equal(t, uint32(fuse.S_IFDIR|0555), out.Mode)
}

func TestFileHandle(t *testing.T) {
	f := newFakeSDA()
	n := &node{sda: f, id: 3}

	fh, flags, errno := n.Open(context.TODO(), syscall.O_RDONLY)
	assert.Equal(t, syscall.Errno(0), errno)
	assert.Equal(t, uint32(fuse.FOPEN_KEEP_CACHE), flags)

	_, _, errno = n.Open(context.TODO(), syscall.O_RDWR)
	assert.Equal(t, syscall.EROFS, errno)

	h := fh.(*fileHandle)
	buf := make([]byte, 5)
	res, errno := h.Read(context.TODO(), buf, 6)
	assert.Equal(t, syscall.Errno(0), errno)
	data, _ := res.Bytes(nil)
	assert.Equal(t, "world", string(data))

	assert.Equal(t, syscall.Errno(0), h.Release(context.TODO()))
	assert.Equal(t, 1, f.released)
	assert.Equal(t, syscall.EINVAL, h.Release(context.TODO()))

	_, _, errno = (&node{sda: f, id: 99}).Open(context.TODO(), syscall.O_RDONLY)
	assert.Equal(t, syscall.ENOENT, errno)
}

// canMount checks whether we're able to do FUSE mounts here
func canMount(t *testing.T) {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Skip("mount test only done on Linux")
	}

	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("no /dev/fuse available")
	}

	_, err3 := exec.LookPath("fusermount3")
	_, err := exec.LookPath("fusermount")
	if err3 != nil && err != nil && os.Geteuid() != 0 {
		t.Skip("no fusermount available")
	}
}

func TestMount(t *testing.T) {
	canMount(t)

	f := newFakeSDA()
	mp := t.TempDir()

	m, err := mountSDA(mp, f, MountConfig{FSName: "sdafs_test"})
	if err != nil {
		t.Skipf("mount not possible in this environment: %v", err)
	}

	unmounted := false
	defer func() {
		if !unmounted {
			m.Unmount() // nolint:errcheck
		}
	}()

	entries, err := os.ReadDir(mp)
	assert.Nil(t, err, "unexpected error reading root")
	assert.Equal(t, 1, len(entries))
	assert.Equal(t, "dataset", entries[0].Name())
	assert.True(t, entries[0].IsDir())

	entries, err = os.ReadDir(filepath.Join(mp, "dataset"))
	assert.Nil(t, err, "unexpected error reading dataset")
	assert.Equal(t, 2, len(entries))
	assert.Equal(t, "file.txt", entries[0].Name())
	assert.False(t, entries[0].IsDir())
	assert.Equal(t, "subdir", entries[1].Name())
	assert.True(t, entries[1].IsDir())

	st, err := os.Stat(filepath.Join(mp, "dataset", "file.txt"))
	assert.Nil(t, err, "unexpected error from stat")
	assert.Equal(t, int64(len(f.inodes[3].contents)), st.Size())
	assert.Equal(t, fs.FileMode(0400), st.Mode())
	assert.Equal(t, f.inodes[3].attr.Mtime, st.ModTime().UTC())
	sys := st.Sys().(*syscall.Stat_t)
	assert.Equal(t, uint32(1234), sys.Uid)
	assert.Equal(t, uint32(4321), sys.Gid)

	data, err := os.ReadFile(filepath.Join(mp, "dataset", "file.txt"))
	assert.Nil(t, err, "unexpected error reading file")
	assert.Equal(t, f.inodes[3].contents, data)

	_, err = os.Stat(filepath.Join(mp, "dataset", "missing"))
	assert.True(t, errors.Is(err, fs.ErrNotExist), "expected not exist, got %v", err)

	_, err = os.OpenFile(filepath.Join(mp, "dataset", "file.txt"), os.O_WRONLY, 0)
	assert.NotNil(t, err, "opening for write should fail")

	var sfs syscall.Statfs_t
	err = syscall.Statfs(mp, &sfs)
	assert.Nil(t, err, "unexpected error from statfs")
	assert.Equal(t, int64(65536), sfs.Bsize)

	joined := make(chan error, 1)
	go func() {
		joined <- m.Join(context.Background())
	}()

	assert.Nil(t, m.Unmount(), "unexpected error from unmount")
	unmounted = true

	select {
	case err := <-joined:
		assert.Nil(t, err, "unexpected error from Join")
	case <-time.After(10 * time.Second):
		t.Fatal("Join did not return after unmount")
	}

}

func TestMountFailure(t *testing.T) {
	canMount(t)

	_, err := mountSDA(filepath.Join(t.TempDir(), "doesnotexist"), newFakeSDA(),
		MountConfig{})
	assert.NotNil(t, err, "mount on missing directory should fail")
}
