package mount

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/ops"
	"golang.org/x/net/webdav"
)

// startWebDAV starts an in-process loopback WebDAV server for scope protected
// by HTTP Basic auth using token. It returns the base URL, a cancel function,
// a closer and a channel closed when serving stops. The closer attempts a
// graceful HTTP shutdown and then force-closes lingering streaming/keep-alive
// connections so unmount always completes.
func startWebDAV(engine *ops.Engine, scope, sessionID, token string) (location string, cancel context.CancelFunc, closer func() error, done <-chan struct{}, err error) {
	fs := &opsFS{
		engine:    engine,
		scope:     scope,
		sessionID: sessionID,
	}
	h := &webdav.Handler{
		Prefix:     "",
		FileSystem: fs,
		LockSystem: webdav.NewMemLS(),
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, nil, fmt.Errorf("listen for webdav: %w", err)
	}
	baseCtx, cancelFn := context.WithCancel(context.Background())
	srv := &http.Server{
		Handler:           basicAuth("skyfiles", token, h),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return baseCtx
		},
	}
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			debuglog.Warnf("mount", "webdav serve failed scope=%s err=%v", scope, serveErr)
		}
	}()
	debuglog.Logf("mount", "webdav serving scope=%s location=http://%s", scope, ln.Addr().String())
	loc := "http://" + ln.Addr().String()
	var once sync.Once
	closeFn := func() error {
		var closeErr error
		once.Do(func() {
			ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			defer c()
			if shutdownErr := srv.Shutdown(ctx); shutdownErr != nil {
				// Active keep-alive/streaming clients can hold graceful shutdown
				// open. Force-close their connections; the mount is going away,
				// so a completed Close means the unmount succeeded.
				if forceErr := srv.Close(); forceErr != nil && !errors.Is(forceErr, http.ErrServerClosed) {
					closeErr = forceErr
				}
			}
			select {
			case <-doneCh:
			case <-time.After(2 * time.Second):
			}
			cancelFn()
		})
		return closeErr
	}
	return loc, cancelFn, closeFn, doneCh, nil
}

func basicAuth(user, pass string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		userOK := subtle.ConstantTimeCompare([]byte(u), []byte(user)) == 1
		passOK := subtle.ConstantTimeCompare([]byte(p), []byte(pass)) == 1
		if !ok || !userOK || !passOK {
			debuglog.Warnf("mount", "webdav auth failure method=%s path=%s remote=%s", r.Method, r.URL.Path, r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", `Basic realm="SkyFiles"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// opsFS adapts ops.Engine to webdav.FileSystem. All incoming names are
// mount-relative absolute slash paths; they are mapped through Engine.MountPath.
type opsFS struct {
	engine    *ops.Engine
	scope     string
	sessionID string
}

const davOwner = "WebDAV client"

func cleanFSPath(name string) string {
	p := filepath.ToSlash(name)
	p = "/" + strings.TrimPrefix(p, "/")
	p = path.Clean(p)
	if p == "." || p == "" {
		return "/"
	}
	return p
}

func (f *opsFS) unified(name string) (string, string, error) {
	fsPath := cleanFSPath(name)
	u, err := f.engine.MountPath(f.scope, fsPath)
	if err != nil {
		return "", fsPath, mapDAVError("resolve", fsPath, err)
	}
	return u, fsPath, nil
}

// davError wraps sentinel errors in *os.PathError whose Err is exactly the
// sentinel, so both errors.Is and the legacy os.IsNotExist/os.IsExist/
// os.IsPermission checks used by x/net/webdav match.
func davError(op, name string, sentinel error, _ error) error {
	return &os.PathError{Op: op, Path: name, Err: sentinel}
}

func mapDAVError(op, name string, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, model.ErrNotFound):
		return davError(op, name, os.ErrNotExist, err)
	case errors.Is(err, model.ErrAlreadyExists):
		return davError(op, name, os.ErrExist, err)
	case errors.Is(err, model.ErrPermission), errors.Is(err, model.ErrLocked), errors.Is(err, model.ErrAuth):
		return davError(op, name, os.ErrPermission, err)
	case errors.Is(err, model.ErrInvalidPath), errors.Is(err, model.ErrNotDir), errors.Is(err, model.ErrNotFile):
		return davError(op, name, os.ErrInvalid, err)
	default:
		return err
	}
}

type davFileInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
}

// Name returns the base name exposed to WebDAV clients.
func (fi *davFileInfo) Name() string { return fi.name }

// Size returns the file size in bytes, or zero for directories.
func (fi *davFileInfo) Size() int64 { return fi.size }

// Mode returns the synthetic Unix mode (directory 0755 or file 0644).
func (fi *davFileInfo) Mode() os.FileMode { return fi.mode }

// ModTime returns the remote modification time, or the zero time if unknown.
func (fi *davFileInfo) ModTime() time.Time { return fi.modTime }

// IsDir reports whether the entry is a directory.
func (fi *davFileInfo) IsDir() bool { return fi.mode.IsDir() }

// Sys returns nil; SkyFiles exposes no platform-specific file metadata.
func (fi *davFileInfo) Sys() any { return nil }

func davInfoFromRemote(rf model.RemoteFile, fallbackName string) *davFileInfo {
	name := rf.Name
	if name == "" {
		if fallbackName != "" {
			name = fallbackName
		} else {
			name = model.BaseName(rf.Path)
		}
	}
	mode := os.FileMode(0o644)
	size := rf.Size
	if rf.IsDir {
		mode = os.ModeDir | 0o755
		size = 0
	}
	var mod time.Time
	if rf.ModifiedAt != nil {
		mod = rf.ModifiedAt.UTC()
	}
	return &davFileInfo{name: name, size: size, mode: mode, modTime: mod}
}

// Stat returns metadata for a mount-relative path, synthesizing a root entry
// when the selected scope has no explicit root object.
func (f *opsFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	u, fsPath, err := f.unified(name)
	if err != nil {
		return nil, err
	}
	rf, err := f.engine.Stat(ctx, u)
	if err != nil {
		return nil, mapDAVError("stat", fsPath, err)
	}
	fallback := ""
	if fsPath == "/" {
		fallback = "SkyFiles"
	} else {
		fallback = model.BaseName(fsPath)
	}
	return davInfoFromRemote(rf, fallback), nil
}

// Mkdir creates a directory at a mount-relative path; the virtual root cannot
// be created again.
func (f *opsFS) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	u, fsPath, err := f.unified(name)
	if err != nil {
		return err
	}
	if fsPath == "/" {
		return davError("mkdir", fsPath, os.ErrExist, model.ErrAlreadyExists)
	}
	if err := f.engine.Mkdir(ctx, u, "webdav", f.sessionID); err != nil {
		return mapDAVError("mkdir", fsPath, err)
	}
	return nil
}

func hasWriteFlag(flag int) bool {
	return flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
}

// OpenFile opens a file or directory for WebDAV, mapping write/create/truncate/
// append flags onto Engine handles and opaque per-open file handles.
func (f *opsFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	u, fsPath, err := f.unified(name)
	if err != nil {
		return nil, err
	}
	write := hasWriteFlag(flag)
	stat, statErr := f.engine.Stat(ctx, u)

	if write {
		if fsPath == "/" {
			return nil, davError("open", fsPath, os.ErrPermission, model.ErrPermission)
		}
		if statErr == nil {
			if stat.IsDir {
				return nil, davError("open", fsPath, os.ErrInvalid, model.ErrNotFile)
			}
			h, err := f.engine.Open(ctx, u, "w", "webdav", f.sessionID, davOwner)
			if err != nil {
				return nil, mapDAVError("open", fsPath, err)
			}
			size := h.Size
			if flag&os.O_TRUNC != 0 {
				if err := f.engine.Truncate(ctx, h.ID, 0); err != nil {
					_ = f.engine.AbortHandle(h.ID)
					return nil, mapDAVError("truncate", fsPath, err)
				}
				size = 0
			}
			info := davInfoFromRemote(stat, model.BaseName(fsPath))
			info.size = size
			offset := int64(0)
			if flag&os.O_APPEND != 0 {
				offset = size
			}
			return &davFile{
				ctx:      ctx,
				engine:   f.engine,
				handleID: h.ID,
				unified:  u,
				name:     info.Name(),
				isDir:    false,
				write:    true,
				flags:    flag,
				offset:   offset,
				size:     size,
				info:     info,
			}, nil
		}
		if !errors.Is(statErr, model.ErrNotFound) {
			return nil, mapDAVError("open", fsPath, statErr)
		}
		if flag&os.O_CREATE == 0 {
			return nil, davError("open", fsPath, os.ErrNotExist, statErr)
		}
		h, err := f.engine.Create(ctx, u, "w", "webdav", f.sessionID, davOwner)
		if err != nil {
			return nil, mapDAVError("create", fsPath, err)
		}
		info := &davFileInfo{name: model.BaseName(fsPath), size: 0, mode: 0o644, modTime: time.Now().UTC()}
		return &davFile{
			ctx:      ctx,
			engine:   f.engine,
			handleID: h.ID,
			unified:  u,
			name:     info.name,
			isDir:    false,
			write:    true,
			flags:    flag,
			offset:   0,
			size:     0,
			info:     info,
		}, nil
	}

	// Read-only open.
	if statErr != nil {
		return nil, mapDAVError("open", fsPath, statErr)
	}
	info := davInfoFromRemote(stat, model.BaseName(fsPath))
	if stat.IsDir {
		return &davFile{
			ctx:     ctx,
			engine:  f.engine,
			unified: u,
			name:    info.Name(),
			isDir:   true,
			info:    info,
		}, nil
	}
	h, err := f.engine.Open(ctx, u, "r", "webdav", f.sessionID, davOwner)
	if err != nil {
		return nil, mapDAVError("open", fsPath, err)
	}
	info.size = h.Size
	return &davFile{
		ctx:      ctx,
		engine:   f.engine,
		handleID: h.ID,
		unified:  u,
		name:     info.Name(),
		isDir:    false,
		write:    false,
		flags:    flag,
		offset:   0,
		size:     h.Size,
		info:     info,
	}, nil
}

// RemoveAll deletes a file or directory tree, refusing to remove the virtual
// root.
func (f *opsFS) RemoveAll(ctx context.Context, name string) error {
	u, fsPath, err := f.unified(name)
	if err != nil {
		return err
	}
	if fsPath == "/" {
		return davError("remove", fsPath, os.ErrInvalid, model.ErrNotSupported)
	}
	if err := f.engine.Delete(ctx, u, "webdav", f.sessionID); err != nil {
		return mapDAVError("remove", fsPath, err)
	}
	return nil
}

// Rename moves or renames an entry between mount-relative paths, refusing to
// move the virtual root.
func (f *opsFS) Rename(ctx context.Context, oldName, newName string) error {
	oldU, oldFSPath, err := f.unified(oldName)
	if err != nil {
		return err
	}
	newU, newFSPath, err := f.unified(newName)
	if err != nil {
		return err
	}
	if oldFSPath == "/" || newFSPath == "/" {
		return davError("rename", newFSPath, os.ErrInvalid, model.ErrNotSupported)
	}
	if err := f.engine.Move(ctx, oldU, newU, "webdav", f.sessionID); err != nil {
		return mapDAVError("rename", newFSPath, err)
	}
	return nil
}

type davFile struct {
	ctx      context.Context
	engine   *ops.Engine
	handleID string
	unified  string
	name     string
	isDir    bool
	write    bool
	flags    int
	offset   int64
	size     int64
	info     *davFileInfo

	mu       sync.Mutex
	closed   bool
	dirInit  bool
	dirIndex int
	dirList  []os.FileInfo
}

func (d *davFile) fileCtx() (context.Context, context.CancelFunc) {
	base := d.ctx
	if base == nil {
		base = context.Background()
	}
	return context.WithTimeout(context.WithoutCancel(base), 60*time.Second)
}

// Read reads up to len(p) bytes from the current offset through the underlying
// Engine handle, using a bounded timeout independent of the request context.
func (d *davFile) Read(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, os.ErrClosed
	}
	if d.isDir {
		return 0, davError("read", d.name, os.ErrInvalid, model.ErrNotFile)
	}
	if d.handleID == "" {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	ctx, cancel := d.fileCtx()
	defer cancel()
	data, err := d.engine.Read(ctx, d.handleID, d.offset, int64(len(p)))
	if err != nil {
		return 0, mapDAVError("read", d.name, err)
	}
	if len(data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, data)
	d.offset += int64(n)
	return n, nil
}

// Write writes p at the current offset (or end of file for O_APPEND handles)
// into the underlying staged Engine handle and updates cached size metadata.
func (d *davFile) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, os.ErrClosed
	}
	if d.isDir {
		return 0, davError("write", d.name, os.ErrInvalid, model.ErrNotFile)
	}
	if !d.write || d.handleID == "" {
		return 0, davError("write", d.name, os.ErrPermission, model.ErrPermission)
	}
	if d.flags&os.O_APPEND != 0 {
		d.offset = d.size
	}
	ctx, cancel := d.fileCtx()
	defer cancel()
	n, err := d.engine.Write(ctx, d.handleID, d.offset, p)
	if err != nil {
		return n, mapDAVError("write", d.name, err)
	}
	if n > 0 {
		d.offset += int64(n)
		if d.offset > d.size {
			d.size = d.offset
		}
		if d.info != nil {
			d.info.size = d.size
		}
	}
	return n, nil
}

// Seek moves the handle's read/write offset according to whence, rejecting
// negative resulting positions and directory handles.
func (d *davFile) Seek(offset int64, whence int) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, os.ErrClosed
	}
	if d.isDir {
		return 0, davError("seek", d.name, os.ErrInvalid, model.ErrNotFile)
	}
	var pos int64
	switch whence {
	case io.SeekStart:
		pos = offset
	case io.SeekCurrent:
		pos = d.offset + offset
	case io.SeekEnd:
		pos = d.size + offset
	default:
		return 0, os.ErrInvalid
	}
	if pos < 0 {
		return 0, os.ErrInvalid
	}
	d.offset = pos
	return pos, nil
}

// Close flushes and releases the Engine handle if this open owns one. It is
// idempotent, and uses a bounded background context so a completed WebDAV close
// is not lost while flushing staged edits.
func (d *davFile) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	id := d.handleID
	d.handleID = ""
	d.mu.Unlock()
	if id == "" {
		return nil
	}
	base := d.ctx
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(base), 2*time.Minute)
	defer cancel()
	if err := d.engine.CloseHandle(ctx, id); err != nil {
		return mapDAVError("close", d.name, err)
	}
	return nil
}

// Stat returns the handle's cached file info, reflecting writes made through
// this open.
func (d *davFile) Stat() (os.FileInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, os.ErrClosed
	}
	info := &davFileInfo{}
	if d.info != nil {
		*info = *d.info
	} else {
		info.name = d.name
		info.mode = 0o644
	}
	if !d.isDir {
		info.mode = 0o644
		info.size = d.size
	}
	return info, nil
}

// Readdir lists directory entries, lazily snapshotting the remote listing and
// supporting both count-limited and all-at-once reads.
func (d *davFile) Readdir(count int) ([]os.FileInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, os.ErrClosed
	}
	if !d.isDir {
		return nil, davError("readdir", d.name, os.ErrInvalid, model.ErrNotFile)
	}
	if !d.dirInit {
		base := d.ctx
		if base == nil {
			base = context.Background()
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(base), 60*time.Second)
		entries, err := d.engine.List(ctx, d.unified)
		cancel()
		if err != nil {
			return nil, mapDAVError("readdir", d.name, err)
		}
		d.dirList = make([]os.FileInfo, 0, len(entries))
		for _, rf := range entries {
			d.dirList = append(d.dirList, davInfoFromRemote(rf, ""))
		}
		d.dirInit = true
		d.dirIndex = 0
	}
	remaining := len(d.dirList) - d.dirIndex
	if count <= 0 {
		out := append([]os.FileInfo(nil), d.dirList[d.dirIndex:]...)
		d.dirIndex = len(d.dirList)
		return out, nil
	}
	if remaining <= 0 {
		return nil, io.EOF
	}
	n := count
	if n > remaining {
		n = remaining
	}
	out := append([]os.FileInfo(nil), d.dirList[d.dirIndex:d.dirIndex+n]...)
	d.dirIndex += n
	return out, nil
}
