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

// MountManager is the mount subsystem consumed by the daemon.
type MountManager interface {
	List() []model.MountRecord
	Mount(ctx context.Context, scope, mode, target string) (model.MountRecord, error)
	Unmount(ctx context.Context, idOrLocation string) error
	Shutdown(ctx context.Context) error
}

// Request is the envelope for every POST /api/v1/call request.
type Request struct {
	Method string `json:"method"`
	Args   any    `json:"args"`
}

// Response is the envelope returned by the daemon.
type Response struct {
	OK     bool      `json:"ok"`
	Result any       `json:"result,omitempty"`
	Error  *APIError `json:"error,omitempty"`
}

// APIError is a serializable error returned by the daemon.
type APIError struct {
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Locked  *LockedBrief `json:"locked,omitempty"`
}

// LockedBrief carries lease-holder details for lock conflicts.
type LockedBrief struct {
	Path    string `json:"path,omitempty"`
	Holder  string `json:"holder,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Surface string `json:"surface,omitempty"`
}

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

// APIErrorf creates a coded API error.
func APIErrorf(code, format string, args ...any) *APIError {
	return &APIError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Keep net/http imported in this file for the max body helper in server.go.
var _ = http.MethodPost
