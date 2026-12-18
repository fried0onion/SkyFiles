package providers

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fried0onion/SkyFiles/internal/debuglog"
)

// SanitizeURLForLog reduces raw to scheme://host/path for debug logging:
// userinfo, query (including pre-signed-URL signatures and upload-session
// identifiers), and fragments are dropped entirely, and the result passes
// through debuglog.Redact. It never returns the query string.
func SanitizeURLForLog(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<invalid-url>"
	}
	out := u.Scheme + "://" + u.Host + u.EscapedPath()
	return debuglog.Redact(out)
}

// DebugWrapTransport wraps base (http.DefaultTransport when nil) so that,
// when debug logging is enabled, every HTTP attempt is logged with method,
// sanitized URL, status, and duration. Retried requests produce one line per
// attempt. Wrapping an already-wrapped transport is a no-op. When debug
// logging is disabled the wrapper is a transparent pass-through. Request
// bodies, headers (including Authorization), and response bodies are never
// logged.
func DebugWrapTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if _, ok := base.(*debugTransport); ok {
		return base
	}
	return &debugTransport{base: base}
}

// DebugHTTPClient returns a shallow copy of c whose Transport is wrapped by
// DebugWrapTransport. A nil c yields a client with the default transport.
func DebugHTTPClient(c *http.Client) *http.Client {
	if c == nil {
		return &http.Client{Transport: DebugWrapTransport(nil)}
	}
	out := *c
	out.Transport = DebugWrapTransport(c.Transport)
	return &out
}

type debugTransport struct{ base http.RoundTripper }

// RoundTrip implements http.RoundTripper with opt-in debug logging.
func (t *debugTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if !debuglog.Enabled() {
		return base.RoundTrip(req)
	}
	started := time.Now()
	rawURL := ""
	host := ""
	if req.URL != nil {
		rawURL = req.URL.String()
		host = req.URL.Host
	}
	resp, err := base.RoundTrip(req)
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	errText := ""
	if err != nil {
		// url.Error embeds the full request URL (query included); replace
		// it with the sanitized form before the line is redacted/logged.
		errText = err.Error()
		if rawURL != "" {
			errText = strings.ReplaceAll(errText, rawURL, SanitizeURLForLog(rawURL))
		}
	}
	debuglog.Logf("http", "request method=%s host=%s url=%s status=%d durationMs=%d err=%s", req.Method, host, SanitizeURLForLog(rawURL), status, time.Since(started).Milliseconds(), errText)
	return resp, err
}
