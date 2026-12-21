// Package daemon implements the SkyFiles background daemon: a local-only HTTP
// JSON API, its client, and lifecycle helpers.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/fried0onion/SkyFiles/internal/model"
)

// MountManager is the mount subsystem consumed by the daemon. It is
// implemented by the in-process mount manager and can be replaced in tests.
type MountManager interface {
	// List returns live mount records.
	List() []model.MountRecord
	// Mount creates a mount for scope using mode and optional target.
	Mount(ctx context.Context, scope, mode, target string) (model.MountRecord, error)
	// Unmount stops the mount matching idOrLocation. Its saved
	// configuration (if any) is kept for a later remount.
	Unmount(ctx context.Context, idOrLocation string) error
	// Configs returns the saved mount configurations (one per scope).
	Configs() []model.MountConfig
	// StartConfig mounts the scope saved in the given mount configuration.
	StartConfig(ctx context.Context, configID string) (model.MountRecord, error)
	// DeleteConfig removes a saved mount configuration; it refuses while
	// that configuration is mounted.
	DeleteConfig(ctx context.Context, configID string) error
	// UpdateConfig changes a saved configuration; it refuses while mounted.
	UpdateConfig(ctx context.Context, configID, mode, target string) (model.MountConfig, error)
	// EnsureAccountMounted mounts an account unless already covered.
	EnsureAccountMounted(ctx context.Context, accountID string) error
	// Shutdown unmounts all mounts and prevents new ones.
	Shutdown(ctx context.Context) error
}

// Request is the envelope for every POST /api/v1/call request. The bearer
// token travels in the Authorization header, not in this body.
type Request struct {
	// Method is the daemon method name (for example "files.list").
	Method string `json:"method"`
	// Args is the JSON object with method-specific arguments; null maps to
	// empty arguments on the server.
	Args any `json:"args"`
}

// Response is the envelope returned by the daemon. Exactly one of Result or
// Error is meaningful depending on OK.
type Response struct {
	// OK reports whether the call succeeded.
	OK bool `json:"ok"`
	// Result holds the method result on success; omitted when nil.
	Result any `json:"result,omitempty"`
	// Error holds a coded error on failure; omitted on success.
	Error *APIError `json:"error,omitempty"`
}

// APIError is a serializable error returned by the daemon. Code is stable for
// frontend branching and Unwrap maps it back to model sentinel errors.
type APIError struct {
	// Code is the machine-readable error category (for example "not_found").
	Code string `json:"code"`
	// Message is the human-readable error text.
	Message string `json:"message"`
	// Locked carries lease-holder details for lock conflicts; nil otherwise.
	Locked *LockedBrief `json:"locked,omitempty"`
}

// LockedBrief carries lease-holder details for lock conflicts so clients can
// explain which surface/session is holding a path.
type LockedBrief struct {
	// Path is the unified VFS path that is leased.
	Path string `json:"path,omitempty"`
	// Holder is the human-readable owner label, falling back to the session ID.
	Holder string `json:"holder,omitempty"`
	// Mode is the conflicting lease mode ("read" or "write").
	Mode string `json:"mode,omitempty"`
	// Surface identifies the surface holding the lease.
	Surface string `json:"surface,omitempty"`
}

// Error returns the human-readable error message.
func (e *APIError) Error() string { return e.Message }

// Unwrap lets consumers use errors.Is(err, model.ErrX) on API errors.
func (e *APIError) Unwrap() error {
	switch e.Code {
	case "not_found":
		return model.ErrNotFound
	case "already_exists":
		return model.ErrAlreadyExists
	case "not_dir":
		return model.ErrNotDir
	case "not_file":
		return model.ErrNotFile
	case "dir_not_empty":
		return model.ErrDirNotEmpty
	case "permission":
		return model.ErrPermission
	case "not_supported":
		return model.ErrNotSupported
	case "locked":
		return model.ErrLocked
	case "insufficient_storage":
		return model.ErrInsufficientStorage
	case "conflict":
		return model.ErrConflict
	case "integrity":
		return model.ErrIntegrity
	case "invalid_path":
		return model.ErrInvalidPath
	case "auth":
		return model.ErrAuth
	case "unavailable":
		return model.ErrUnavailable
	}
	return nil
}

func codeForError(err error) string {
	var locked *model.LockedError
	if errors.As(err, &locked) {
		return "locked"
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	switch {
	case errors.Is(err, model.ErrNotFound):
		return "not_found"
	case errors.Is(err, model.ErrAlreadyExists):
		return "already_exists"
	case errors.Is(err, model.ErrNotDir):
		return "not_dir"
	case errors.Is(err, model.ErrNotFile):
		return "not_file"
	case errors.Is(err, model.ErrDirNotEmpty):
		return "dir_not_empty"
	case errors.Is(err, model.ErrPermission):
		return "permission"
	case errors.Is(err, model.ErrNotSupported):
		return "not_supported"
	case errors.Is(err, model.ErrLocked):
		return "locked"
	case errors.Is(err, model.ErrInsufficientStorage):
		return "insufficient_storage"
	case errors.Is(err, model.ErrConflict):
		return "conflict"
	case errors.Is(err, model.ErrIntegrity):
		return "integrity"
	case errors.Is(err, model.ErrInvalidPath):
		return "invalid_path"
	case errors.Is(err, model.ErrAuth):
		return "auth"
	case errors.Is(err, model.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "internal"
	}
}

func apiErrorFrom(err error) *APIError {
	if err == nil {
		return nil
	}
	out := &APIError{Code: codeForError(err), Message: err.Error()}
	var locked *model.LockedError
	if errors.As(err, &locked) {
		out.Locked = &LockedBrief{Path: locked.Path, Holder: locked.Holder, Mode: locked.Mode, Surface: locked.Surface}
	}
	return out
}

// APIErrorf creates a coded API error. Codes that match a model sentinel in
// Unwrap remain usable with errors.Is on the client side.
func APIErrorf(code, format string, args ...any) *APIError {
	return &APIError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Keep net/http imported in this file for the max body helper in server.go.
var _ = http.MethodPost
