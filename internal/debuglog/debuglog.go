// Package debuglog provides the opt-in SkyFiles debug logging facility.
//
// Debug logging is enabled when the SKYFILES_DEBUG environment variable is
// truthy (1, true, yes, on), or in binaries built with the skydebug build
// tag unless SKYFILES_DEBUG is explicitly falsy (0, false, no, off). SetEnabled
// overrides both for tests and embedders. When enabled, lines are appended to
// <data root>/logs/debug.log (creating directories with mode 0700 and the
// file with mode 0600; the file rotates to debug.log.1 past 4 MiB, keeping
// one backup, so the paired files are bounded at roughly 8 MiB total even in
// verbose debug builds) and also written to stderr unless SKYFILES_DEBUG_STDERR
// is 0/false/no/off. Individual log lines are capped at 4 KiB.
//
// Call Init early (daemon Server.Start and the Wails main) with the data-root
// layout; Close on shutdown. Before Init, Logf writes only to stderr when
// enabled and never touches the filesystem. After Close, Logf likewise
// writes only to stderr and does not reopen the file until Init is called
// again. Logging must never panic or fail application startup: if the log
// file cannot be opened, Init returns an error for visibility but logging
// falls back to stderr (reported once) and callers should ignore the error
// rather than aborting startup. Every message passes through Redact before
// it is written.
package debuglog

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fried0onion/SkyFiles/internal/paths"
)

// MaxLogBytes is the size at which debug.log rotates to debug.log.1.
//
// With one backup retained, debug.log + debug.log.1 are bounded at roughly
// 2*MaxLogBytes (8 MiB). The auto-spawned daemon.log is separately capped at
// 2 MiB total (1 MiB + one backup), keeping the total logs directory near
// 10 MiB even in debug builds that default to verbose logging.
const MaxLogBytes int64 = 4 << 20

const (
	logFileName = "debug.log"
	// maxLogLineBytes bounds a single formatted line (including the trailing
	// newline) so an unexpectedly huge argument cannot overrun the rotation cap.
	maxLogLineBytes = 4 << 10
)

// truthyEnvValues are SKYFILES_DEBUG values that enable logging.
var truthyEnvValues = map[string]bool{"1": true, "true": true, "yes": true, "on": true}

// falsyEnvValues are values that explicitly disable logging even in
// skydebug builds, and disable stderr mirroring via SKYFILES_DEBUG_STDERR.
var falsyEnvValues = map[string]bool{"0": true, "false": true, "no": true, "off": true}

// parseDebugEnv resolves the SKYFILES_DEBUG value v against the build-tag
// default. The second result reports whether v explicitly enabled or
// disabled logging (truthy or falsy); unrecognized values are not explicit.
func parseDebugEnv(v string, buildDefault bool) (enabled bool, explicit bool) {
	norm := strings.ToLower(strings.TrimSpace(v))
	if truthyEnvValues[norm] {
		return true, true
	}
	if falsyEnvValues[norm] {
		return false, true
	}
	return buildDefault, false
}

// envEnabled reports debug enablement from the environment and build tag.
func envEnabled() bool {
	enabled, _ := parseDebugEnv(os.Getenv("SKYFILES_DEBUG"), buildDefaultEnabled)
	return enabled
}

// stderrEnabledNow reports whether lines should also be mirrored to stderr.
func stderrEnabledNow() bool {
	norm := strings.ToLower(strings.TrimSpace(os.Getenv("SKYFILES_DEBUG_STDERR")))
	return !falsyEnvValues[norm]
}

// BuildDefaultEnabled reports whether this binary enables debug logging by
// default because it was built with the skydebug build tag.
func BuildDefaultEnabled() bool { return buildDefaultEnabled }

// globalState is the process-wide logger state guarded by mu. The fileLogger
// has its own mutex for writes; globalMu only guards pointer swaps.
type globalState struct {
	mu        sync.Mutex
	override  *bool
	current   *fileLogger
	layout    paths.Layout
	hasLayout bool
	closed    bool
}

var global globalState

// Enabled reports whether debug logging is currently enabled. An explicit
// SetEnabled call wins; otherwise SKYFILES_DEBUG and the skydebug build tag
// decide (see the package documentation).
func Enabled() bool {
	global.mu.Lock()
	override := global.override
	global.mu.Unlock()
	if override != nil {
		return *override
	}
	return envEnabled()
}

// SetEnabled forces debug logging on or off, overriding the environment and
// build-tag defaults. It is intended for tests and embedders.
func SetEnabled(v bool) {
	global.mu.Lock()
	global.override = &v
	global.mu.Unlock()
}

// resetForTest clears the override and any initialized file logger. Used by
// package tests; not part of the public API.
func resetForTest() {
	global.mu.Lock()
	current := global.current
	global.current = nil
	global.override = nil
	global.hasLayout = false
	global.closed = false
	global.layout = paths.Layout{}
	global.mu.Unlock()
	if current != nil {
		_ = current.close()
	}
}

// Init selects the log file <layout.Logs>/debug.log and, when logging is
// enabled, opens it (append mode, 0600; parent directories 0700). When
// logging is disabled Init only records the layout and creates nothing, so
// enabling logging later (SetEnabled) still finds the right file lazily.
//
// Init returns an error only when the log file cannot be created or opened;
// the failure is also reported once to stderr and logging continues
// stderr-only. Callers must not treat an Init error as fatal to startup. A
// zero layout resolves via paths.New(layout.Root), which for an empty root
// is the OS default layout. Init is safe to call repeatedly: re-initializing
// with a different logs directory closes the previous file.
func Init(layout paths.Layout) error {
	if layout.Logs == "" {
		layout = paths.New(layout.Root)
	}
	path := filepath.Join(layout.Logs, logFileName)

	global.mu.Lock()
	if global.current != nil && global.current.path != path {
		old := global.current
		global.current = nil
		global.mu.Unlock()
		_ = old.close()
		global.mu.Lock()
	}
	global.layout = layout
	global.hasLayout = true
	global.closed = false
	if global.current == nil {
		global.current = newFileLogger(path)
	}
	fl := global.current
	global.mu.Unlock()

	if !Enabled() {
		return nil
	}
	if err := fl.open(); err != nil {
		fl.mu.Lock()
		warned := fl.warned
		fl.warned = true
		fl.mu.Unlock()
		if !warned {
			fmt.Fprintf(os.Stderr, "skyfiles: debug log unavailable at %s: %v (continuing with stderr logging only)\n", path, err)
		}
		return fmt.Errorf("debuglog: open %s: %w", path, err)
	}
	return nil
}

// Close closes the log file, if any. It is idempotent. After Close, Logf
// writes only to stderr (when enabled) until Init is called again.
func Close() error {
	global.mu.Lock()
	fl := global.current
	global.closed = true
	global.mu.Unlock()
	if fl == nil {
		return nil
	}
	return fl.close()
}

// Logger is a category-bound logger obtained from Category.
type Logger struct {
	category string
}

// Category returns a Logger that tags every line with name.
func Category(name string) *Logger {
	return &Logger{category: cleanCategory(name)}
}

// Logf writes a DEBUG line under the logger's category.
func (l *Logger) Logf(format string, args ...any) { logLine("DEBUG", l.category, format, args) }

// Debugf is an alias for Logf on a category logger.
func (l *Logger) Debugf(format string, args ...any) { l.Logf(format, args...) }

// Infof writes an INFO line under the logger's category.
func (l *Logger) Infof(format string, args ...any) { logLine("INFO", l.category, format, args) }

// Warnf writes a WARN line under the logger's category.
func (l *Logger) Warnf(format string, args ...any) { logLine("WARN", l.category, format, args) }

// Logf writes a DEBUG line in category. See the package documentation for
// enablement, output locations and fallback behavior.
func Logf(category, format string, args ...any) { logLine("DEBUG", category, format, args) }

// Debugf writes a DEBUG line in category; it is identical to Logf.
func Debugf(category, format string, args ...any) { logLine("DEBUG", category, format, args) }

// Infof writes an INFO line in category.
func Infof(category, format string, args ...any) { logLine("INFO", category, format, args) }

// Warnf writes a WARN line in category.
func Warnf(category, format string, args ...any) { logLine("WARN", category, format, args) }

// cleanCategory normalizes a category name for use inside [brackets].
func cleanCategory(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '[' || r == ']' || r == '\n' || r == '\r':
			return ' '
		default:
			return r
		}
	}, name)
	if name == "" {
		return "app"
	}
	return name
}

// formatLine builds one log line: an RFC3339 UTC timestamp, level, category
// and the redacted, single-line message.
func formatLine(level, category, format string, args []any) (line string) {
	defer func() {
		if recover() != nil {
			line = level + " [" + cleanCategory(category) + "] (unformattable log message)"
		}
	}()
	msg := fmt.Sprintf(format, args...)
	msg = Redact(msg)
	// Collapse the user's home directory to "~" so shared debug logs do
	// not disclose the account name / full local path prefix.
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
		msg = strings.ReplaceAll(msg, home, "~")
		if slashHome := filepath.ToSlash(home); slashHome != home {
			msg = strings.ReplaceAll(msg, slashHome, "~")
		}
	}
	msg = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(msg)
	ts := time.Now().UTC().Format(time.RFC3339)
	return ts + " " + level + " [" + cleanCategory(category) + "] " + msg
}

// logLine is the shared write path. It never panics: disabled logging is a
// no-op, and every failure beyond that degrades to stderr (or nothing).
func logLine(level, category, format string, args []any) {
	defer func() { _ = recover() }()
	if !Enabled() {
		return
	}
	line := formatLine(level, category, format, args)

	global.mu.Lock()
	fl := global.current
	closed := global.closed
	global.mu.Unlock()

	stderrOn := stderrEnabledNow()
	if fl == nil || closed {
		// No Init yet (or after Close): stderr only, no filesystem access.
		if stderrOn {
			fmt.Fprintln(os.Stderr, line)
		}
		return
	}
	fl.write(line, stderrOn)
}

// fileLogger appends lines to one debug.log file with size-based rotation.
// It is safe for concurrent use.
type fileLogger struct {
	mu            sync.Mutex
	path          string
	maxBytes      int64
	file          *os.File
	size          int64
	stderr        io.Writer
	stderrEnabled func() bool
	warned        bool
	openErr       error
	disableStderr bool
}

// newFileLogger builds a logger for path with the default rotation cap.
// The file is opened lazily on first use (or eagerly by Init when enabled).
func newFileLogger(path string) *fileLogger {
	return &fileLogger{path: path, maxBytes: MaxLogBytes, stderr: os.Stderr}
}

// newLoggerForTest builds a fileLogger writing to stderrDest (possibly nil
// for no stderr) with an explicit stderr toggle. Used by package tests.
func newLoggerForTest(path string, stderrDest io.Writer, stderrOn bool) *fileLogger {
	fl := &fileLogger{path: path, maxBytes: MaxLogBytes, stderr: stderrDest}
	fl.stderrEnabled = func() bool { return stderrOn }
	if stderrDest == nil {
		fl.disableStderr = true
	}
	return fl
}

// open creates the parent directory (0700) and opens the log file (0600) in
// append mode, remembering its current size for rotation decisions.
// Reopening an already-open logger is a no-op success.
func (fl *fileLogger) open() error {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	return fl.openLocked()
}

func (fl *fileLogger) openLocked() error {
	if fl.file != nil {
		return nil
	}
	dir := filepath.Dir(fl.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fl.openErr = err
		return err
	}
	f, err := os.OpenFile(fl.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fl.openErr = err
		return err
	}
	_ = f.Chmod(0o600)
	var size int64
	if st, err := f.Stat(); err == nil {
		size = st.Size()
	}
	fl.file = f
	fl.size = size
	fl.openErr = nil
	return nil
}

// write appends line to the file (opening/rotating as needed) and mirrors it
// to stderr when stderrOn is true. File failure degrades to stderr with a
// single warning; write never panics.
func (fl *fileLogger) write(line string, stderrOn bool) {
	fl.mu.Lock()
	if fl.file == nil {
		if err := fl.openLocked(); err != nil && !fl.warned {
			fl.warned = true
			fl.stderrLocked(fmt.Sprintf("skyfiles: debug log unavailable at %s: %v (continuing with stderr logging only)", fl.path, err), true)
		}
	}
	if fl.file != nil {
		data := []byte(line + "\n")
		if len(data) > maxLogLineBytes {
			// Keep the beginning of the line (timestamp, level, category) and
			// mark the truncation; this also keeps rotation bounds strict.
			data = append([]byte(line[:maxLogLineBytes-len("...\n")]), []byte("...\n")...)
		}
		if fl.size > 0 && fl.size+int64(len(data)) > fl.maxBytes {
			fl.rotateLocked()
		}
		if fl.file != nil {
			if n, err := fl.file.Write(data); err == nil {
				fl.size += int64(n)
			} else if !fl.warned {
				fl.warned = true
				fl.stderrLocked(fmt.Sprintf("skyfiles: debug log write failed for %s: %v", fl.path, err), true)
			}
		}
	}
	stderrDestOn := stderrOn
	if fl.stderrEnabled != nil {
		stderrDestOn = fl.stderrEnabled()
	}
	if fl.disableStderr {
		stderrDestOn = false
	}
	fl.mu.Unlock()
	if stderrDestOn {
		fl.stderrLocked(line, false)
	}
}

// stderrLocked writes one line to the configured stderr sink. force bypasses
// the disableStderr flag (used for the one-time unavailable warning, which
// must reach a human even when mirroring is off). The caller may or may not
// hold fl.mu; the sink write itself is serialized by the caller holding it
// or by being called after unlock for mirrored lines.
func (fl *fileLogger) stderrLocked(line string, force bool) {
	if fl.stderr == nil {
		return
	}
	if fl.disableStderr && !force {
		return
	}
	fmt.Fprintln(fl.stderr, line)
}

// rotateLocked moves debug.log to debug.log.1 (replacing any previous
// backup) and opens a fresh file. On failure the logger keeps the old file
// open where possible so logging can continue.
func (fl *fileLogger) rotateLocked() {
	if fl.file != nil {
		_ = fl.file.Close()
		fl.file = nil
	}
	rotated := fl.path + ".1"
	_ = os.Remove(rotated)
	if err := os.Rename(fl.path, rotated); err != nil {
		// Nothing sensible to preserve; reopen (append) below.
		fl.warnOnceLocked(fmt.Sprintf("skyfiles: debug log rotation failed for %s: %v", fl.path, err))
	}
	fl.size = 0
	if err := fl.openLocked(); err != nil {
		fl.warnOnceLocked(fmt.Sprintf("skyfiles: debug log reopen after rotation failed for %s: %v", fl.path, err))
	}
}

func (fl *fileLogger) warnOnceLocked(msg string) {
	if fl.warned {
		return
	}
	fl.warned = true
	fl.stderrLocked(msg, true)
}

// close closes the underlying file. It is idempotent; later writes reopen
// lazily unless the global logger was closed via Close (guarded globally).
func (fl *fileLogger) close() error {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	if fl.file == nil {
		return nil
	}
	err := fl.file.Close()
	fl.file = nil
	fl.size = 0
	return err
}
