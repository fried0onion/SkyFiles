package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/paths"
)

// Client talks to a running skyfilesd daemon over its loopback HTTP JSON API,
// authenticating each call with the per-run bearer token from DaemonInfo.
type Client struct {
	baseURL string
	token   string
	hc      *http.Client
	info    model.DaemonInfo
}

// NewClient creates a client for an existing daemon connection using info's
// loopback URL and bearer token. The HTTP timeout is intentionally zero so
// long-running calls can be bounded by each call's context instead.
func NewClient(info model.DaemonInfo) *Client {
	return &Client{
		baseURL: info.URL,
		token:   info.Token,
		info:    info,
		hc:      &http.Client{Timeout: 0},
	}
}

// Info returns the connection info the client was created with.
func (c *Client) Info() model.DaemonInfo { return c.info }

// Discover reads runtime/daemon.json from layout and verifies via GET /health
// that the daemon is alive. Missing, malformed or unresponsive discovery data
// returns an error wrapping model.ErrUnavailable.
func Discover(layout paths.Layout) (*Client, model.DaemonInfo, error) {
	infoPath := filepath.Join(layout.Runtime, "daemon.json")
	raw, err := os.ReadFile(infoPath)
	if err != nil {
		return nil, model.DaemonInfo{}, fmt.Errorf("%w: daemon is not running", model.ErrUnavailable)
	}
	var info model.DaemonInfo
	if err := json.Unmarshal(raw, &info); err != nil || info.URL == "" || info.Token == "" {
		return nil, model.DaemonInfo{}, fmt.Errorf("%w: daemon info is invalid", model.ErrUnavailable)
	}
	hc := &http.Client{Timeout: 2 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, info.URL+"/health", nil)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, model.DaemonInfo{}, fmt.Errorf("%w: daemon is not responding", model.ErrUnavailable)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, model.DaemonInfo{}, fmt.Errorf("%w: daemon health check failed", model.ErrUnavailable)
	}
	return NewClient(info), info, nil
}

// Call invokes one daemon method. If out is non-nil the JSON result is decoded
// into it. API errors are returned as *APIError (usable with errors.Is).
func (c *Client) Call(ctx context.Context, method string, args any, out any) error {
	if args == nil {
		args = map[string]any{}
	}
	body, err := json.Marshal(Request{Method: method, Args: args})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/call", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", model.ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return err
	}
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *APIError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		if resp.StatusCode == http.StatusUnauthorized {
			return APIErrorf("auth", "daemon rejected the session token")
		}
		return APIErrorf("invalid_response", "daemon returned an invalid response (HTTP %d)", resp.StatusCode)
	}
	if !env.OK {
		if env.Error != nil {
			return env.Error
		}
		return APIErrorf("internal", "daemon request failed (HTTP %d)", resp.StatusCode)
	}
	if out != nil && len(env.Result) > 0 && string(env.Result) != "null" {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("decode daemon result: %w", err)
		}
	}
	return nil
}

// CallSimple is a convenience helper for calls with no result payload.
func (c *Client) CallSimple(ctx context.Context, method string, args any) error {
	return c.Call(ctx, method, args, nil)
}

// EnsureRunning returns a client for the running daemon, starting skyfilesd
// in the background if necessary. bin may be empty to auto-discover the
// skyfilesd executable (SKYFILES_DAEMON_BIN, sibling of the current binary, or
// PATH).
func EnsureRunning(ctx context.Context, layout paths.Layout, bin string) (*Client, model.DaemonInfo, error) {
	if client, info, err := Discover(layout); err == nil {
		return client, info, nil
	}
	// Remove a stale discovery file so a fresh daemon can write a new one.
	_ = os.Remove(filepath.Join(layout.Runtime, "daemon.json"))
	if err := paths.Ensure(layout); err != nil {
		return nil, model.DaemonInfo{}, err
	}
	if bin == "" {
		bin = findDaemonBinary()
	}
	if bin == "" {
		return nil, model.DaemonInfo{}, fmt.Errorf("%w: skyfilesd executable not found (set SKYFILES_DAEMON_BIN or place skyfilesd next to the app)", model.ErrUnavailable)
	}
	logPath := filepath.Join(layout.Logs, "daemon.log")
	// Keep the auto-spawned daemon's stderr log bounded too: rotate daemon.log
	// at 1 MiB and keep one backup (2 MiB total), which together with the
	// debug.log pair leaves the whole logs directory near 10 MiB even when
	// verbose debug logging is on.
	rotateDaemonLog(logPath, 1<<20)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, model.DaemonInfo{}, fmt.Errorf("open daemon log: %w", err)
	}
	cmd := exec.Command(bin, "serve")
	env := paths.ChildEnv(layout)
	// Detailed daemon logs already go to <root>/logs/debug.log; silence the
	// stderr mirror in this child so the same lines are not duplicated into
	// daemon.log. A manually started `skyfilesd serve` still mirrors to its
	// terminal unless SKYFILES_DEBUG_STDERR=0 is set by the user.
	filtered := env[:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "SKYFILES_DEBUG_STDERR=") {
			filtered = append(filtered, kv)
		}
	}
	cmd.Env = append(filtered, "SKYFILES_DEBUG_STDERR=0")
	cmd.Dir = layout.Root
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = detachedProcAttr()
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, model.DaemonInfo{}, fmt.Errorf("start skyfilesd: %w", err)
	}
	// The child keeps its own inherited handle; the parent can close its copy.
	_ = logFile.Close()
	proc := cmd.Process
	_ = proc.Release()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, model.DaemonInfo{}, ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
		if client, info, err := Discover(layout); err == nil {
			return client, info, nil
		}
	}
	return nil, model.DaemonInfo{}, fmt.Errorf("%w: daemon did not become ready in time (see %s)", model.ErrUnavailable, logPath)
}

// rotateDaemonLog bounds the auto-spawned daemon's stderr log. If path is at
// least maxBytes it is moved to path+".1" (replacing an older backup) before
// the next launch appends a fresh file. Failures are ignored: logging must
// never prevent the daemon from starting.
func rotateDaemonLog(logPath string, maxBytes int64) {
	if st, err := os.Stat(logPath); err == nil && st.Size() >= maxBytes {
		_ = os.Remove(logPath + ".1")
		_ = os.Rename(logPath, logPath+".1")
	}
}

func findDaemonBinary() string {
	if v := os.Getenv("SKYFILES_DAEMON_BIN"); v != "" {
		return v
	}
	exe := "skyfilesd"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if self, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(self), exe)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return ""
}

// Stop asks the daemon to shut down and waits until it stops responding
// *and the process has exited*. Waiting only for discovery to disappear
// races the child's final writes (atomic config/activity saves) and its
// exit, which on Windows also leaves daemon.log locked. It is a no-op when
// no daemon is running.
func Stop(ctx context.Context, layout paths.Layout) error {
	client, info, err := Discover(layout)
	if err != nil {
		if errors.Is(err, model.ErrUnavailable) {
			return nil
		}
		return err
	}
	if err := client.CallSimple(ctx, "daemon.shutdown", nil); err != nil {
		var ae *APIError
		if !errors.As(err, &ae) && !errors.Is(err, model.ErrUnavailable) {
			return err
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, err := Discover(layout); err != nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	if time.Now().After(deadline) {
		return fmt.Errorf("daemon did not stop in time")
	}
	// Discovery is gone; now wait for the process itself to exit so no
	// final writes race the caller (e.g. TempDir cleanup in tests, or
	// uninstall's RemoveAll of the data root). Skip when the server runs
	// in this process (its Stop is synchronous and discovery loss already
	// proves completion).
	for info.PID != os.Getpid() && processAlive(info.PID) {
		if time.Now().After(deadline) {
			return fmt.Errorf("daemon process %d did not exit in time", info.PID)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}
