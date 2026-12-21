package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/config"
	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/media"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/oauth"
	"github.com/fried0onion/SkyFiles/internal/ops"
	"github.com/fried0onion/SkyFiles/internal/paths"
	"github.com/fried0onion/SkyFiles/internal/providers"
	"github.com/fried0onion/SkyFiles/internal/providers/cloud"
)

const (
	maxBodyBytes   = 256 << 20
	maxDownload    = 256 << 20
	maxReadLength  = 64 << 20
	defaultUID     = "ui-default"
	mediaIdleTTL   = 3 * time.Minute
	mediaMaxLife   = 4 * time.Hour
	mediaTokenSize = 32
)

// Server is the daemon HTTP server. It listens only on 127.0.0.1 and requires
// a per-run bearer token for every API call. Media and transcode requests use
// short-lived opaque tokens bound to a file path instead of exposing the API
// bearer token to media elements, and all requests reject non-loopback Host
// headers to block DNS-rebinding attacks.
type Server struct {
	engine *ops.Engine
	mounts MountManager
	layout paths.Layout

	token     string
	info      model.DaemonInfo
	startedAt time.Time

	mu       sync.Mutex
	listener net.Listener
	httpSrv  *http.Server
	stopped  bool
	done     chan struct{}
	doneOnce sync.Once

	mediaMu     sync.Mutex
	mediaTokens map[string]*mediaSession

	oauthMu    sync.Mutex
	oauthFlows map[string]*oauthFlow
}

type oauthFlow struct {
	ID           string
	Provider     string
	Name         string
	Alias        string
	AccountType  string
	ClientID     string
	ClientSecret string
	flow         *oauth.Flow
	createdAt    time.Time

	mu       sync.Mutex
	finished bool
	account  *model.Account
	err      error
	consumed bool
}

type mediaSession struct {
	Path       string
	SessionID  string
	Surface    string
	CreatedAt  time.Time
	LastAccess time.Time
	IdleUntil  time.Time
	ExpiresAt  time.Time
}

// NewServer creates a daemon server around an initialized engine and optional
// mount manager. Call Start to bind the listener and generate the per-run
// bearer token.
func NewServer(engine *ops.Engine, mounts MountManager, layout paths.Layout) *Server {
	return &Server{
		engine:      engine,
		mounts:      mounts,
		layout:      layout,
		mediaTokens: map[string]*mediaSession{},
		oauthFlows:  map[string]*oauthFlow{},
		done:        make(chan struct{}),
	}
}

// Info returns the daemon connection info. Only valid after Start.
func (s *Server) Info() model.DaemonInfo { return s.info }

// Done returns a channel closed when Stop completes (including via the
// daemon.shutdown RPC). Process hosts (skyfilesd serve) select on it so a
// remote shutdown also exits the process instead of leaving a stopped,
// unreachable daemon holding its log file and mounts.
func (s *Server) Done() <-chan struct{} { return s.done }

func (s *Server) closeDone() { s.doneOnce.Do(func() { close(s.done) }) }

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Start binds an ephemeral loopback listener on 127.0.0.1:0, generates a fresh
// bearer token, writes daemon.json (mode 0600) under layout.Runtime for
// discovery, and begins serving in the background. The media token janitor is
// also started. Stop removes the discovery file.
func (s *Server) Start() (model.DaemonInfo, error) {
	if err := paths.Ensure(s.layout); err != nil {
		return model.DaemonInfo{}, err
	}
	// Best-effort debug logging: Init failures fall back to stderr only and
	// must never prevent the daemon from starting.
	_ = debuglog.Init(s.layout)
	debuglog.Infof("daemon", "server starting dataRoot=%s debug=%t", s.layout.Root, debuglog.Enabled())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		debuglog.Warnf("daemon", "server listen failed err=%v", err)
		return model.DaemonInfo{}, fmt.Errorf("listen: %w", err)
	}
	tok, err := randomHex(32)
	if err != nil {
		_ = ln.Close()
		return model.DaemonInfo{}, err
	}
	now := time.Now().UTC()
	info := model.DaemonInfo{
		URL:       "http://" + ln.Addr().String(),
		Token:     tok,
		PID:       os.Getpid(),
		StartedAt: now,
		Version:   model.AppVersion,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/api/v1/call", s.handleCall)
	mux.HandleFunc("/media/", s.handleMedia)
	mux.HandleFunc("/transcode/", s.handleTranscode)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	s.mu.Lock()
	s.token = tok
	s.info = info
	s.startedAt = now
	s.listener = ln
	s.httpSrv = srv
	s.mu.Unlock()

	infoPath := filepath.Join(s.layout.Runtime, "daemon.json")
	raw, _ := json.MarshalIndent(info, "", "  ")
	if err := paths.WriteFileAtomic(s.layout, infoPath, raw, 0o600); err != nil {
		_ = ln.Close()
		return model.DaemonInfo{}, fmt.Errorf("write daemon info: %w", err)
	}
	debuglog.Infof("daemon", "server started url=%s pid=%d version=%s", info.URL, info.PID, info.Version)
	go func() {
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "skyfilesd: server stopped: %v\n", err)
		}
	}()
	go s.mediaJanitor()
	return info, nil
}

// Stop shuts down mounts, the HTTP server and the engine, then removes the
// runtime discovery file if it still refers to this process and token. Engine
// Close flushes dirty handles and keeps failed staging for recovery. Stop is
// idempotent and joins all shutdown errors.
func (s *Server) Stop(ctx context.Context) error {
	defer s.closeDone()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil
	}
	s.stopped = true
	debuglog.Infof("daemon", "server stopping")
	srv := s.httpSrv
	ln := s.listener
	tok := s.token
	s.mu.Unlock()

	var errs []error
	if s.mounts != nil {
		if err := s.mounts.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("unmount: %w", err))
		}
	}
	if srv != nil {
		if err := srv.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if ln != nil {
		_ = ln.Close()
	}
	if s.engine != nil {
		if err := s.engine.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	// Remove daemon.json only if it still describes this process/run.
	infoPath := filepath.Join(s.layout.Runtime, "daemon.json")
	if raw, err := os.ReadFile(infoPath); err == nil {
		var info model.DaemonInfo
		if json.Unmarshal(raw, &info) == nil && info.PID == os.Getpid() && (tok == "" || info.Token == tok) {
			_ = os.Remove(infoPath)
		}
	}
	joined := errors.Join(errs...)
	if joined != nil {
		debuglog.Warnf("daemon", "server stopped with errors=%v", joined)
	} else {
		debuglog.Infof("daemon", "server stopped")
	}
	_ = debuglog.Close()
	return joined
}

// handleHealth serves the unauthenticated GET /health liveness probe. It
// accepts only loopback Host headers and returns basic process metadata with
// no account or credential data.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	// Unauthenticated liveness endpoint exposing no account data.
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host != "127.0.0.1" && host != "localhost" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "app": "SkyFiles", "version": model.AppVersion, "pid": os.Getpid()})
}

// validLoopbackHost reports whether hostport names 127.0.0.1 or localhost,
// rejecting Host-header DNS-rebinding attempts against media endpoints.
func validLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return host == "127.0.0.1" || host == "localhost"
}

// handleCall serves POST /api/v1/call. It enforces POST, a loopback Host
// header, a bearer-token check and a maximum body size before decoding the
// Request envelope and dispatching it to a handler. Errors are returned as JSON
// Response envelopes with a coded APIError.
func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(Response{OK: false, Error: APIErrorf("method", "POST required")})
		return
	}
	if !validLoopbackHost(r.Host) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(Response{OK: false, Error: APIErrorf("forbidden", "invalid host")})
		return
	}
	s.mu.Lock()
	tok := s.token
	s.mu.Unlock()
	auth := r.Header.Get("Authorization")
	wantAuth := "Bearer " + tok
	if tok == "" || subtle.ConstantTimeCompare([]byte(auth), []byte(wantAuth)) != 1 {
		debuglog.Warnf("daemon", "auth failure remote=%s", r.RemoteAddr)
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(Response{OK: false, Error: APIErrorf("auth", "unauthorized")})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var req struct {
		Method string          `json:"method"`
		Args   json.RawMessage `json:"args"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
		_ = json.NewEncoder(w).Encode(Response{OK: false, Error: APIErrorf("invalid_request", "invalid request: %v", err)})
		return
	}
	callStarted := time.Now()
	result, err := s.dispatch(r.Context(), req.Method, req.Args)
	durationMs := time.Since(callStarted).Milliseconds()
	if err != nil {
		apiErr := apiErrorFrom(err)
		debuglog.Warnf("daemon", "call method=%s durationMs=%d code=%s", req.Method, durationMs, apiErr.Code)
		_ = json.NewEncoder(w).Encode(Response{OK: false, Error: apiErr})
		return
	}
	debuglog.Logf("daemon", "call method=%s durationMs=%d ok=true", req.Method, durationMs)
	_ = json.NewEncoder(w).Encode(Response{OK: true, Result: result})
}

// decodeArgs unmarshals optional method arguments into dst; empty or null
// input leaves dst at its zero value, while malformed JSON returns an
// invalid_request APIError.
func decodeArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return APIErrorf("invalid_request", "invalid arguments: %v", err)
	}
	return nil
}

// dispatch routes one daemon method. Every handler returns JSON-serializable values.
func (s *Server) dispatch(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "daemon.status":
		return map[string]any{"version": model.AppVersion, "pid": os.Getpid(), "startedAt": s.startedAt, "dataRoot": s.layout.Root}, nil
	case "daemon.shutdown":
		go func() {
			time.Sleep(150 * time.Millisecond)
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = s.Stop(c)
		}()
		return map[string]any{"stopping": true}, nil
	case "bootstrap":
		return s.bootstrap(ctx)
	case "providers.list":
		return providers.Specs(), nil
	case "accounts.list":
		return s.engine.Store().Accounts(), nil
	case "locks.list":
		return s.engine.Locks().List(), nil
	case "transfers.list":
		var a struct {
			Limit int `json:"limit"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Limit <= 0 {
			a.Limit = 200
		}
		records := s.engine.Activity().List(a.Limit)
		for i := range records {
			if records[i].Status == "failed" || records[i].Status == "canceled" {
				records[i].Resumable = s.engine.TransferResumable(records[i])
			}
		}
		return records, nil
	case "transfers.summary":
		return s.engine.Activity().Summary(), nil
	case "transfers.clearHistory":
		return map[string]any{"ok": true}, s.engine.Activity().ClearHistory()
	case "transfers.pause":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.PauseTransfer(a.ID)
	case "transfers.resume":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.ResumeTransfer(a.ID)
	case "transfers.cancel":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.CancelTransfer(a.ID)
	case "transfers.retry":
		var a struct {
			ID      string `json:"id"`
			Restart bool   `json:"restart"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.RetryTransfer(a.ID, a.Restart)
	case "accounts.add":
		return s.accountsAdd(ctx, raw)
	case "accounts.remove":
		return s.accountsRemove(ctx, raw)
	case "oauth.start":
		return s.oauthStart(raw)
	case "oauth.poll":
		return s.oauthPoll(raw)
	case "oauth.cancel":
		return s.oauthCancel(raw)
	case "files.list":
		var a struct {
			Path string `json:"path"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Path == "" {
			a.Path = "/"
		}
		return s.engine.List(ctx, a.Path)
	case "files.stat":
		var a struct {
			Path string `json:"path"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return s.engine.Stat(ctx, a.Path)
	case "files.search":
		var a struct {
			Path  string `json:"path"`
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Path == "" {
			a.Path = "/"
		}
		return s.engine.Search(ctx, a.Path, a.Query, a.Limit)
	case "files.thumbnail":
		return s.filesThumbnail(ctx, raw)
	case "files.read":
		return s.filesRead(ctx, raw)
	case "files.download":
		return s.filesDownload(ctx, raw)
	case "files.open":
		var a struct {
			AccountID string `json:"accountId"`
			Path      string `json:"path"`
			Mode      string `json:"mode"`
			App       string `json:"app"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		res, err := s.engine.OpenFile(ctx, a.AccountID, a.Path, a.Mode, a.App)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "message": res.Message, "localPath": res.LocalPath}, nil
	case "files.openWithApps":
		var a struct {
			Path string `json:"path"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return s.engine.OpenWithApps(a.Path), nil
	case "files.upload":
		return s.filesUpload(ctx, raw)
	case "files.mkdir":
		var a struct {
			Path      string `json:"path"`
			SessionID string `json:"sessionId"`
			Surface   string `json:"surface"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.Mkdir(ctx, a.Path, surfaceOr(a.Surface), sessionOr(a.SessionID))
	case "files.delete":
		var a struct {
			Path      string `json:"path"`
			SessionID string `json:"sessionId"`
			Surface   string `json:"surface"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.Delete(ctx, a.Path, surfaceOr(a.Surface), sessionOr(a.SessionID))
	case "files.move", "files.copy":
		var a struct {
			Src       string `json:"src"`
			Dst       string `json:"dst"`
			SessionID string `json:"sessionId"`
			Surface   string `json:"surface"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		var err error
		if method == "files.move" {
			err = s.engine.Move(ctx, a.Src, a.Dst, surfaceOr(a.Surface), sessionOr(a.SessionID))
		} else {
			err = s.engine.Copy(ctx, a.Src, a.Dst, surfaceOr(a.Surface), sessionOr(a.SessionID))
		}
		return map[string]any{"ok": true}, err
	case "files.pin", "files.unpin":
		var a struct {
			Path      string `json:"path"`
			SessionID string `json:"sessionId"`
			Surface   string `json:"surface"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		var err error
		if method == "files.pin" {
			err = s.engine.Pin(ctx, a.Path, surfaceOr(a.Surface), sessionOr(a.SessionID))
		} else {
			err = s.engine.Unpin(ctx, a.Path)
		}
		return map[string]any{"ok": true}, err
	case "uploads.create":
		return s.uploadsCreate(ctx, raw)
	case "uploads.append":
		return s.uploadsAppend(raw)
	case "uploads.finish":
		return s.uploadsFinish(ctx, raw)
	case "uploads.abort":
		return s.uploadsAbort(raw)
	case "uploads.list":
		return s.engine.UploadSessions(), nil
	case "uploads.uploadLocal":
		return s.uploadsUploadLocal(ctx, raw)
	case "transfers.download":
		return s.transfersDownload(ctx, raw)
	case "handles.open":
		return s.handlesOpen(ctx, raw)
	case "handles.read":
		return s.handlesRead(ctx, raw)
	case "handles.write":
		return s.handlesWrite(ctx, raw)
	case "handles.truncate":
		var a struct {
			ID   string `json:"id"`
			Size int64  `json:"size"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.Truncate(ctx, a.ID, a.Size)
	case "handles.flush":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.Flush(ctx, a.ID)
	case "handles.close":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.CloseHandle(ctx, a.ID)
	case "handles.abort":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.AbortHandle(a.ID)
	case "favorites.list":
		return s.engine.Store().Favorites(), nil
	case "recent.list":
		return s.engine.Store().Recent(), nil
	case "favorites.add", "favorites.remove":
		var a struct {
			Path string `json:"path"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		var changed bool
		var err error
		if method == "favorites.add" {
			changed, err = s.engine.Store().AddFavorite(a.Path)
		} else {
			changed, err = s.engine.Store().RemoveFavorite(a.Path)
		}
		return map[string]any{"changed": changed, "favorites": s.engine.Store().Favorites()}, err
	case "recent.add":
		var a struct {
			Path      string `json:"path"`
			AccountID string `json:"accountId"`
			Name      string `json:"name"`
			Action    string `json:"action"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Action == "" {
			a.Action = "opened"
		}
		return map[string]any{"ok": true}, s.engine.Store().AddRecent(a.Path, a.AccountID, a.Name, a.Action)
	case "recent.clear":
		return map[string]any{"ok": true}, s.engine.Store().ClearRecent()
	case "settings.get":
		return s.engine.Store().Settings(), nil
	case "settings.save":
		var a struct {
			Settings config.Settings `json:"settings"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		saved, err := s.engine.Store().SaveSettings(a.Settings)
		if err != nil {
			return nil, err
		}
		s.engine.Reload()
		return saved, nil
	case "cache.stats":
		return s.engine.CacheStats(ctx)
	case "cache.clear":
		var a struct {
			Kind string `json:"kind"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Kind == "" {
			a.Kind = "all"
		}
		return map[string]any{"ok": true}, s.engine.ClearCache(a.Kind)
	case "staging.list":
		return s.engine.RecoverStaging(), nil
	case "staging.discard":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, s.engine.DiscardRecovered(a.ID)
	case "mounts.list":
		if s.mounts == nil {
			return []model.MountRecord{}, nil
		}
		return s.mounts.List(), nil
	case "mounts.mount":
		var a struct {
			Scope  string `json:"scope"`
			Mode   string `json:"mode"`
			Target string `json:"target"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if s.mounts == nil {
			return nil, APIErrorf("unavailable", "mount manager is not available")
		}
		if a.Scope == "" {
			a.Scope = "all"
		}
		if a.Mode == "" {
			a.Mode = "auto"
		}
		return s.mounts.Mount(ctx, a.Scope, a.Mode, a.Target)
	case "mounts.unmount":
		var a struct {
			ID       string `json:"id"`
			Location string `json:"location"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if s.mounts == nil {
			return nil, APIErrorf("unavailable", "mount manager is not available")
		}
		key := a.ID
		if key == "" {
			key = a.Location
		}
		return map[string]any{"ok": true}, s.mounts.Unmount(ctx, key)
	case "mounts.configs":
		if s.mounts == nil {
			return []model.MountConfig{}, nil
		}
		return s.mounts.Configs(), nil
	case "mounts.startConfig":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if s.mounts == nil {
			return nil, APIErrorf("unavailable", "mount manager is not available")
		}
		return s.mounts.StartConfig(ctx, a.ID)
	case "mounts.deleteConfig":
		var a struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if s.mounts == nil {
			return nil, APIErrorf("unavailable", "mount manager is not available")
		}
		return map[string]any{"ok": true}, s.mounts.DeleteConfig(ctx, a.ID)
	case "mounts.updateConfig":
		var a struct {
			ID     string `json:"id"`
			Mode   string `json:"mode"`
			Target string `json:"target"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if s.mounts == nil {
			return nil, APIErrorf("unavailable", "mount manager is not available")
		}
		return s.mounts.UpdateConfig(ctx, a.ID, a.Mode, a.Target)
	case "media.url":
		return s.mediaURL(raw)
	case "media.info":
		return s.mediaInfo(ctx, raw)
	default:
		return nil, APIErrorf("unknown_method", "unknown method: %s", method)
	}
}

func surfaceOr(s string) string {
	if s == "" {
		return "ui"
	}
	return s
}

func sessionOr(s string) string {
	if s == "" {
		return defaultUID
	}
	return s
}

// bootstrap returns the initial UI snapshot: version, accounts, settings,
// mounts, cache stats, recovery staging, pinned paths and daemon info.
func (s *Server) bootstrap(ctx context.Context) (any, error) {
	store := s.engine.Store()
	stats, err := s.engine.CacheStats(ctx)
	if err != nil {
		stats = model.CacheStats{Root: s.layout.Root}
	}
	mounts := []model.MountRecord{}
	if s.mounts != nil {
		mounts = s.mounts.List()
	}
	return map[string]any{
		"version":       model.AppVersion,
		"dataRoot":      s.layout.Root,
		"accounts":      store.Accounts(),
		"providerSpecs": providers.Specs(),
		"settings":      store.Settings(),
		"favorites":     store.Favorites(),
		"recent":        store.Recent(),
		"mounts":        mounts,
		"cache":         stats,
		"recovery":      s.engine.RecoverStaging(),
		"pinned":        s.engine.ListPinned(),
		"daemon":        map[string]any{"url": s.info.URL, "pid": s.info.PID, "startedAt": s.info.StartedAt},
	}, nil
}

// accountsAdd validates provider fields from the request, stores a new
// account, tests its connection and rolls the account back if the test fails.
func (s *Server) accountsAdd(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Provider    string            `json:"provider"`
		Name        string            `json:"name"`
		Alias       string            `json:"alias"`
		Config      map[string]string `json:"config"`
		Credentials map[string]string `json:"credentials"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	spec, ok := providers.Spec(a.Provider)
	if !ok {
		return nil, APIErrorf("invalid_request", "unknown provider %q", a.Provider)
	}
	cfg := map[string]string{}
	creds := map[string]string{}
	for _, f := range spec.Fields {
		var val string
		if f.Secret {
			val = strings.TrimSpace(a.Credentials[f.Key])
		} else {
			val = strings.TrimSpace(a.Config[f.Key])
		}
		if val == "" && f.Default != "" {
			val = f.Default
		}
		if val == "" && f.Required {
			return nil, APIErrorf("invalid_request", "%s is required", f.Label)
		}
		if f.Secret {
			if val != "" {
				creds[f.Key] = val
			}
		} else if val != "" {
			cfg[f.Key] = val
		}
	}
	if a.Provider == "demo" && cfg["root"] == "" {
		cfg["root"] = filepath.Join(s.layout.Root, "demo")
	}
	acc, err := s.engine.Store().AddAccount(a.Provider, a.Name, a.Alias, cfg, creds)
	if err != nil {
		return nil, err
	}
	s.engine.Reload()
	testCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	prov, err := s.engine.Vfs().Provider(acc.ID)
	if err != nil {
		_, _ = s.engine.Store().RemoveAccount(acc.ID)
		s.engine.Reload()
		return nil, err
	}
	if _, err := prov.Test(testCtx); err != nil {
		_, _ = s.engine.Store().RemoveAccount(acc.ID)
		s.engine.Reload()
		return nil, fmt.Errorf("connection test failed: %w", err)
	}
	// Mounted by default: a newly connected cloud is available as a drive
	// right away (files still hydrate on demand). A mount failure must not
	// fail the account add — it can be mounted manually later.
	if s.mounts != nil {
		if err := s.mounts.EnsureAccountMounted(ctx, acc.ID); err != nil {
			debuglog.Warnf("daemon", "auto-mount new account failed account=%s err=%v", acc.ID, err)
		}
	}
	return acc, nil
}

// accountsRemove unmounts any mounts targeting the account, removes the
// account from the configuration store and reloads the VFS.
func (s *Server) accountsRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	acc, err := s.engine.Store().Account(a.ID)
	if err != nil {
		return nil, err
	}
	if s.mounts != nil {
		for _, m := range s.mounts.List() {
			if m.Scope == acc.ID {
				_ = s.mounts.Unmount(ctx, m.ID)
			}
		}
		// The account is going away, so its saved mount configuration
		// goes with it (still only local setup, never cloud files).
		for _, cfg := range s.mounts.Configs() {
			if cfg.Scope == acc.ID {
				_ = s.mounts.DeleteConfig(ctx, cfg.ID)
			}
		}
	}
	removed, err := s.engine.Store().RemoveAccount(acc.ID)
	if err != nil {
		return nil, err
	}
	s.engine.Reload()
	return removed, nil
}

// oauthStart begins a browser authorization-code + PKCE flow for an OAuth
// cloud provider, opens the system browser, and returns the flow id so the UI
// can poll oauth.poll.
func (s *Server) oauthStart(raw json.RawMessage) (any, error) {
	var a struct {
		Provider     string `json:"provider"`
		Name         string `json:"name"`
		Alias        string `json:"alias"`
		ClientID     string `json:"clientId"`
		ClientSecret string `json:"clientSecret"`
		AccountType  string `json:"accountType"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	spec, ok := providers.Spec(a.Provider)
	if !ok || !spec.OAuth {
		return nil, APIErrorf("invalid_request", "provider %q does not support browser sign-in", a.Provider)
	}
	if strings.TrimSpace(a.ClientID) == "" {
		return nil, APIErrorf("invalid_request", "OAuth client ID is required")
	}
	if strings.TrimSpace(a.Name) == "" {
		a.Name = spec.Name
	}
	cfg, err := cloud.OAuthDef(a.Provider, strings.TrimSpace(a.ClientID), strings.TrimSpace(a.ClientSecret), strings.TrimSpace(a.AccountType))
	if err != nil {
		return nil, err
	}
	fl, err := oauth.BeginLoopback(cfg)
	if err != nil {
		return nil, err
	}
	id, _ := randomHex(12)
	of := &oauthFlow{
		ID:           "oauth_" + id,
		Provider:     a.Provider,
		Name:         strings.TrimSpace(a.Name),
		Alias:        strings.TrimSpace(a.Alias),
		AccountType:  strings.TrimSpace(a.AccountType),
		ClientID:     strings.TrimSpace(a.ClientID),
		ClientSecret: strings.TrimSpace(a.ClientSecret),
		flow:         fl,
		createdAt:    time.Now().UTC(),
	}
	s.oauthMu.Lock()
	s.oauthFlows[of.ID] = of
	s.oauthMu.Unlock()
	go s.finishOAuthFlow(of)
	debuglog.Logf("oauth", "flow started flow=%s provider=%s", of.ID, of.Provider)
	// Best-effort system browser launch; if it fails the returned URL can be
	// opened manually by the user.
	_ = openSystemBrowser(fl.AuthURL)
	return map[string]any{"flowId": of.ID, "url": fl.AuthURL}, nil
}

// finishOAuthFlow waits for the loopback authorization redirect, builds
// provider-specific config and credentials, verifies the refresh token exists
// and adds the account. The flow's finished/err fields are safe to poll.
func (s *Server) finishOAuthFlow(of *oauthFlow) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	tok, err := of.flow.Wait(ctx)
	if err != nil {
		debuglog.Warnf("oauth", "flow wait failed flow=%s provider=%s err=%v", of.ID, of.Provider, err)
		of.mu.Lock()
		of.err = err
		of.finished = true
		of.mu.Unlock()
		return
	}
	debuglog.Logf("oauth", "flow callback received flow=%s provider=%s", of.ID, of.Provider)
	cfgMap := map[string]string{}
	creds := map[string]string{}
	switch of.Provider {
	case "gdrive":
		cfgMap["client_id"] = of.ClientID
		creds["client_secret"] = of.ClientSecret
	case "dropbox":
		cfgMap["client_id"] = of.ClientID
		if of.ClientSecret != "" {
			creds["client_secret"] = of.ClientSecret
		}
	case "onedrive":
		cfgMap["client_id"] = of.ClientID
		if of.AccountType != "" {
			cfgMap["account_type"] = of.AccountType
		}
		if of.ClientSecret != "" {
			creds["client_secret"] = of.ClientSecret
		}
	}
	if tok.RefreshToken == "" {
		debuglog.Warnf("oauth", "flow failed flow=%s provider=%s reason=no_refresh_token", of.ID, of.Provider)
		of.mu.Lock()
		of.err = errors.New("provider did not return a refresh token; revoke SkyFiles access and sign in again with consent")
		of.finished = true
		of.mu.Unlock()
		return
	}
	creds["refresh_token"] = tok.RefreshToken
	if err := s.addOAuthAccount(of, cfgMap, creds); err != nil {
		debuglog.Warnf("oauth", "flow account add failed flow=%s provider=%s err=%v", of.ID, of.Provider, err)
		of.mu.Lock()
		of.err = err
		of.finished = true
		of.mu.Unlock()
		return
	}
	of.mu.Lock()
	of.finished = true
	accountID := ""
	if of.account != nil {
		accountID = of.account.ID
	}
	of.mu.Unlock()
	debuglog.Infof("oauth", "flow complete flow=%s provider=%s account=%s", of.ID, of.Provider, accountID)
}

// addOAuthAccount persists an OAuth account, verifies it with a provider
// connection test and rolls it back on failure before exposing it on the flow.
func (s *Server) addOAuthAccount(of *oauthFlow, cfg, creds map[string]string) error {
	acc, err := s.engine.Store().AddAccount(of.Provider, of.Name, of.Alias, cfg, creds)
	if err != nil {
		return err
	}
	s.engine.Reload()
	testCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	prov, err := s.engine.Vfs().Provider(acc.ID)
	if err != nil {
		_, _ = s.engine.Store().RemoveAccount(acc.ID)
		s.engine.Reload()
		return err
	}
	if _, err := prov.Test(testCtx); err != nil {
		_, _ = s.engine.Store().RemoveAccount(acc.ID)
		s.engine.Reload()
		return fmt.Errorf("connection test failed after sign-in: %w", err)
	}
	of.mu.Lock()
	of.account = &acc
	of.mu.Unlock()
	return nil
}

// oauthPoll reports whether a sign-in flow is still pending or finished. A
// finished flow is consumed and removed; errors are returned as coded
// oauth_failed errors.
func (s *Server) oauthPoll(raw json.RawMessage) (any, error) {
	var a struct {
		FlowID string `json:"flowId"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	s.oauthMu.Lock()
	of, ok := s.oauthFlows[a.FlowID]
	s.oauthMu.Unlock()
	if !ok {
		return nil, APIErrorf("not_found", "sign-in session not found or expired")
	}
	of.mu.Lock()
	finished := of.finished
	flowErr := of.err
	acc := of.account
	of.mu.Unlock()
	if !finished {
		return map[string]any{"status": "pending"}, nil
	}
	s.oauthMu.Lock()
	delete(s.oauthFlows, of.ID)
	s.oauthMu.Unlock()
	if flowErr != nil {
		debuglog.Warnf("oauth", "poll terminal failure flow=%s err=%v", of.ID, flowErr)
		return nil, APIErrorf("oauth_failed", "%v", flowErr)
	}
	accountID := ""
	if acc != nil {
		accountID = acc.ID
	}
	debuglog.Logf("oauth", "poll complete flow=%s account=%s", of.ID, accountID)
	return map[string]any{"status": "complete", "account": acc}, nil
}

// oauthCancel removes a pending sign-in flow and closes its loopback listener;
// cancelling an unknown flow still returns success for idempotent UI cleanup.
func (s *Server) oauthCancel(raw json.RawMessage) (any, error) {
	var a struct {
		FlowID string `json:"flowId"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	s.oauthMu.Lock()
	of, ok := s.oauthFlows[a.FlowID]
	if ok {
		delete(s.oauthFlows, a.FlowID)
	}
	s.oauthMu.Unlock()
	if ok {
		debuglog.Logf("oauth", "flow canceled flow=%s provider=%s", of.ID, of.Provider)
		of.flow.Close()
	}
	return map[string]any{"ok": true}, nil
}

// uploadsCreate handles uploads.create by starting a resumable staging upload
// session through the operations layer.
func (s *Server) uploadsCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		Size      int64  `json:"size"`
		Overwrite bool   `json:"overwrite"`
		SHA256    string `json:"sha256"`
		Surface   string `json:"surface"`
		SessionID string `json:"sessionId"`
		Owner     string `json:"owner"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	debuglog.Logf("upload", "session create path=%s size=%d overwrite=%t sha256Present=%t", a.Path, a.Size, a.Overwrite, a.SHA256 != "")
	sess, err := s.engine.UploadSessionCreate(ctx, a.Path, a.Size, a.Overwrite, a.SHA256, a.Surface, a.SessionID, a.Owner)
	if err != nil {
		debuglog.Warnf("upload", "session create failed path=%s err=%v", a.Path, err)
		return nil, err
	}
	debuglog.Logf("upload", "session created id=%s path=%s received=%d size=%d", sess.ID, a.Path, sess.Received, sess.Size)
	return sess, nil
}

// uploadsAppend handles uploads.append, decoding the base64 chunk payload and
// forwarding it with its offset and SHA-256 verification hash.
func (s *Server) uploadsAppend(raw json.RawMessage) (any, error) {
	var a struct {
		ID     string `json:"id"`
		Offset int64  `json:"offset"`
		Data   string `json:"data"`
		SHA256 string `json:"sha256"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(a.Data)
	if err != nil {
		return nil, APIErrorf("invalid_request", "data must be base64")
	}
	sess, err := s.engine.UploadSessionAppend(a.ID, a.Offset, data, a.SHA256)
	if err != nil {
		debuglog.Warnf("upload", "session append failed id=%s offset=%d chunkBytes=%d err=%v", a.ID, a.Offset, len(data), err)
		return nil, err
	}
	debuglog.Logf("upload", "session append id=%s offset=%d chunkBytes=%d received=%d", a.ID, a.Offset, len(data), sess.Received)
	return sess, nil
}

// uploadsFinish handles uploads.finish, returning the saved file plus
// verification and resumability details from the completed session upload.
func (s *Server) uploadsFinish(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		ID        string `json:"id"`
		Surface   string `json:"surface"`
		SessionID string `json:"sessionId"`
		Owner     string `json:"owner"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	res, file, err := s.engine.UploadSessionFinish(ctx, a.ID, a.Surface, a.SessionID, a.Owner)
	if err != nil {
		debuglog.Warnf("upload", "session finish failed id=%s err=%v", a.ID, err)
		return nil, err
	}
	debuglog.Logf("upload", "session finished id=%s size=%d verified=%t verification=%s resumed=%t resumable=%t", a.ID, res.Size, res.Verified, res.Verification, res.Resumed, res.Resumable)
	return map[string]any{
		"file":         file,
		"sha256":       res.SHA256,
		"verified":     res.Verified,
		"verification": res.Verification,
		"resumed":      res.Resumed,
		"resumable":    res.Resumable,
	}, nil
}

// uploadsAbort handles uploads.abort, discarding the staged session and its
// lease.
func (s *Server) uploadsAbort(raw json.RawMessage) (any, error) {
	var a struct {
		ID string `json:"id"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := s.engine.UploadSessionAbort(a.ID); err != nil {
		debuglog.Warnf("upload", "session abort failed id=%s err=%v", a.ID, err)
		return nil, err
	}
	debuglog.Logf("upload", "session aborted id=%s", a.ID)
	return map[string]any{"ok": true}, nil
}

// uploadsUploadLocal handles uploads.uploadLocal, uploading a file already on
// this machine through a resumable chunked session.
func (s *Server) uploadsUploadLocal(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		LocalPath string `json:"localPath"`
		Path      string `json:"path"`
		Overwrite bool   `json:"overwrite"`
		Surface   string `json:"surface"`
		SessionID string `json:"sessionId"`
		Owner     string `json:"owner"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	debuglog.Logf("upload", "local path upload start localPath=%s path=%s overwrite=%t", a.LocalPath, a.Path, a.Overwrite)
	res, file, err := s.engine.UploadLocalPath(ctx, a.LocalPath, a.Path, a.Overwrite, a.Surface, a.SessionID, a.Owner)
	if err != nil {
		debuglog.Warnf("upload", "local path upload failed path=%s err=%v", a.Path, err)
		return nil, err
	}
	debuglog.Logf("upload", "local path upload done path=%s size=%d verified=%t resumed=%t resumable=%t", a.Path, res.Size, res.Verified, res.Resumed, res.Resumable)
	return map[string]any{
		"file":         file,
		"sha256":       res.SHA256,
		"verified":     res.Verified,
		"verification": res.Verification,
		"resumed":      res.Resumed,
		"resumable":    res.Resumable,
		"bytesFetched": res.Size,
	}, nil
}

// transfersDownload handles transfers.download, invoking the verified
// resumable download-to-file transfer and returning its result.
func (s *Server) transfersDownload(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path        string `json:"path"`
		Destination string `json:"destination"`
		Surface     string `json:"surface"`
		SessionID   string `json:"sessionId"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	debuglog.Logf("transfer", "download start path=%s destination=%s", a.Path, a.Destination)
	res, err := s.engine.DownloadToFile(ctx, a.Path, a.Destination, a.Surface, a.SessionID)
	if err != nil {
		debuglog.Warnf("transfer", "download failed path=%s err=%v", a.Path, err)
		return nil, err
	}
	debuglog.Logf("transfer", "download done path=%s destination=%s size=%d verified=%t resumed=%t verification=%s", a.Path, res.Destination, res.Size, res.Verified, res.Resumed, res.Verification)
	return res, nil
}

// filesThumbnail handles files.thumbnail, returning base64 image data and its
// detected MIME type for the single 720p thumbnail tier.
func (s *Server) filesThumbnail(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	data, mimeType, err := s.engine.Thumbnail(ctx, a.Path)
	if err != nil {
		return nil, err
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(data), "mimeType": mimeType}, nil
}

// handleDTO converts an operations handle into the JSON object returned to
// API clients.
func handleDTO(h *ops.Handle) map[string]any {
	return map[string]any{
		"id":        h.ID,
		"path":      h.Path,
		"accountId": h.AccountID,
		"mode":      h.Mode,
		"size":      h.Size,
		"version":   h.Version,
		"etag":      h.ETag,
		"leaseId":   h.LeaseID,
		"dirty":     h.Dirty,
	}
}

// handlesOpen handles handles.open, mapping read/write aliases and the create
// mode onto operations handles while defaulting surface/session/owner labels.
func (s *Server) handlesOpen(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		Mode      string `json:"mode"`
		Surface   string `json:"surface"`
		SessionID string `json:"sessionId"`
		Owner     string `json:"owner"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	surface := surfaceOr(a.Surface)
	session := sessionOr(a.SessionID)
	owner := a.Owner
	if owner == "" {
		owner = "SkyFiles UI"
	}
	var h *ops.Handle
	var err error
	switch a.Mode {
	case "", "r", "read":
		h, err = s.engine.Open(ctx, a.Path, "r", surface, session, owner)
	case "w", "write":
		h, err = s.engine.Open(ctx, a.Path, "w", surface, session, owner)
	case "create":
		h, err = s.engine.Create(ctx, a.Path, "w", surface, session, owner)
	default:
		return nil, APIErrorf("invalid_request", "invalid open mode %q", a.Mode)
	}
	if err != nil {
		return nil, err
	}
	return handleDTO(h), nil
}

// handlesRead handles handles.read, defaulting the length to 4 MiB and
// rejecting requests larger than maxReadLength before reading into base64.
func (s *Server) handlesRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		ID     string `json:"id"`
		Offset int64  `json:"offset"`
		Length int64  `json:"length"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if a.Length <= 0 || a.Length > maxReadLength {
		if a.Length <= 0 {
			a.Length = 4 << 20
		} else {
			return nil, APIErrorf("invalid_request", "length too large")
		}
	}
	data, err := s.engine.Read(ctx, a.ID, a.Offset, a.Length)
	if err != nil {
		return nil, err
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(data), "length": len(data)}, nil
}

// handlesWrite handles handles.write, decoding base64 data into the staged
// write handle and returning the number of bytes written.
func (s *Server) handlesWrite(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		ID     string `json:"id"`
		Offset int64  `json:"offset"`
		Data   string `json:"data"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(a.Data)
	if err != nil {
		return nil, APIErrorf("invalid_request", "data must be base64")
	}
	n, err := s.engine.Write(ctx, a.ID, a.Offset, data)
	if err != nil {
		return nil, err
	}
	return map[string]any{"written": n}, nil
}

// filesRead handles files.read as a compatibility helper that opens a UI read
// handle, reads a bounded range, returns base64 data and closes the handle.
func (s *Server) filesRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		Offset    int64  `json:"offset"`
		Length    int64  `json:"length"`
		SessionID string `json:"sessionId"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if a.Length <= 0 {
		a.Length = 4 << 20
	}
	if a.Length > maxReadLength {
		return nil, APIErrorf("invalid_request", "length too large")
	}
	h, err := s.engine.Open(ctx, a.Path, "r", "ui", sessionOr(a.SessionID), "SkyFiles UI")
	if err != nil {
		return nil, err
	}
	defer s.engine.CloseHandle(ctx, h.ID)
	data, err := s.engine.Read(ctx, h.ID, a.Offset, a.Length)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"data":   base64.StdEncoding.EncodeToString(data),
		"offset": a.Offset,
		"length": len(data),
		"size":   h.Size,
		"etag":   h.ETag,
	}
	if st, err := s.engine.Stat(ctx, a.Path); err == nil {
		out["file"] = st
	}
	return out, nil
}

// filesDownload handles files.download for direct browser downloads up to
// maxDownload bytes. It uses the verified internal download path into a spool
// file under layout.Tmp, returns base64 data with verification metadata, and
// removes the spool file afterwards; larger files must use mounts or get.
func (s *Server) filesDownload(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		SessionID string `json:"sessionId"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	st, err := s.engine.Stat(ctx, a.Path)
	if err != nil {
		return nil, err
	}
	if st.IsDir {
		return nil, APIErrorf("not_file", "folders cannot be downloaded as a single file")
	}
	if st.Size > maxDownload {
		return nil, APIErrorf("too_large", "file is too large for direct download over the local API (%d bytes); copy it from a mounted drive or use 'skyfilesd get'", st.Size)
	}
	// Fetch through the resumable/integrity-verified transfer manager into a
	// spool file under the data root, then return it as base64 for the browser.
	spoolID, _ := randomHex(8)
	spoolDir := filepath.Join(s.layout.Tmp, "spool")
	_ = os.MkdirAll(spoolDir, 0o700)
	spoolPath := filepath.Join(spoolDir, "dl-"+spoolID+".bin")
	defer os.Remove(spoolPath)
	res, err := s.engine.DownloadToFile(ctx, a.Path, spoolPath, "ui", sessionOr(a.SessionID))
	if err != nil {
		return nil, err
	}
	spoolBytes, err := os.ReadFile(spoolPath)
	if err != nil {
		return nil, err
	}
	name := model.BaseName(a.Path)
	mimeType := mime.TypeByExtension(filepath.Ext(name))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return map[string]any{
		"path":         a.Path,
		"name":         name,
		"mimeType":     mimeType,
		"size":         len(spoolBytes),
		"sha256":       res.SHA256,
		"verified":     res.Verified,
		"verification": res.Verification,
		"resumed":      res.Resumed,
		"data":         base64.StdEncoding.EncodeToString(spoolBytes),
	}, nil
}

// filesUpload handles files.upload for small inline base64 uploads, defaulting
// to overwrite enabled and attributing the write to the UI surface.
func (s *Server) filesUpload(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		Data      string `json:"data"`
		Overwrite *bool  `json:"overwrite"`
		SessionID string `json:"sessionId"`
		Owner     string `json:"owner"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(a.Data)
	if err != nil {
		return nil, APIErrorf("invalid_request", "data must be base64")
	}
	overwrite := true
	if a.Overwrite != nil {
		overwrite = *a.Overwrite
	}
	owner := a.Owner
	if owner == "" {
		owner = "SkyFiles UI"
	}
	return s.engine.Upload(ctx, a.Path, bytes.NewReader(data), int64(len(data)), overwrite, "ui", sessionOr(a.SessionID), owner)
}

// ------------------------------------------------------------ media proxy

// newMediaToken creates a random opaque media token bound to path and its
// session/surface metadata. Tokens expire after an idle TTL or a maximum
// lifetime and are cleaned up lazily and by mediaJanitor.
func (s *Server) newMediaToken(path, sessionID, surface string) (string, *mediaSession, error) {
	tok, err := randomHex(mediaTokenSize)
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	sess := &mediaSession{
		Path:       model.NormalizePath(path),
		SessionID:  sessionOr(sessionID),
		Surface:    surfaceOr(surface),
		CreatedAt:  now,
		LastAccess: now,
		IdleUntil:  now.Add(mediaIdleTTL),
		ExpiresAt:  now.Add(mediaMaxLife),
	}
	s.mediaMu.Lock()
	s.mediaTokens[tok] = sess
	s.mediaMu.Unlock()
	return tok, sess, nil
}

// mediaURL handles media.url, minting a tokenized loopback /media/ URL and
// returning its expiry time for the frontend.
func (s *Server) mediaURL(raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		SessionID string `json:"sessionId"`
		Surface   string `json:"surface"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	tok, sess, err := s.newMediaToken(a.Path, a.SessionID, a.Surface)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"url":       s.info.URL + "/media/" + tok,
		"expiresAt": sess.ExpiresAt,
	}, nil
}

// mediaInfo probes a media file using an ephemeral loopback stream URL and
// returns the in-app playback URLs + codec/engine recommendations.
func (s *Server) mediaInfo(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Path      string `json:"path"`
		SessionID string `json:"sessionId"`
		Surface   string `json:"surface"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	p := model.NormalizePath(a.Path)
	if p == "/" {
		return nil, APIErrorf("invalid_request", "a media file path is required")
	}
	if _, err := s.engine.Stat(ctx, p); err != nil {
		return nil, err
	}
	tok, sess, err := s.newMediaToken(p, a.SessionID, a.Surface)
	if err != nil {
		return nil, err
	}
	directURL := s.info.URL + "/media/" + tok
	transcodeURL := s.info.URL + "/transcode/" + tok
	info := &model.PlaybackInfo{Path: p}
	if probed, perr := s.engine.Media().ProbeURL(ctx, directURL); perr == nil && probed != nil {
		info = probed
		info.Path = p
	} else {
		// Probe unavailable: fall back to extension heuristics so the UI can
		// still attempt direct webview playback before using the transcoder.
		ext := strings.ToLower(filepath.Ext(p))
		switch ext {
		case ".mp4", ".m4v", ".mov", ".webm":
			info.WebViewCompatible = true
			info.RecommendedEngine = "webview"
			info.Reason = "codec probe unavailable; trying direct webview playback"
		default:
			info.WebViewCompatible = false
			info.RecommendedEngine = "transcode"
			info.Reason = "codec probe unavailable; using in-app local transcode"
		}
		if perr != nil && !errors.Is(perr, model.ErrNotSupported) {
			info.Reason = strings.TrimSpace(info.Reason + " (" + perr.Error() + ")")
		}
	}
	debuglog.Logf("media", "media.info path=%s container=%s videoCodec=%s audioCodec=%s webViewCompatible=%t engine=%s durationSec=%.2f width=%d height=%d", p, info.Container, info.VideoCodec, info.AudioCodec, info.WebViewCompatible, info.RecommendedEngine, info.DurationSec, info.Width, info.Height)
	return map[string]any{
		"path":         p,
		"mediaUrl":     directURL,
		"transcodeUrl": transcodeURL,
		"playback":     info,
		"engine":       s.engine.Store().Settings().VideoPlayerEngine,
		"expiresAt":    sess.ExpiresAt,
		"hwEncoders":   s.engine.Media().HardwareEncoders(ctx),
	}, nil
}

// handleTranscode streams an on-the-fly H.264/AAC fragmented MP4 produced by
// the bundled ffmpeg into the in-app <video> player. Seeking is done by
// reopening the URL with ?start=<seconds>; no full source download is required.
func (s *Server) handleTranscode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !validLoopbackHost(r.Host) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	tok := strings.TrimPrefix(r.URL.Path, "/transcode/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	now := time.Now().UTC()
	s.mediaMu.Lock()
	sess, ok := s.mediaTokens[tok]
	if ok {
		if now.After(sess.IdleUntil) || now.After(sess.ExpiresAt) {
			delete(s.mediaTokens, tok)
			ok = false
		} else {
			sess.LastAccess = now
			sess.IdleUntil = now.Add(mediaIdleTTL)
		}
	}
	s.mediaMu.Unlock()
	if !ok {
		http.Error(w, "stream expired", http.StatusNotFound)
		return
	}
	startSec, _ := strconv.ParseFloat(r.URL.Query().Get("start"), 64)
	if startSec < 0 || startSec > 24*3600 {
		startSec = 0
	}
	maxHeight := 720
	switch r.URL.Query().Get("quality") {
	case "480", "480p":
		maxHeight = 480
	case "1080", "1080p":
		maxHeight = 1080
	case "original":
		maxHeight = 0
	case "720", "720p":
		maxHeight = 720
	}
	videoKbps := 0
	if maxHeight > 0 {
		videoKbps = 2800
		if maxHeight <= 480 {
			videoKbps = 1200
		}
		if maxHeight >= 1080 {
			videoKbps = 5000
		}
	}
	hw := strings.TrimSpace(r.URL.Query().Get("hw"))
	if hw == "" {
		hw = "auto"
	}
	qualityLabel := "original"
	if maxHeight > 0 {
		qualityLabel = fmt.Sprintf("%dp", maxHeight)
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-SkyFiles-Engine", "ffmpeg-in-app")
	w.Header().Set("X-SkyFiles-Quality", qualityLabel)
	transcodeStarted := time.Now()
	var streamedBytes int64
	defer func() {
		debuglog.Logf("media", "transcode end path=%s quality=%s startSec=%.2f bytes=%d durationMs=%d", sess.Path, qualityLabel, startSec, streamedBytes, time.Since(transcodeStarted).Milliseconds())
	}()
	debuglog.Logf("media", "transcode start path=%s quality=%s startSec=%.2f maxHeight=%d hw=%s", sess.Path, qualityLabel, startSec, maxHeight, hw)
	if r.Method == http.MethodHead {
		// Do not spawn ffmpeg for a metadata-only probe request.
		w.WriteHeader(http.StatusOK)
		return
	}
	directURL := s.info.URL + "/media/" + tok
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	_, stdout, err := s.engine.Media().StartTranscode(ctx, media.TranscodeOptions{
		InputURL:         directURL,
		StartSec:         startSec,
		MaxHeight:        maxHeight,
		VideoBitrateKbps: videoKbps,
		AudioBitrateKbps: 128,
		Hardware:         hw,
	})
	if err != nil {
		debuglog.Warnf("media", "transcode start failed path=%s err=%v", sess.Path, err)
		http.Error(w, "transcode unavailable: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer stdout.Close()
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 64<<10)
	for {
		n, rerr := stdout.Read(buf)
		if n > 0 {
			written, werr := w.Write(buf[:n])
			streamedBytes += int64(written)
			if werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// mediaJanitor periodically expires idle/expired media tokens and abandoned
// OAuth flows, and exits after the server is stopped.
func (s *Server) mediaJanitor() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		now := time.Now().UTC()
		s.mediaMu.Lock()
		for k, v := range s.mediaTokens {
			if now.After(v.IdleUntil) || now.After(v.ExpiresAt) {
				delete(s.mediaTokens, k)
			}
		}
		s.mediaMu.Unlock()
		s.oauthMu.Lock()
		for id, f := range s.oauthFlows {
			if now.Sub(f.createdAt) > 15*time.Minute {
				f.mu.Lock()
				done := f.finished
				f.mu.Unlock()
				if !done {
					f.flow.Close()
				}
				delete(s.oauthFlows, id)
			}
		}
		s.oauthMu.Unlock()
		s.mu.Lock()
		stopped := s.stopped
		s.mu.Unlock()
		if stopped {
			return
		}
	}
}

// handleMedia serves byte-range streaming for a tokenized /media/ URL directly
// from the engine so video elements can seek without downloading the file.
// It enforces GET/HEAD, loopback Host validation, token expiry and no-store
// security headers, then maps Range headers onto engine reads.
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !validLoopbackHost(r.Host) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	tok := strings.TrimPrefix(r.URL.Path, "/media/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	now := time.Now().UTC()
	s.mediaMu.Lock()
	sess, ok := s.mediaTokens[tok]
	if ok {
		if now.After(sess.IdleUntil) || now.After(sess.ExpiresAt) {
			delete(s.mediaTokens, tok)
			ok = false
		} else {
			sess.LastAccess = now
			sess.IdleUntil = now.Add(mediaIdleTTL)
		}
	}
	s.mediaMu.Unlock()
	if !ok {
		debuglog.Logf("media", "media request expired url=%s method=%s", debuglog.Redact(r.URL.Path), r.Method)
		http.Error(w, "stream expired", http.StatusNotFound)
		return
	}
	mediaStarted := time.Now()
	status := http.StatusOK
	var streamedMedia int64
	defer func() {
		debuglog.Logf("media", "media request method=%s url=%s range=%s status=%d bytes=%d durationMs=%d", r.Method, debuglog.Redact(r.URL.Path), r.Header.Get("Range"), status, streamedMedia, time.Since(mediaStarted).Milliseconds())
	}()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	ctx := r.Context()
	h, err := s.engine.Open(ctx, sess.Path, "r", "media", "media:"+tok[:12], "SkyFiles media")
	if err != nil {
		http.Error(w, "cannot open stream", http.StatusNotFound)
		return
	}
	defer s.engine.CloseHandle(context.Background(), h.ID)
	st, err := s.engine.Stat(ctx, sess.Path)
	if err == nil {
		if st.MimeType != "" {
			w.Header().Set("Content-Type", st.MimeType)
		} else if mt := mime.TypeByExtension(filepath.Ext(st.Name)); mt != "" {
			w.Header().Set("Content-Type", mt)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	size := h.Size
	start, end := int64(0), size-1
	if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		if len(parts) != 2 {
			status = http.StatusRequestedRangeNotSatisfiable
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if parts[0] == "" {
			// Suffix range: last N bytes.
			n, _ := strconv.ParseInt(parts[1], 10, 64)
			if n > 0 {
				if n > size {
					n = size
				}
				start = size - n
			}
		} else {
			start, _ = strconv.ParseInt(parts[0], 10, 64)
			if parts[1] != "" {
				end, _ = strconv.ParseInt(parts[1], 10, 64)
			}
		}
		if start < 0 || start >= size || end < start {
			status = http.StatusRequestedRangeNotSatisfiable
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if end >= size {
			end = size - 1
		}
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}
	if size == 0 {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	flusher, _ := w.(http.Flusher)
	const chunkSize = 512 << 10
	for off := start; off <= end; {
		n := int64(chunkSize)
		if off+n-1 > end {
			n = end - off + 1
		}
		data, err := s.engine.Read(ctx, h.ID, off, n)
		if err != nil || len(data) == 0 {
			return // headers already sent; client sees a truncated stream
		}
		written, werr := w.Write(data)
		streamedMedia += int64(written)
		if werr != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
		off += int64(len(data))
	}
}
