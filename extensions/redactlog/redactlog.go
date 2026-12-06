// Package redactlog is the built-in "log" extension (db-dev's logx): the
// application's log lines written to a file with credentials redacted, rotated
// by size. It receives every line the host logs through the log-sink
// extension point; the console output is untouched.
//
// A log is read by people and pasted into bug reports, so a connection string
// with its password in it must never reach the file.
package redactlog

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/redact-log.json).
const (
	ID           = "com.bengz.ext.redact-log"
	EntrypointID = "redact-log"
	fileName     = "app.log"
)

// MaxBytes is when the log is rotated: the file becomes .1 (one generation is
// kept) and a new one starts. A variable only so a test can lower it.
var MaxBytes int64 = 5 << 20

// timeFormat is the log file's line prefix.
const timeFormat = "2006-01-02 15:04:05"

// credRe matches the password of scheme://user:pass@host. A password is the
// run of non-blank characters before an "@". One that itself contains an
// unencoded "@" is ambiguous in text and is not recognised; drivers
// URL-encode such a password, and an encoded one is matched.
var credRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://[^\s:@/]+:)([^\s@/]+)(@)`)

// kvRe matches key=value and "key": "value" pairs whose key names a secret.
var kvRe = regexp.MustCompile(`(?i)(password|passwd|pass|pwd|token|secret|api[_-]?key|passphrase|credential[s]?)("?\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;)]+)`)

// Redact removes the credentials of one line: URL passwords and the values of
// secret-named keys. Anything else is left as written.
func Redact(s string) string {
	s = credRe.ReplaceAllString(s, "${1}[redacted]${3}")
	return kvRe.ReplaceAllStringFunc(s, func(m string) string {
		groups := kvRe.FindStringSubmatch(m)
		return replaceSecret(groups)
	})
}

// replaceSecret keeps a quoted value's quotes, so the line still parses.
func replaceSecret(m []string) string {
	v := m[3]
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return m[1] + m[2] + string(v[0]) + "[redacted]" + string(v[0])
	}
	return m[1] + m[2] + "[redacted]"
}

// Logger is the extension object. It implements hostapi.LogTee.
type Logger struct {
	host hostapi.Host
	mu   sync.Mutex
	stop func()
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Logger { return &Logger{host: host} }

// Start attaches to the host's log. Called on enable.
func (l *Logger) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stop != nil {
		return
	}
	l.stop = l.host.AttachLog(l)
}

// Stop detaches. Called on disable.
func (l *Logger) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stop != nil {
		l.stop()
		l.stop = nil
	}
}

func (l *Logger) path() string { return l.host.DataPath(ID, fileName) }

// WriteLog implements hostapi.LogTee.
func (l *Logger) WriteLog(level, message string) {
	p := l.path()
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if info, err := os.Stat(p); err == nil && info.Size() > MaxBytes {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s %s %s\n", time.Now().Format(timeFormat), level, Redact(message))
}

// Tail returns the last n lines of the log, redacted on write already. It is
// what a settings screen shows and what an export contains.
func (l *Logger) Tail(n int) []string {
	b, err := os.ReadFile(l.path())
	if err != nil {
		return []string{}
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// Export returns the log as text (ADR-001 R10).
func (l *Logger) Export() (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, err := os.ReadFile(l.path())
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(b), err
}
