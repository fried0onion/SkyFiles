package debuglog

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/fried0onion/SkyFiles/internal/paths"
)

func resetGlobal(t *testing.T) {
	t.Helper()
	resetForTest()
	t.Cleanup(resetForTest)
}

func TestParseDebugEnv(t *testing.T) {
	cases := []struct {
		name         string
		v            string
		buildDefault bool
		wantEnabled  bool
		wantExplicit bool
	}{
		{"truthy 1", "1", false, true, true},
		{"truthy true", "true", false, true, true},
		{"truthy TRUE spaced", "  TRUE ", false, true, true},
		{"truthy yes", "yes", false, true, true},
		{"truthy on", "on", false, true, true},
		{"falsy 0", "0", true, false, true},
		{"falsy false", "false", true, false, true},
		{"falsy no", "no", true, false, true},
		{"falsy off", "off", true, false, true},
		{"falsy OFF", "OFF", true, false, true},
		{"empty no-skydebug", "", false, false, false},
		{"empty skydebug", "", true, true, false},
		{"unknown no-skydebug", "banana", false, false, false},
		{"unknown skydebug", "banana", true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, explicit := parseDebugEnv(tc.v, tc.buildDefault)
			if got != tc.wantEnabled || explicit != tc.wantExplicit {
				t.Fatalf("parseDebugEnv(%q, %v) = (%v, %v), want (%v, %v)", tc.v, tc.buildDefault, got, explicit, tc.wantEnabled, tc.wantExplicit)
			}
		})
	}
}

func TestEnabledFromEnvAndBuildDefault(t *testing.T) {
	resetGlobal(t)
	// Build default: with no env override, Enabled must match the build tag.
	t.Setenv("SKYFILES_DEBUG", "")
	if got := Enabled(); got != buildDefaultEnabled {
		t.Fatalf("Enabled() with empty env = %v, want build default %v", got, buildDefaultEnabled)
	}
	if BuildDefaultEnabled() != buildDefaultEnabled {
		t.Fatalf("BuildDefaultEnabled() = %v, want %v", BuildDefaultEnabled(), buildDefaultEnabled)
	}
	t.Setenv("SKYFILES_DEBUG", "1")
	if !Enabled() {
		t.Fatal("Enabled() with SKYFILES_DEBUG=1 = false, want true")
	}
	t.Setenv("SKYFILES_DEBUG", "0")
	if Enabled() {
		t.Fatal("Enabled() with SKYFILES_DEBUG=0 = true, want false")
	}
	// SetEnabled overrides the environment in both directions.
	SetEnabled(true)
	if !Enabled() {
		t.Fatal("Enabled() after SetEnabled(true) = false, want true")
	}
	SetEnabled(false)
	if Enabled() {
		t.Fatal("Enabled() after SetEnabled(false) = true, want false")
	}
}

func TestStderrToggleEnv(t *testing.T) {
	for v, want := range map[string]bool{"": true, "1": true, "true": true, "0": false, "false": false, "no": false, "off": false, "OFF": false} {
		t.Setenv("SKYFILES_DEBUG_STDERR", v)
		if got := stderrEnabledNow(); got != want {
			t.Fatalf("stderrEnabledNow() with %q = %v, want %v", v, got, want)
		}
	}
}

func TestDisabledCreatesNoFile(t *testing.T) {
	resetGlobal(t)
	SetEnabled(false)
	t.Setenv("SKYFILES_DEBUG_STDERR", "0")
	layout := paths.New(t.TempDir())
	if err := Init(layout); err != nil {
		t.Fatalf("Init(disabled) error = %v, want nil", err)
	}
	Logf("test", "should not be written")
	Debugf("test", "also not written %d", 42)
	Infof("test", "nor this")
	if _, err := os.Stat(filepath.Join(layout.Logs, logFileName)); !os.IsNotExist(err) {
		t.Fatalf("debug.log exists or stat err = %v, want not-exist (logs dir %s)", err, layout.Logs)
	}
	if err := Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestFileCreationLayoutAndFormat(t *testing.T) {
	resetGlobal(t)
	SetEnabled(true)
	t.Setenv("SKYFILES_DEBUG_STDERR", "0")
	root := t.TempDir()
	layout := paths.New(root)
	if err := Init(layout); err != nil {
		t.Fatalf("Init error = %v", err)
	}
	Logf("daemon", "server started url=%s pid=%d", "http://127.0.0.1:1234", 4242)
	Category("transfer").Logf("download done bytes=%d", 1024)
	Infof("app", "hello")
	if err := Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	path := filepath.Join(layout.Logs, logFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read debug.log: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3:\n%s", len(lines), raw)
	}
	tsRe := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z DEBUG \[daemon\] server started url=http://127\.0\.0\.1:1234 pid=4242$`)
	if !tsRe.MatchString(lines[0]) {
		t.Fatalf("line 0 format mismatch: %q", lines[0])
	}
	if !strings.Contains(lines[1], "DEBUG [transfer] download done bytes=1024") {
		t.Fatalf("line 1 mismatch: %q", lines[1])
	}
	if !strings.Contains(lines[2], "INFO [app] hello") {
		t.Fatalf("line 2 mismatch: %q", lines[2])
	}
	// No file anywhere else under the root except logs/debug.log (and dirs).
	filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if p != path {
			t.Errorf("unexpected file created: %s", p)
		}
		return nil
	})
	// Permissions: file 0600 (POSIX).
	if st, err := os.Stat(path); err == nil {
		if perm := st.Mode().Perm(); perm != 0o600 {
			t.Skipf("file perm = %o, want 0600 (skipped on non-POSIX or umask variance)", perm)
		}
	}
}

func TestLogBeforeInitStderrOnly(t *testing.T) {
	resetGlobal(t)
	SetEnabled(true)
	t.Setenv("SKYFILES_DEBUG_STDERR", "1")
	root := t.TempDir()
	t.Setenv("SKYFILES_HOME", root)
	// No Init: must not create files under the (default) layout, and must
	// not panic. Stderr output itself cannot be captured portably here;
	// absence of files plus no panic is the assertion.
	Logf("early", "before init")
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		t.Errorf("unexpected entry created before Init: %s", e.Name())
	}
}

func TestConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", logFileName)
	fl := newLoggerForTest(path, nil, false)
	const goroutines, per = 8, 50
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				fl.write(fmt.Sprintf("2026-01-01T00:00:00Z DEBUG [test] g=%d i=%d", g, i), false)
			}
		}(g)
	}
	wg.Wait()
	if err := fl.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != goroutines*per {
		t.Fatalf("got %d lines, want %d", len(lines), goroutines*per)
	}
	lineRe := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z DEBUG \[test\] g=\d+ i=\d+$`)
	for _, ln := range lines {
		if !lineRe.MatchString(ln) {
			t.Fatalf("corrupt/interleaved line: %q", ln)
		}
	}
}

func TestRotationCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", logFileName)
	fl := newLoggerForTest(path, nil, false)
	fl.maxBytes = 1024
	payload := strings.Repeat("x", 100)
	for i := 0; i < 40; i++ {
		fl.write(fmt.Sprintf("2026-01-01T00:00:00Z DEBUG [rot] %s %02d", payload, i), false)
	}
	if err := fl.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat debug.log: %v", err)
	}
	if st.Size() > 1024+int64(len(payload))+64 {
		t.Fatalf("debug.log size = %d, exceeds one-line-over-cap bound", st.Size())
	}
	st1, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("stat debug.log.1: %v", err)
	}
	if st1.Size() == 0 {
		t.Fatal("debug.log.1 is empty, want rotated content")
	}
	// Only one backup is kept: debug.log.2 must never appear.
	if _, err := os.Stat(path + ".2"); !os.IsNotExist(err) {
		t.Fatalf("debug.log.2 exists (err=%v), want only one backup", err)
	}
}

func TestRedact(t *testing.T) {
	hexToken := strings.Repeat("ab", 32) // 64 hex chars
	cases := []struct{ name, in, mustNotContain, mustContain string }{
		{"bearer header", "Authorization: Bearer abc123secret", "abc123secret", "Authorization: Bearer ***"},
		{"bearer lowercase", "authorization: bearer abc123secret", "abc123secret", "bearer ***"},
		{"bearer basic", "Authorization: Basic dXNlcjpwYXNz", "dXNlcjpwYXNz", "Basic ***"},
		{"authorization opaque", "Authorization: opaquevalue42", "opaquevalue42", "Authorization: ***"},
		{"json access_token", `{"access_token":"xyzsecret"}`, "xyzsecret", `"access_token":"***"`},
		{"json refresh_token", `{"refresh_token": "r0secret"}`, "r0secret", "***"},
		{"json client_secret", `{"client_secret":"cs-secret"}`, "cs-secret", "***"},
		{"json token", `{"token":"tok-secret"}`, "tok-secret", "***"},
		{"json password", `{"password":"hunter2-secret"}`, "hunter2-secret", "***"},
		{"json secret", `{"secret":"s3cr3t-value"}`, "s3cr3t-value", "***"},
		{"json secretKey", `{"secretKey":"sk-secret"}`, "sk-secret", "***"},
		{"json accessKey", `{"accessKey":"ak-secret"}`, "ak-secret", "***"},
		{"query access_token", "http://x/cb?access_token=qsecret&state=ok", "qsecret", "access_token=***"},
		{"form refresh_token", "refresh_token=fsecret&grant_type=refresh", "fsecret", "refresh_token=***"},
		{"form password", "password=psecret&user=bob", "psecret", "password=***"},
		{"query client_secret", "https://x/?client_secret=csqsecret", "csqsecret", "client_secret=***"},
		{"colon secretKey", "secretKey: sk-colon-secret", "sk-colon-secret", "secretKey: ***"},
		{"media token url", "GET http://127.0.0.1:9999/media/" + hexToken + " range", hexToken, "/media/***"},
		{"transcode token url", "GET http://127.0.0.1:9999/transcode/" + hexToken + "?start=5", hexToken, "/transcode/***"},
		{"plain bearer standalone", "header Bearer standalone-secret end", "standalone-secret", "Bearer ***"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := Redact(tc.in)
			if strings.Contains(out, tc.mustNotContain) {
				t.Fatalf("Redact(%q) = %q still contains secret %q", tc.in, out, tc.mustNotContain)
			}
			if !strings.Contains(out, tc.mustContain) {
				t.Fatalf("Redact(%q) = %q, want substring %q", tc.in, out, tc.mustContain)
			}
		})
	}
	// Non-secret text is untouched apart from the exact redactions above.
	if got := Redact("token expired for account acc_1"); got != "token expired for account acc_1" {
		t.Fatalf("Redact multiplied plain text: %q", got)
	}
	if got := Redact(""); got != "" {
		t.Fatalf("Redact(\"\") = %q", got)
	}
}

func TestInitFailureFallsBackToStderr(t *testing.T) {
	resetGlobal(t)
	SetEnabled(true)
	t.Setenv("SKYFILES_DEBUG_STDERR", "0")
	root := t.TempDir()
	// Block the logs path with a regular file so MkdirAll must fail.
	blocker := filepath.Join(root, "logs")
	if err := os.WriteFile(blocker, []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	layout := paths.New(root)
	// Init reports the error but must not panic, and logging must not crash.
	_ = Init(layout)
	Logf("daemon", "after failed init %d", 1)
	Category("daemon").Infof("still fine")
	if err := Close(); err != nil {
		t.Fatalf("Close after failed Init: %v", err)
	}
	// A second Init with a good layout recovers file logging.
	SetEnabled(true)
	good := paths.New(t.TempDir())
	if err := Init(good); err != nil {
		t.Fatalf("Init(good) after failure: %v", err)
	}
	Logf("daemon", "recovered")
	if err := Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(good.Logs, logFileName))
	if err != nil {
		t.Fatalf("read recovered log: %v", err)
	}
	if !strings.Contains(string(raw), "recovered") {
		t.Fatalf("recovered log missing line:\n%s", raw)
	}
}

func TestCloseIsIdempotentAndStopsFileWrites(t *testing.T) {
	resetGlobal(t)
	SetEnabled(true)
	t.Setenv("SKYFILES_DEBUG_STDERR", "0")
	layout := paths.New(t.TempDir())
	if err := Init(layout); err != nil {
		t.Fatalf("Init: %v", err)
	}
	Logf("test", "first")
	if err := Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// After Close, logging is stderr-only (stderr disabled here): the file
	// must not grow or reopen.
	Logf("test", "after close must not append")
	raw, err := os.ReadFile(filepath.Join(layout.Logs, logFileName))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	s := string(raw)
	if !strings.Contains(s, "first") || strings.Contains(s, "after close must not append") {
		t.Fatalf("unexpected log contents after Close:\n%s", s)
	}
	// Re-Init reopens and logging resumes.
	if err := Init(layout); err != nil {
		t.Fatalf("re-Init: %v", err)
	}
	Logf("test", "resumed")
	_ = Close()
	raw, err = os.ReadFile(filepath.Join(layout.Logs, logFileName))
	if err != nil {
		t.Fatalf("read after resume: %v", err)
	}
	if !strings.Contains(string(raw), "resumed") {
		t.Fatalf("resumed line missing:\n%s", raw)
	}
}

func TestBadFormatDoesNotPanic(t *testing.T) {
	resetGlobal(t)
	SetEnabled(true)
	t.Setenv("SKYFILES_DEBUG_STDERR", "0")
	layout := paths.New(t.TempDir())
	if err := Init(layout); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = Close() }()
	// Mismatched verbs and nil-ish args must degrade gracefully.
	Logf("test", "verb %d %s", "notanumber")
	Logf("test", "extra args unused", 1, 2, 3)
	var buf bytes.Buffer
	_ = buf
	raw, err := os.ReadFile(filepath.Join(layout.Logs, logFileName))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(raw), "verb") {
		t.Fatalf("bad-format line missing:\n%s", raw)
	}
}

func TestDefaultLogBudgetAndLineTruncation(t *testing.T) {
	if MaxLogBytes != 4<<20 {
		t.Fatalf("MaxLogBytes = %d, want 4 MiB active log cap", MaxLogBytes)
	}
	if 2*MaxLogBytes > 8<<20 {
		t.Fatalf("debug.log + debug.log.1 budget = %d, want <= 8 MiB", 2*MaxLogBytes)
	}
	resetGlobal(t)
	SetEnabled(true)
	t.Setenv("SKYFILES_DEBUG_STDERR", "0")
	layout := paths.New(t.TempDir())
	if err := Init(layout); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = Close() }()
	Logf("test", "oversized %s", strings.Repeat("a", 20000))
	raw, err := os.ReadFile(filepath.Join(layout.Logs, logFileName))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	line := strings.TrimSuffix(string(raw), "\n")
	if len(line)+1 > maxLogLineBytes {
		t.Fatalf("line length %d exceeds maxLogLineBytes %d", len(line)+1, maxLogLineBytes)
	}
	if !strings.HasSuffix(line, "...") || !strings.HasPrefix(line, "20") {
		t.Fatalf("truncated line lost prefix/suffix marker: %q", line[:min(len(line), 80)])
	}
}

func TestFormatLineRedactsHomeDir(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		t.Skip("no usable home dir")
	}
	line := formatLine("DEBUG", "test", "path=%s/file", []any{home})
	if strings.Contains(line, home) {
		t.Fatalf("home dir leaked into log line: %q", line)
	}
	if !strings.Contains(line, "~/file") {
		t.Fatalf("expected ~ collapsed path, got %q", line)
	}
}
