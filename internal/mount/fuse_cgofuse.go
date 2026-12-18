//go:build skyfuse

package mount

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/ops"
	"github.com/winfsp/cgofuse/fuse"
)

const fuseOwner = "Mounted drive"

func fuseAvailable() error {
	// cgofuse dynamically loads libfuse on Linux/macOS and WinFsp on Windows.
	// If the shared library is missing, startFuse reports the concrete mount
	// error. Availability itself is a compile-time capability.
	return nil
}

type fuseHandle struct {
	id    string
	path  string
	size  int64
	write bool
}

type fuseFS struct {
	fuse.FileSystemBase

	engine    *ops.Engine
	scope     string
	sessionID string
	owner     string

	mu      sync.Mutex
	nextFh  uint64
	handles map[uint64]*fuseHandle
}

func newFuseFS(engine *ops.Engine, scope, sessionID string) *fuseFS {
	return &fuseFS{
		engine:    engine,
		scope:     scope,
		sessionID: sessionID,
		owner:     fuseOwner,
		nextFh:    1,
		handles:   map[uint64]*fuseHandle{},
	}
}

func (f *fuseFS) opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 60*time.Second)
}

func (f *fuseFS) addHandle(id, path string, size int64, write bool) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh := f.nextFh
	f.nextFh++
	f.handles[fh] = &fuseHandle{id: id, path: path, size: size, write: write}
	return fh
}

func (f *fuseFS) getHandle(fh uint64) *fuseHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.handles[fh]
}

func (f *fuseFS) takeHandle(fh uint64) *fuseHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.handles[fh]
	delete(f.handles, fh)
	return h
}

func (f *fuseFS) handleSize(h *fuseHandle) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return h.size
}

func (f *fuseFS) setHandleSize(h *fuseHandle, size int64) {
	f.mu.Lock()
	h.size = size
	f.mu.Unlock()
}

func (f *fuseFS) growHandleSize(h *fuseHandle, size int64) {
	f.mu.Lock()
	if size > h.size {
		h.size = size
	}
	f.mu.Unlock()
}

func mapFuseErr(err error) int {
	if err == nil {
		return 0
	}
	switch {
	case errors.Is(err, model.ErrNotFound):
		return -fuse.ENOENT
	case errors.Is(err, model.ErrAlreadyExists):
		return -fuse.EEXIST
	case errors.Is(err, model.ErrNotDir):
		return -fuse.ENOTDIR
	case errors.Is(err, model.ErrNotFile):
		return -fuse.EISDIR
	case errors.Is(err, model.ErrDirNotEmpty):
		return -fuse.ENOTEMPTY
	case errors.Is(err, model.ErrPermission), errors.Is(err, model.ErrAuth):
		return -fuse.EACCES
	case errors.Is(err, model.ErrLocked):
		return -fuse.EBUSY
	case errors.Is(err, model.ErrNotSupported):
		return -fuse.ENOTSUP
	case errors.Is(err, model.ErrInvalidPath):
		return -fuse.EINVAL
	case errors.Is(err, model.ErrInsufficientStorage):
		return -fuse.ENOSPC
	default:
		return -fuse.EIO
	}
}

func currentUIDGID() (uint32, uint32) {
	uid, gid := os.Getuid(), os.Getgid()
	if uid < 0 {
		uid = 0
	}
	if gid < 0 {
		gid = 0
	}
	return uint32(uid), uint32(gid)
}

func fillFuseStat(stat *fuse.Stat_t, isDir bool, size int64, mod time.Time) {
	uid, gid := currentUIDGID()
	stat.Uid = uid
	stat.Gid = gid
	if mod.IsZero() {
		mod = time.Now()
	}
	ts := fuse.NewTimespec(mod)
	stat.Atim = ts
	stat.Mtim = ts
	stat.Ctim = ts
	stat.Birthtim = ts
	stat.Blksize = 4096
	if isDir {
		stat.Mode = fuse.S_IFDIR | 0o755
		stat.Nlink = 2
		stat.Size = 0
		stat.Blocks = 0
		return
	}
	stat.Mode = fuse.S_IFREG | 0o644
	stat.Nlink = 1
	stat.Size = size
	if size > 0 {
		stat.Blocks = (size + 511) / 512
	} else {
		stat.Blocks = 0
	}
}

// Init implements the cgofuse filesystem lifecycle hook; no setup is needed.
func (f *fuseFS) Init() {}

// Destroy closes any remaining open Engine handles so their leases and staged
// edits are released when the FUSE host tears down the filesystem.
func (f *fuseFS) Destroy() {
	f.mu.Lock()
	handles := make([]*fuseHandle, 0, len(f.handles))
	for _, h := range f.handles {
		handles = append(handles, h)
	}
	f.handles = map[uint64]*fuseHandle{}
	f.mu.Unlock()
	for _, h := range handles {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := f.engine.CloseHandle(ctx, h.id); err != nil {
			fmt.Fprintf(os.Stderr, "skyfiles fuse: close handle %s: %v\n", h.path, err)
		}
		cancel()
	}
}

// Statfs fills synthetic filesystem statistics with a fixed 4 GiB capacity so
// applications that check free space can make progress.
func (f *fuseFS) Statfs(path string, stat *fuse.Statfs_t) int {
	const blockSize = 4096
	const blocks = uint64(1 << 20) // 4 GiB synthetic capacity
	const files = uint64(1 << 20)
	stat.Bsize = blockSize
	stat.Frsize = blockSize
	stat.Blocks = blocks
	stat.Bfree = blocks / 2
	stat.Bavail = blocks / 2
	stat.Files = files
	stat.Ffree = files / 2
	stat.Favail = files / 2
	stat.Namemax = 255
	return 0
}

// Getattr returns file or directory attributes, using an open handle's tracked
// size for unflushed writes and synthesizing the virtual root when needed.
func (f *fuseFS) Getattr(path string, stat *fuse.Stat_t, fh uint64) int {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err)
	}
	var h *fuseHandle
	if fh != 0 {
		h = f.getHandle(fh)
	}
	ctx, cancel := f.opCtx()
	rf, err := f.engine.Stat(ctx, u)
	cancel()
	if err != nil {
		if errors.Is(err, model.ErrNotFound) && fsPath == "/" {
			fillFuseStat(stat, true, 0, time.Now())
			return 0
		}
		if h != nil {
			fillFuseStat(stat, false, f.handleSize(h), time.Now())
			return 0
		}
		return mapFuseErr(err)
	}
	size := rf.Size
	if h != nil && !rf.IsDir {
		size = f.handleSize(h)
	}
	var mod time.Time
	if rf.ModifiedAt != nil {
		mod = *rf.ModifiedAt
	}
	fillFuseStat(stat, rf.IsDir, size, mod)
	return 0
}

// Readdir lists a mounted directory to the FUSE filler, including "." and
// "..", and stops as soon as the filler returns false.
func (f *fuseFS) Readdir(path string, fill func(name string, stat *fuse.Stat_t, ofst int64) bool, ofst int64, fh uint64) int {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err)
	}
	ctx, cancel := f.opCtx()
	entries, err := f.engine.List(ctx, u)
	cancel()
	if err != nil {
		return mapFuseErr(err)
	}
	fill(".", nil, 0)
	fill("..", nil, 0)
	for _, rf := range entries {
		name := rf.Name
		if name == "" {
			name = model.BaseName(rf.Path)
		}
		if name == "" {
			continue
		}
		var st fuse.Stat_t
		var mod time.Time
		if rf.ModifiedAt != nil {
			mod = *rf.ModifiedAt
		}
		fillFuseStat(&st, rf.IsDir, rf.Size, mod)
		if !fill(name, &st, 0) {
			break
		}
	}
	return 0
}

// Open opens an existing file with the requested access mode, applying
// truncation for write opens and returning a FUSE file handle.
func (f *fuseFS) Open(path string, flags int) (int, uint64) {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err), 0
	}
	write := flags&(fuse.O_WRONLY|fuse.O_RDWR|fuse.O_TRUNC|fuse.O_APPEND) != 0
	mode := "r"
	if write {
		mode = "w"
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	h, err := f.engine.Open(ctx, u, mode, "fuse", f.sessionID, f.owner)
	if err != nil {
		return mapFuseErr(err), 0
	}
	size := h.Size
	if write && flags&fuse.O_TRUNC != 0 {
		if err := f.engine.Truncate(ctx, h.ID, 0); err != nil {
			_ = f.engine.AbortHandle(h.ID)
			return mapFuseErr(err), 0
		}
		size = 0
	}
	fh := f.addHandle(h.ID, u, size, write)
	return 0, fh
}

// Create creates a new file with a dirty write handle and returns its FUSE
// file handle.
func (f *fuseFS) Create(path string, flags int, mode uint32) (int, uint64) {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err), 0
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	h, err := f.engine.Create(ctx, u, "w", "fuse", f.sessionID, f.owner)
	if err != nil {
		return mapFuseErr(err), 0
	}
	fh := f.addHandle(h.ID, u, h.Size, true)
	return 0, fh
}

// Read reads file bytes at ofst into buff through the handle and returns the
// number of bytes copied or a negative FUSE error code.
func (f *fuseFS) Read(path string, buff []byte, ofst int64, fh uint64) int {
	h := f.getHandle(fh)
	if h == nil {
		return -fuse.EBADF
	}
	if len(buff) == 0 {
		return 0
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	data, err := f.engine.Read(ctx, h.id, ofst, int64(len(buff)))
	if err != nil {
		return mapFuseErr(err)
	}
	return copy(buff, data)
}

// Write writes buff at ofst into the staged handle, growing the tracked handle
// size and returning the number of bytes written or a negative FUSE error.
func (f *fuseFS) Write(path string, buff []byte, ofst int64, fh uint64) int {
	h := f.getHandle(fh)
	if h == nil {
		return -fuse.EBADF
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	n, err := f.engine.Write(ctx, h.id, ofst, buff)
	if err != nil {
		return mapFuseErr(err)
	}
	f.growHandleSize(h, ofst+int64(n))
	return n
}

// Truncate resizes an open handle's staged file, or opens, truncates, flushes
// and closes the path when called without a handle.
func (f *fuseFS) Truncate(path string, size int64, fh uint64) int {
	ctx, cancel := f.opCtx()
	defer cancel()
	if h := f.getHandle(fh); h != nil {
		if err := f.engine.Truncate(ctx, h.id, size); err != nil {
			return mapFuseErr(err)
		}
		f.setHandleSize(h, size)
		return 0
	}
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err)
	}
	h, err := f.engine.Open(ctx, u, "w", "fuse", f.sessionID, f.owner)
	if err != nil {
		return mapFuseErr(err)
	}
	if err := f.engine.Truncate(ctx, h.ID, size); err != nil {
		_ = f.engine.AbortHandle(h.ID)
		return mapFuseErr(err)
	}
	if err := f.engine.CloseHandle(ctx, h.ID); err != nil {
		return mapFuseErr(err)
	}
	return 0
}

// Flush saves pending dirty writes for fh to the provider; unknown handles
// succeed so close-time cleanup does not fail spuriously.
func (f *fuseFS) Flush(path string, fh uint64) int {
	h := f.getHandle(fh)
	if h == nil {
		return 0
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	return mapFuseErr(f.engine.Flush(ctx, h.id))
}

// Fsync flushes the handle like Flush, providing the durability barrier FUSE
// callers expect before closing or checkpointing a file.
func (f *fuseFS) Fsync(path string, datasync bool, fh uint64) int {
	return f.Flush(path, fh)
}

// Release removes fh and closes its Engine handle, flushing dirty edits with a
// bounded background timeout; close failures are logged rather than returned.
func (f *fuseFS) Release(path string, fh uint64) int {
	h := f.takeHandle(fh)
	if h == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := f.engine.CloseHandle(ctx, h.id); err != nil {
		fmt.Fprintf(os.Stderr, "skyfiles fuse: release %s: %v\n", path, err)
	}
	return 0
}

// Unlink deletes a non-directory entry, rejecting directories with EISDIR.
func (f *fuseFS) Unlink(path string) int {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err)
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	if rf, err := f.engine.Stat(ctx, u); err == nil && rf.IsDir {
		return -fuse.EISDIR
	}
	return mapFuseErr(f.engine.Delete(ctx, u, "fuse", f.sessionID))
}

// Rmdir removes only an empty directory, rejecting non-directories with
// ENOTDIR and non-empty directories with ENOTEMPTY (POSIX rmdir semantics).
// Recursive deletion is available via Unlink on files and explicit
// RemoveAll-style operations, never implicitly through Rmdir.
func (f *fuseFS) Rmdir(path string) int {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err)
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	rf, err := f.engine.Stat(ctx, u)
	if err != nil {
		return mapFuseErr(err)
	}
	if !rf.IsDir {
		return -fuse.ENOTDIR
	}
	children, err := f.engine.List(ctx, u)
	if err != nil {
		return mapFuseErr(err)
	}
	if len(children) > 0 {
		return -fuse.ENOTEMPTY
	}
	return mapFuseErr(f.engine.Delete(ctx, u, "fuse", f.sessionID))
}

// Mkdir creates a directory at path with the requested mode ignored in favor
// of the unified provider's directory model.
func (f *fuseFS) Mkdir(path string, mode uint32) int {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err)
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	return mapFuseErr(f.engine.Mkdir(ctx, u, "fuse", f.sessionID))
}

// Rename moves an entry between paths within the mounted scope.
func (f *fuseFS) Rename(oldpath string, newpath string) int {
	oldU, err := f.engine.MountPath(f.scope, cleanFSPath(oldpath))
	if err != nil {
		return mapFuseErr(err)
	}
	newU, err := f.engine.MountPath(f.scope, cleanFSPath(newpath))
	if err != nil {
		return mapFuseErr(err)
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	return mapFuseErr(f.engine.Move(ctx, oldU, newU, "fuse", f.sessionID))
}

// Chmod accepts permission changes as a no-op because cloud files synthesize
// fixed modes.
func (f *fuseFS) Chmod(path string, mode uint32) int { return 0 }

// Chown accepts ownership changes as a no-op because cloud files synthesize
// the current process's uid/gid.
func (f *fuseFS) Chown(path string, uid uint32, gid uint32) int {
	return 0
}

// Utimens accepts timestamp changes as a no-op since modification times are
// controlled by the remote provider.
func (f *fuseFS) Utimens(path string, tmsp []fuse.Timespec) int { return 0 }

// Access grants access checks; actual authorization is enforced by the unified
// provider when operations run.
func (f *fuseFS) Access(path string, mask uint32) int { return 0 }

// Opendir verifies that path is a directory and returns a dummy handle since
// directory listings are fetched directly by Readdir.
func (f *fuseFS) Opendir(path string) (int, uint64) {
	fsPath := cleanFSPath(path)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return mapFuseErr(err), 0
	}
	ctx, cancel := f.opCtx()
	defer cancel()
	rf, err := f.engine.Stat(ctx, u)
	if err != nil {
		return mapFuseErr(err), 0
	}
	if !rf.IsDir {
		return -fuse.ENOTDIR, 0
	}
	return 0, 0
}

// Releasedir accepts directory-handle release as a no-op because Opendir keeps
// no per-directory state.
func (f *fuseFS) Releasedir(path string, fh uint64) int { return 0 }

// Fsyncdir accepts directory sync requests as a no-op because directory
// listings are not locally cached across calls.
func (f *fuseFS) Fsyncdir(path string, datasync bool, fh uint64) int {
	return 0
}

func escapeMountPath(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch r {
		case ' ':
			b.WriteString(`\040`)
		case '\t':
			b.WriteString(`\011`)
		case '\n':
			b.WriteString(`\012`)
		case '\\':
			b.WriteString(`\134`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func mountpointMounted(mountpoint string) bool {
	abs, err := filepath.Abs(mountpoint)
	if err != nil {
		abs = mountpoint
	}
	candidates := []string{escapeMountPath(abs)}
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
		candidates = append(candidates, escapeMountPath(real))
	}
	file, err := os.Open("/proc/self/mounts")
	if err != nil {
		return false
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		for _, cand := range candidates {
			if fields[1] == cand {
				return true
			}
		}
	}
	return false
}

// startFuse mounts fs on mountpoint and waits until the mount is visible (on
// Linux) or has started serving.
func startFuse(engine *ops.Engine, scope, sessionID, mountpoint string) (func() error, <-chan struct{}, error) {
	debuglog.Logf("mount", "fuse start scope=%s target=%s session=%s", scope, mountpoint, sessionID)
	if err := fuseAvailable(); err != nil {
		debuglog.Warnf("mount", "fuse unavailable scope=%s target=%s err=%v", scope, mountpoint, err)
		return nil, nil, err
	}
	fs := newFuseFS(engine, scope, sessionID)
	host := fuse.NewFileSystemHost(fs)
	host.SetCapReaddirPlus(false)
	host.SetCapOpenTrunc(true)
	opts := []string{
		"-o", "fsname=SkyFiles",
		"-o", "subtype=skyfiles",
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		// volname is understood by macFUSE/WinFsp but rejected by Linux libfuse3.
		opts = append(opts, "-o", "volname=SkyFiles")
	}
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				select {
				case result <- fmt.Errorf("fuse mount failed: %v", r):
				default:
				}
			}
		}()
		ok := host.Mount(mountpoint, opts)
		if !ok {
			result <- errors.New("fuse mount failed (ensure FUSE/fusermount is installed and /dev/fuse is accessible)")
			return
		}
		result <- nil
	}()

	ready := false
	if runtime.GOOS == "linux" {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case mountErr := <-result:
				<-done
				if mountErr == nil {
					mountErr = errors.New("fuse mount exited immediately")
				}
				return nil, nil, mountErr
			case <-time.After(30 * time.Millisecond):
			}
			if mountpointMounted(mountpoint) {
				ready = true
				break
			}
		}
	} else {
		select {
		case mountErr := <-result:
			<-done
			if mountErr == nil {
				mountErr = errors.New("fuse mount exited immediately")
			}
			return nil, nil, mountErr
		case <-time.After(400 * time.Millisecond):
			ready = true
		}
	}
	if !ready {
		debuglog.Warnf("mount", "fuse mount not ready scope=%s target=%s", scope, mountpoint)
		_ = host.Unmount()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return nil, nil, fmt.Errorf("fuse mount did not become ready at %s", mountpoint)
	}

	var once sync.Once
	var closeErr error
	closeFn := func() error {
		once.Do(func() {
			_ = host.Unmount()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				closeErr = errors.New("timed out waiting for fuse unmount")
			}
		})
		return closeErr
	}
	debuglog.Infof("mount", "fuse mounted scope=%s target=%s", scope, mountpoint)
	return closeFn, done, nil
}
