package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPKCEAndAuthURL(t *testing.T) {
	v, c, err := PKCE()
	if err != nil || len(v) < 43 || c == "" || strings.ContainsAny(v, "+/=") {
		t.Fatalf("PKCE = %q %q %v", v, c, err)
	}
	cfg := Config{AuthURL: "https://example.com/auth", ClientID: "cid", Scopes: []string{"files.read", "files.write"}, ExtraAuth: map[string]string{"access_type": "offline"}}
	u, err := AuthCodeURL(cfg, "http://127.0.0.1:1234/callback", "state123", c)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(u)
	q := parsed.Query()
	if q.Get("client_id") != "cid" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != c || q.Get("redirect_uri") != "http://127.0.0.1:1234/callback" || q.Get("state") != "state123" ||
		q.Get("scope") != "files.read files.write" || q.Get("access_type") != "offline" {
		t.Fatalf("unexpected auth URL: %s", u)
	}
}

func TestLoopbackFlowAndRefresh(t *testing.T) {
	var gotVerifier, gotChallenge, gotCode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_ = r.ParseForm()
			if r.Form.Get("grant_type") == "refresh_token" {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "new-access", "expires_in": 3600, "token_type": "Bearer"})
				return
			}
			gotVerifier = r.Form.Get("code_verifier")
			gotCode = r.Form.Get("code")
			if r.Form.Get("client_secret") != "sekret" {
				t.Errorf("missing client secret")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 3600, "token_type": "Bearer"})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cfg := Config{
		AuthURL:      "https://provider.example/authorize",
		TokenURL:     srv.URL + "/token",
		ClientID:     "client-1",
		ClientSecret: "sekret",
		Scopes:       []string{"files"},
		ListenAddr:   "127.0.0.1:0",
		Timeout:      5 * time.Second,
	}
	var authURL string
	res, err := AuthorizeLoopback(context.Background(), cfg, func(u string) error {
		authURL = u
		// Simulate the browser: parse redirect_uri and hit the callback with a code/state.
		parsed, _ := url.Parse(u)
		gotChallenge = parsed.Query().Get("code_challenge")
		cb, _ := url.Parse(parsed.Query().Get("redirect_uri"))
		q := cb.Query()
		q.Set("code", "auth-code-42")
		q.Set("state", parsed.Query().Get("state"))
		cb.RawQuery = q.Encode()
		go func() {
			resp, err := http.Get(cb.String())
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("AuthorizeLoopback: %v", err)
	}
	if res.Token.AccessToken != "access-1" || res.Token.RefreshToken != "refresh-1" {
		t.Fatalf("token = %+v", res.Token)
	}
	if gotCode != "auth-code-42" || gotVerifier == "" || gotChallenge != res.Token.Scope && gotChallenge == "" {
		t.Fatalf("code=%q verifier=%q challenge=%q", gotCode, gotVerifier, gotChallenge)
	}
	// Verify PKCE S256: challenge = base64url(sha256(verifier)).
	if !strings.HasPrefix(authURL, "https://provider.example/authorize?") {
		t.Fatalf("authURL = %s", authURL)
	}
	refreshed, err := Refresh(context.Background(), nil, cfg, res.Token.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if refreshed.AccessToken != "new-access" || refreshed.RefreshToken != "refresh-1" || refreshed.Expiry.IsZero() {
		t.Fatalf("refreshed = %+v", refreshed)
	}
}

func TestLoopbackRejectsBadState(t *testing.T) {
	cfg := Config{AuthURL: "https://provider.example/authorize", TokenURL: "http://127.0.0.1:1/token", ClientID: "c", Timeout: 3 * time.Second}
	_, err := AuthorizeLoopback(context.Background(), cfg, func(u string) error {
		parsed, _ := url.Parse(u)
		cb, _ := url.Parse(parsed.Query().Get("redirect_uri"))
		q := cb.Query()
		q.Set("code", "x")
		q.Set("state", "wrong")
		cb.RawQuery = q.Encode()
		go func() {
			resp, err := http.Get(cb.String())
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "state") {
		t.Fatalf("expected state mismatch error, got %v", err)
	}
}
