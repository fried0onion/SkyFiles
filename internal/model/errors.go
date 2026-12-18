package model

import (
	"errors"
	"fmt"
)

// Sentinel errors understood across provider, cache, operations, daemon and UI
// boundaries. Use errors.Is when checking them.
var (
	ErrNotFound            = errors.New("not found")
	ErrAlreadyExists       = errors.New("already exists")
	ErrNotDir              = errors.New("not a directory")
	ErrNotFile             = errors.New("not a file")
	ErrDirNotEmpty         = errors.New("directory not empty")
	ErrPermission          = errors.New("permission denied")
	ErrNotSupported        = errors.New("not supported")
	ErrLocked              = errors.New("file is locked")
	ErrInsufficientStorage = errors.New("insufficient local storage")
	ErrConflict            = errors.New("version conflict")
	ErrIntegrity           = errors.New("integrity check failed")
	ErrInvalidPath         = errors.New("invalid path")
	ErrAuth                = errors.New("authentication failed")
	ErrUnavailable         = errors.New("unavailable")
)

// LockedError carries information about who holds a conflicting lease.
type LockedError struct {
	// Path is the unified VFS path that is currently locked.
	Path string
	// Holder identifies the lock owner (for example a process or session).
	Holder string
	// Mode is the conflicting lease mode ("read" or "write").
	Mode string
	// Surface identifies the UI/client surface (for example a mounted drive
	// or in-app editor) that holds the lease.
	Surface string
	// Message optionally overrides the formatted error text.
	Message string
}

// Error implements the error interface, describing the holder and surface
// when available, or falling back to a generic message.
func (e *LockedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	who := e.Holder
	if e.Surface != "" {
		if who != "" {
			who = e.Surface + " (" + who + ")"
		} else {
			who = e.Surface
		}
	}
	if who == "" {
		who = "another app"
	}
	return fmt.Sprintf("file is open in %s: %s", who, e.Path)
}

// Unwrap returns ErrLocked so errors.Is(err, ErrLocked) matches.
func (e *LockedError) Unwrap() error { return ErrLocked }

// PathError wraps an error with the path it relates to.
type PathError struct {
	// Op is the operation that failed (for example "open provider").
	Op string
	// Path is the unified or provider-relative path involved in the failure.
	Path string
	// Err is the underlying cause.
	Err error
}

// Error implements the error interface.
func (e *PathError) Error() string { return fmt.Sprintf("%s %s: %v", e.Op, e.Path, e.Err) }

// Unwrap returns the underlying error so errors.Is and errors.As can inspect it.
func (e *PathError) Unwrap() error { return e.Err }

// KindFor classifies a file for icon selection and preview decisions.
func KindFor(name, mimeType string, isDir bool) string {
	if isDir {
		return "folder"
	}
	ext := ""
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '.' {
			ext = lowerASCII(name[i+1:])
			break
		}
		if name[i] == '/' || name[i] == '\\' {
			break
		}
	}
	isMime := func(prefix string) bool {
		return len(mimeType) >= len(prefix) && lowerASCII(mimeType[:len(prefix)]) == prefix
	}
	switch ext {
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "heic", "heif", "tiff", "tif", "avif", "ico":
		return "image"
	case "mp4", "mkv", "mov", "avi", "webm", "m4v", "wmv", "flv", "mpg", "mpeg":
		return "video"
	case "mp3", "wav", "flac", "aac", "ogg", "m4a", "opus", "wma":
		return "audio"
	case "zip", "rar", "7z", "tar", "gz", "bz2", "xz", "dmg", "iso":
		return "archive"
	case "pdf":
		return "pdf"
	case "py", "js", "ts", "tsx", "jsx", "json", "yaml", "yml", "toml", "rs", "go", "java", "c", "cpp", "h", "css", "html", "xml", "sh", "sql", "md":
		return "code"
	case "txt", "log", "csv", "ini", "cfg", "conf":
		return "text"
	}
	if isMime("image/") {
		return "image"
	}
	if isMime("video/") {
		return "video"
	}
	if isMime("audio/") {
		return "audio"
	}
	if isMime("text/") {
		return "text"
	}
	return "file"
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
