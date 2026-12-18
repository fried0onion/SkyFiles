// Package cloud registers the sign-in-with-browser cloud drive providers:
// Google Drive, Dropbox and Microsoft OneDrive.
//
// Generated data and credentials stay local: these providers only talk to the
// official cloud APIs. OAuth tokens are refreshed from the encrypted SkyFiles
// credential vault; nothing is ever uploaded except explicit user saves.
package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
	"github.com/fried0onion/SkyFiles/internal/model"
	"github.com/fried0onion/SkyFiles/internal/oauth"
	"github.com/fried0onion/SkyFiles/internal/providers"
)

func newHTTPClient() *http.Client {
	return &http.Client{Timeout: 90 * time.Second, Transport: providers.DebugWrapTransport(nil)}
}

// tokenSource refreshes OAuth access tokens from a stored refresh token.
type tokenSource struct {
	mu           sync.Mutex
	cfg          oauth.Config
	refreshToken string
	accessToken  string
	expiry       time.Time
	hc           *http.Client
}

func newTokenSource(cfg oauth.Config, refreshToken string, hc *http.Client) *tokenSource {
	if hc == nil {
		hc = newHTTPClient()
	} else {
		hc = providers.DebugHTTPClient(hc)
	}
	return &tokenSource{cfg: cfg, refreshToken: refreshToken, hc: hc}
}

// Invalidate forces the next Token call to refresh.
func (t *tokenSource) Invalidate() {
	t.mu.Lock()
	t.accessToken = ""
	t.expiry = time.Time{}
	t.mu.Unlock()
}

// Token returns a cached access token, refreshing it from the stored refresh
// token when empty or within 60 seconds of expiry. Refresh grants are
// serialized by the source mutex and rotated refresh tokens are retained in
// memory for later refreshes.
func (t *tokenSource) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.accessToken != "" && (t.expiry.IsZero() || time.Now().UTC().Add(60*time.Second).Before(t.expiry)) {
		return t.accessToken, nil
	}
	if t.refreshToken == "" {
		return "", fmt.Errorf("%w: no refresh token configured", model.ErrAuth)
	}
	debuglog.Logf("oauth", "token refresh start url=%s", providers.SanitizeURLForLog(t.cfg.TokenURL))
	tok, err := oauth.Refresh(ctx, t.hc, t.cfg, t.refreshToken)
	if err != nil {
		debuglog.Warnf("oauth", "token refresh failed url=%s err=%v", providers.SanitizeURLForLog(t.cfg.TokenURL), err)
		return "", fmt.Errorf("%w: %v", model.ErrAuth, err)
	}
	debuglog.Logf("oauth", "token refresh complete hasRefreshToken=%t expiryPresent=%t", tok.RefreshToken != "", !tok.Expiry.IsZero())
	t.accessToken = tok.AccessToken
	t.expiry = tok.Expiry
	if tok.RefreshToken != "" {
		t.refreshToken = tok.RefreshToken
	}
	return t.accessToken, nil
}

func splitRemote(p string) []string {
	p = model.NormalizePath(p)
	if p == "/" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func guessMime(name, provided string) string {
	if provided != "" {
		return provided
	}
	if mt := mime.TypeByExtension(path.Ext(name)); mt != "" {
		return mt
	}
	return "application/octet-stream"
}

func decodeJSON(resp *http.Response, dst any) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if dst != nil && len(body) > 0 {
		if err := json.Unmarshal(body, dst); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

func readBody(resp *http.Response) string {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return strings.TrimSpace(string(b))
}

// requireFields validates required non-empty config values at construction.
func requireFields(vals map[string]string, keys ...string) error {
	for _, k := range keys {
		if strings.TrimSpace(vals[k]) == "" {
			return fmt.Errorf("%w: missing configuration value %q", model.ErrAuth, k)
		}
	}
	return nil
}

// oauthConfig builds the oauth.Config for a provider.
func buildOAuthConfig(tokenURL, clientID, clientSecret string, scopes []string) oauth.Config {
	return oauth.Config{TokenURL: tokenURL, ClientID: clientID, ClientSecret: clientSecret, Scopes: scopes}
}

var _ = errors.Is
var _ = providers.FieldValue
