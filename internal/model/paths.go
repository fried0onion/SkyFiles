package model

import (
	"path"
	"strings"
)

// NormalizePath cleans a remote or unified POSIX-style path into an absolute
// path. It removes "." and resolves ".." without ever going above "/".
func NormalizePath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	clean := path.Clean(p)
	if clean == "." || clean == "" {
		return "/"
	}
	if strings.HasPrefix(clean, "//") {
		clean = "/" + strings.TrimLeft(clean, "/")
	}
	return clean
}

// HasDotDot reports whether any path segment is "..".
func HasDotDot(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// ParentPath returns the parent remote path ("/" for top-level entries).
func ParentPath(p string) string {
	p = NormalizePath(p)
	if p == "/" {
		return "/"
	}
	parent := path.Dir(p)
	if parent == "." {
		return "/"
	}
	return parent
}

// BaseName returns the final path segment ("" for root).
func BaseName(p string) string {
	p = NormalizePath(p)
	if p == "/" {
		return ""
	}
	return path.Base(p)
}

// JoinRemote joins a remote path and a single child name.
func JoinRemote(base, name string) string {
	base = NormalizePath(base)
	if base == "/" {
		return NormalizePath("/" + name)
	}
	return NormalizePath(base + "/" + name)
}

// ValidateName rejects names that cannot be represented safely in a remote
// path or on Windows/macOS/Linux filesystems.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return ErrInvalidPath
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return ErrInvalidPath
	}
	return nil
}
