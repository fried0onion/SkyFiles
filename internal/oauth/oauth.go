// Package oauth implements the OAuth 2.0 authorization-code + PKCE loopback
// flow and token refresh used by SkyFiles' sign-in-with-browser providers.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
)

// Config describes one OAuth provider application.
type Config struct {
	// AuthURL and TokenURL are the provider's authorization and token endpoints.
	AuthURL  string
	TokenURL string
	// ClientID and ClientSecret identify the registered OAuth application;
	// ClientSecret may be empty for public PKCE clients.
	ClientID     string
	ClientSecret string
	// Scopes are joined with spaces for the authorization request, and
	// ExtraAuth adds provider-specific authorization query parameters such as
	// offline access or consent prompts.
	Scopes    []string
	ExtraAuth map[string]string
	// ListenAddr is the loopback callback bind address; empty defaults to
	// "127.0.0.1:0" (an OS-assigned port on localhost).
	ListenAddr string
	// Timeout bounds the browser callback wait in Flow.Wait; <=0 defaults to
	// 5 minutes.
	Timeout time.Duration
}

// Token is an OAuth token response persisted (encrypted) by the credential store.
type Token struct {
	// AccessToken is the bearer token sent to provider APIs.
	AccessToken string `json:"access_token"`
	// RefreshToken is optional persistent state used to mint new access tokens;
	// providers may rotate it on refresh.
	RefreshToken string `json:"refresh_token,omitempty"`
	// TokenType is the provider's access token type (usually "Bearer").
	TokenType string `json:"token_type,omitempty"`
	// Scope records the granted scopes when the token endpoint returns them.
	Scope string `json:"scope,omitempty"`
	// Expiry is the UTC time when AccessToken expires; zero means unknown.
	Expiry time.Time `json:"expiry,omitempty"`
}

// Expired reports whether the access token is expired (with a 60s safety margin).
func (t *Token) Expired(now time.Time) bool {
	return t.AccessToken == "" || (!t.Expiry.IsZero() && now.Add(60*time.Second).After(t.Expiry))
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// PKCE generates a code verifier and its S256 challenge.
func PKCE() (verifier, challenge string, err error) {
	verifier, err = randomURLSafe(48)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// AuthCodeURL builds the authorization URL for the authorization-code + PKCE flow.
func AuthCodeURL(cfg Config, redirectURI, state, challenge string) (string, error) {
	u, err := url.Parse(cfg.AuthURL)
	if err != nil || cfg.AuthURL == "" {
		return "", fmt.Errorf("invalid auth URL")
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if len(cfg.Scopes) > 0 {
		q.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	for k, v := range cfg.ExtraAuth {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	TokenType        string `json:"token_type"`
	Scope            string `json:"scope"`
	ExpiresIn        int64  `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func requestToken(ctx context.Context, hc *http.Client, tokenURL string, form url.Values) (*Token, error) {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	tokenStarted := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		debuglog.Warnf("oauth", "token request failed url=%s durationMs=%d err=%v", debuglog.Redact(tokenURL), time.Since(tokenStarted).Milliseconds(), err)
		return nil, fmt.Errorf("token request: %w", err)
	}
	debuglog.Logf("oauth", "token request url=%s status=%d durationMs=%d", debuglog.Redact(tokenURL), resp.StatusCode, time.Since(tokenStarted).Milliseconds())
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tr tokenResponse
	if err := json.Unmarshal(raw, &tr); err != nil {
		// Some providers (e.g. older Dropbox apps) respond with form encoding.
		if vals, perr := url.ParseQuery(string(raw)); perr == nil && vals.Get("access_token") != "" {
			tr.AccessToken = vals.Get("access_token")
			tr.RefreshToken = vals.Get("refresh_token")
			tr.TokenType = vals.Get("token_type")
			tr.Scope = vals.Get("scope")
		} else {
			return nil, fmt.Errorf("token endpoint returned HTTP %d (invalid JSON)", resp.StatusCode)
		}
	}
	if tr.Error != "" || resp.StatusCode >= 400 || tr.AccessToken == "" {
		msg := tr.ErrorDescription
		if msg == "" {
			msg = tr.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("oauth error: %s", msg)
	}
	tok := &Token{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken, TokenType: tr.TokenType, Scope: tr.Scope}
	if tr.ExpiresIn > 0 {
		tok.Expiry = time.Now().UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
	}
	return tok, nil
}

// ExchangeCode exchanges an authorization code for tokens.
func ExchangeCode(ctx context.Context, hc *http.Client, cfg Config, code, verifier, redirectURI string) (*Token, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	form.Set("code_verifier", verifier)
	return requestToken(ctx, hc, cfg.TokenURL, form)
}

// Refresh exchanges a refresh token for a fresh access token. If the provider
// does not rotate the refresh token, the old one is kept in the result.
func Refresh(ctx context.Context, hc *http.Client, cfg Config, refreshToken string) (*Token, error) {
	if refreshToken == "" {
		return nil, errors.New("no refresh token available")
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	tok, err := requestToken(ctx, hc, cfg.TokenURL, form)
	if err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}
	return tok, nil
}

// LoopbackResult is returned by AuthorizeLoopback.
type LoopbackResult struct {
	// Token is the exchanged access/refresh token pair.
	Token *Token
	// RedirectURI is the exact loopback redirect URI registered for the flow.
	RedirectURI string
}

type callbackResult struct {
	code string
	err  error
}

// Flow is a started loopback OAuth flow. Call Wait to finish, or Close to cancel.
type Flow struct {
	// AuthURL is the authorization URL to open in the user's browser, and
	// RedirectURI is the loopback callback URL bound by this flow.
	AuthURL     string
	RedirectURI string
	cfg         Config
	verifier    string
	ch          chan callbackResult
	done        chan struct{}
	closeOnce   sync.Once
	ln          net.Listener
	srv         *http.Server
}

// BeginLoopback binds a loopback callback listener and prepares an
// authorization URL. The caller should send the user to Flow.AuthURL and then
// call Flow.Wait(ctx).
func BeginLoopback(cfg Config) (*Flow, error) {
	if cfg.ClientID == "" {
		return nil, errors.New("client id is required")
	}
	addr := cfg.ListenAddr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		debuglog.Warnf("oauth", "callback listener failed addr=%s err=%v", addr, err)
		return nil, fmt.Errorf("oauth callback listener: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	verifier, challenge, err := PKCE()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	state, err := randomURLSafe(24)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	authURL, err := AuthCodeURL(cfg, redirectURI, state, challenge)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	f := &Flow{
		AuthURL:     authURL,
		RedirectURI: redirectURI,
		cfg:         cfg,
		verifier:    verifier,
		ch:          make(chan callbackResult, 1),
		done:        make(chan struct{}),
		ln:          ln,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		send := func(cb callbackResult) {
			select {
			case f.ch <- cb:
			default:
			}
		}
		if e := q.Get("error"); e != "" {
			debuglog.Logf("oauth", "callback denied error=%s", e)
			desc := q.Get("error_description")
			fmt.Fprintf(w, "<html><body style='font-family:system-ui;padding:40px'><h2>Sign-in was cancelled</h2><p>%s</p><p>You can close this window and return to SkyFiles.</p></body></html>", html.EscapeString(strings.TrimSpace(e+" "+desc)))
			send(callbackResult{err: fmt.Errorf("authorization denied: %s", e)})
			return
		}
		if q.Get("state") != state {
			debuglog.Warnf("oauth", "callback state mismatch")
			http.Error(w, "invalid state", http.StatusBadRequest)
			send(callbackResult{err: errors.New("oauth state mismatch")})
			return
		}
		if q.Get("code") == "" {
			debuglog.Warnf("oauth", "callback missing code")
			http.Error(w, "missing code", http.StatusBadRequest)
			send(callbackResult{err: errors.New("oauth callback missing code")})
			return
		}
		debuglog.Logf("oauth", "callback received")
		fmt.Fprint(w, "<html><body style='font-family:system-ui;padding:40px'><h2>SkyFiles is connected</h2><p>You can close this window and return to SkyFiles.</p></body></html>")
		send(callbackResult{code: q.Get("code")})
	})
	f.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = f.srv.Serve(ln) }()
	authHost := cfg.AuthURL
	if parsed, perr := url.Parse(cfg.AuthURL); perr == nil && parsed.Host != "" {
		authHost = parsed.Host
	}
	debuglog.Logf("oauth", "loopback flow begun redirectPort=%d authHost=%s", port, debuglog.Redact(authHost))
	return f, nil
}

// Close cancels the flow and stops the loopback listener.
func (f *Flow) Close() {
	f.closeOnce.Do(func() {
		close(f.done)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = f.srv.Shutdown(shutdownCtx)
		_ = f.ln.Close()
	})
}

// Wait blocks until the browser callback completes or the flow times out.
func (f *Flow) Wait(ctx context.Context) (*Token, error) {
	defer f.Close()
	timeout := f.cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var cb callbackResult
	select {
	case <-ctx.Done():
		debuglog.Warnf("oauth", "wait canceled err=%v", ctx.Err())
		return nil, ctx.Err()
	case <-f.done:
		debuglog.Warnf("oauth", "wait flow closed")
		return nil, context.Canceled
	case <-timer.C:
		debuglog.Warnf("oauth", "wait timed out")
		return nil, errors.New("sign-in timed out")
	case cb = <-f.ch:
	}
	if cb.err != nil {
		return nil, cb.err
	}
	tok, err := ExchangeCode(ctx, nil, f.cfg, cb.code, f.verifier, f.RedirectURI)
	if err != nil {
		debuglog.Warnf("oauth", "code exchange failed err=%v", err)
		return nil, err
	}
	debuglog.Logf("oauth", "code exchange complete hasRefreshToken=%t", tok.RefreshToken != "")
	return tok, nil
}

// AuthorizeLoopback runs the authorization-code + PKCE flow using a loopback
// HTTP listener and the user's system browser. openBrowser is called with the
// authorization URL; it may be nil for tests that simulate the browser.
func AuthorizeLoopback(ctx context.Context, cfg Config, openBrowser func(authURL string) error) (*LoopbackResult, error) {
	flow, err := BeginLoopback(cfg)
	if err != nil {
		return nil, err
	}
	defer flow.Close()
	if openBrowser != nil {
		if err := openBrowser(flow.AuthURL); err != nil {
			return nil, fmt.Errorf("open browser: %w", err)
		}
	}
	tok, err := flow.Wait(ctx)
	if err != nil {
		return nil, err
	}
	return &LoopbackResult{Token: tok, RedirectURI: flow.RedirectURI}, nil
}
