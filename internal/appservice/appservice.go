// Package appservice is the thin bridge between the Wails webview and the
// SkyFiles daemon. The frontend only ever calls Service.Call(method, argsJSON);
// the service forwards JSON-RPC-style calls to the local daemon over HTTP and
// attaches platform appearance information.
package appservice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/daemon"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
	"github.com/fried0onion/SkyFiles/internal/uninstall"
)

// Service is bound to Wails as a service. Every exported method becomes a
// frontend binding; Call is the single dispatch entry point. It owns an
// ephemeral UI session ID, lazily connects to (or starts) the local daemon,
// and can be configured with a Quit callback by the host application.
type Service struct {
	layout    paths.Layout
	sessionID string

	mu     sync.Mutex
	client *daemon.Client

	// Quit is set by the Wails host so the UI can request a clean app exit.
	// It is a field (not a bound method) so the bridge only exposes Call.
	Quit func()
}

// New creates the app service for the given data root layout with a fresh
// random UI session ID used to identify leases and media requests.
func New(layout paths.Layout) *Service {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return &Service{layout: layout, sessionID: "ui-" + hex.EncodeToString(b[:])}
}

// SessionID returns the ephemeral UI lease session id.
func (s *Service) SessionID() string { return s.sessionID }

// DataRoot returns the resolved data root.
func (s *Service) DataRoot() string { return s.layout.Root }

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *apiError       `json:"error,omitempty"`
}

type apiError struct {
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Locked  *daemon.LockedBrief `json:"locked,omitempty"`
}

func fail(code, message string) string {
	raw, _ := json.Marshal(envelope{OK: false, Error: &apiError{Code: code, Message: message}})
	return string(raw)
}

func failErr(err error) string {
	code := "internal"
	var ae *daemon.APIError
	if errors.As(err, &ae) {
		code = ae.Code
	} else {
		switch {
		case errors.Is(err, model.ErrUnavailable):
			code = "unavailable"
		case errors.Is(err, model.ErrNotFound):
			code = "not_found"
		case errors.Is(err, model.ErrNotSupported):
			code = "not_supported"
		case errors.Is(err, model.ErrLocked):
			code = "locked"
		case errors.Is(err, model.ErrInvalidPath):
			code = "invalid_path"
		case errors.Is(err, context.DeadlineExceeded):
			code = "timeout"
		case errors.Is(err, context.Canceled):
			code = "canceled"
		}
	}
	e := &apiError{Code: code, Message: err.Error()}
	if errors.As(err, &ae) {
		e.Locked = ae.Locked
	}
	raw, _ := json.Marshal(envelope{OK: false, Error: e})
	return string(raw)
}

func okResult(result any) string {
	var raw json.RawMessage
	if result == nil {
		raw = json.RawMessage("null")
	} else {
		b, err := json.Marshal(result)
		if err != nil {
			return fail("internal", err.Error())
		}
		raw = b
	}
	out, _ := json.Marshal(envelope{OK: true, Result: raw})
	return string(out)
}

func (s *Service) ensureClient() (*daemon.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		// Verify the daemon is still alive; if not, start a fresh one.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		var status any
		err := s.client.Call(ctx, "daemon.status", nil, &status)
		cancel()
		if err == nil {
			return s.client, nil
		}
		s.client = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, _, err := daemon.EnsureRunning(ctx, s.layout, "")
	if err != nil {
		return nil, err
	}
	s.client = client
	return client, nil
}

// PlatformInfo describes the OS and visual material for the frontend, mapping
// the build OS to its skin and backdrop material.
func PlatformInfo() model.PlatformInfo {
	switch runtime.GOOS {
	case "darwin":
		return model.PlatformInfo{OS: "macOS", Skin: "macos", Material: "liquid-glass"}
	case "windows":
		return model.PlatformInfo{OS: "Windows", Skin: "windows", Material: "mica"}
	default:
		return model.PlatformInfo{OS: "Linux", Skin: "linux", Material: "fluent"}
	}
}

func (s *Service) appInfo() map[string]any {
	return map[string]any{
		"version":   model.AppVersion,
		"name":      model.AppName,
		"dataRoot":  s.layout.Root,
		"sessionId": s.sessionID,
		"platform":  PlatformInfo(),
	}
}

// Call is the single Wails-bound method. It accepts a method name and a JSON
// object of arguments, and always returns a JSON envelope:
//
//	{"ok":true,"result":...} or {"ok":false,"error":{"code":"...","message":"..."}}
//
// App lifecycle and uninstall methods (app.*, uninstall.*) are handled
// in-process; bootstrap and all other methods are forwarded to the local
// daemon through a lazily started client, attaching the UI platform and
// session ID where appropriate. Invalid JSON returns an invalid_request
// envelope rather than an error.
func (s *Service) Call(method string, argsJSON string) string {
	if !debuglog.Enabled() {
		return s.call(method, argsJSON)
	}
	started := time.Now()
	out := s.call(method, argsJSON)
	var env struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error,omitempty"`
	}
	if err := json.Unmarshal([]byte(out), &env); err == nil && !env.OK && env.Error != nil {
		debuglog.Warnf("appservice", "call method=%s durationMs=%d code=%s", method, time.Since(started).Milliseconds(), env.Error.Code)
	} else {
		debuglog.Logf("appservice", "call method=%s durationMs=%d ok=%t", method, time.Since(started).Milliseconds(), env.OK)
	}
	return out
}

func (s *Service) call(method string, argsJSON string) string {
	args := bytes.TrimSpace([]byte(argsJSON))
	if len(args) == 0 {
		args = []byte("{}")
	}
	if !json.Valid(args) {
		return fail("invalid_request", "arguments are not valid JSON")
	}

	switch method {
	case "app.info":
		return okResult(s.appInfo())
	case "app.quit":
		if s.Quit != nil {
			go s.Quit()
		}
		return okResult(map[string]any{"quitting": true})
	case "app.restartDaemon":
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.mu.Lock()
		s.client = nil
		s.mu.Unlock()
		if err := daemon.Stop(ctx, s.layout); err != nil {
			return failErr(err)
		}
		if _, err := s.ensureClient(); err != nil {
			return failErr(err)
		}
		return okResult(map[string]any{"restarted": true})
	case "app.diagnostics":
		info := s.appInfo()
		info["logs"] = s.layout.Logs
		info["runtime"] = s.layout.Runtime
		return okResult(info)
	case "uninstall.plan":
		var a struct {
			Mode uninstall.Mode `json:"mode"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return fail("invalid_request", err.Error())
		}
		if a.Mode == "" {
			a.Mode = uninstall.ModeEverything
		}
		plan, err := uninstall.BuildPlan(s.layout, a.Mode)
		if err != nil {
			return failErr(err)
		}
		return okResult(plan)
	case "uninstall.execute":
		var a struct {
			Mode  uninstall.Mode `json:"mode"`
			Force bool           `json:"force"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return fail("invalid_request", err.Error())
		}
		if a.Mode == "" {
			a.Mode = uninstall.ModeEverything
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := uninstall.Execute(ctx, s.layout, a.Mode, a.Force)
		s.mu.Lock()
		s.client = nil
		s.mu.Unlock()
		if err != nil {
			var dirty *uninstall.DirtyStagingError
			if errors.As(err, &dirty) {
				raw, _ := json.Marshal(map[string]any{
					"ok": false,
					"error": &apiError{
						Code:    "dirty_staging",
						Message: dirty.Error(),
					},
					"staging": dirty.Files,
				})
				return string(raw)
			}
			return failErr(err)
		}
		return okResult(res)
	}

	client, err := s.ensureClient()
	if err != nil {
		return fail("daemon_unavailable", "SkyFiles Engine is not running: "+err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if method == "bootstrap" {
		var result map[string]any
		if err := client.Call(ctx, method, json.RawMessage(args), &result); err != nil {
			return failErr(err)
		}
		if result == nil {
			result = map[string]any{}
		}
		result["platform"] = PlatformInfo()
		result["sessionId"] = s.sessionID
		return okResult(result)
	}

	var result json.RawMessage
	if err := client.Call(ctx, method, json.RawMessage(args), &result); err != nil {
		return failErr(err)
	}
	if len(result) == 0 {
		result = json.RawMessage("null")
	}
	out, err := json.Marshal(envelope{OK: true, Result: result})
	if err != nil {
		return fail("internal", err.Error())
	}
	return string(out)
}

// Diagnostics returns a human-readable description of paths and versions.
func (s *Service) Diagnostics() string {
	return fmt.Sprintf("SkyFiles %s dataRoot=%s session=%s", model.AppVersion, s.layout.Root, s.sessionID)
}
