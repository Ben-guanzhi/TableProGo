package redactlog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

type fakeHost struct {
	hostapi.Base
	dir  string
	tees []hostapi.LogTee
	mu   sync.Mutex
}

func (h *fakeHost) DataPath(extensionID, name string) string {
	return filepath.Join(h.dir, extensionID, name)
}
func (h *fakeHost) AttachLog(s hostapi.LogTee) func() {
	h.mu.Lock()
	h.tees = append(h.tees, s)
	h.mu.Unlock()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			h.mu.Lock()
			for i, t := range h.tees {
				if t == s {
					h.tees = append(h.tees[:i], h.tees[i+1:]...)
					break
				}
			}
			h.mu.Unlock()
		})
	}
	return stop
}

func (h *fakeHost) emit(msg string) {
	h.mu.Lock()
	tees := append([]hostapi.LogTee(nil), h.tees...)
	h.mu.Unlock()
	for _, t := range tees {
		t.WriteLog("info", msg)
	}
}

func newLogger(t *testing.T) (*Logger, *fakeHost) {
	t.Helper()
	h := &fakeHost{dir: t.TempDir()}
	l := New(h)
	l.Start()
	t.Cleanup(l.Stop)
	return l, h
}

func TestRedactRemovesURLPasswordsAndSecretValues(t *testing.T) {
	cases := map[string]string{
		"open postgres://user:s3cret@db.example.com/app":    "open postgres://user:[redacted]@db.example.com/app",
		"mysql://root:p%40ss%2Fw0rd@10.0.0.1/db":            "mysql://root:[redacted]@10.0.0.1/db",
		`password=hunter2 user=bob`:                         `password=[redacted] user=bob`,
		`"apiKey": "abc123"`:                                `"apiKey": "[redacted]"`,
		`ssh -i key (passphrase: 'open sesame')`:            `ssh -i key (passphrase: '[redacted]')`,
		"token=abc;host=db":                                 "token=[redacted];host=db",
		"connect 10.0.0.1:5432 as bob (no credential here)": "connect 10.0.0.1:5432 as bob (no credential here)",
		"https://example.com/path?x=1":                      "https://example.com/path?x=1",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLogLinesAreWrittenRedactedAndTimestamped(t *testing.T) {
	l, h := newLogger(t)
	h.emit("connect postgres://app:s3cret@db/prod failed")

	lines := l.Tail(0)
	if len(lines) != 1 {
		t.Fatalf("%d lines written, want 1", len(lines))
	}
	if strings.Contains(lines[0], "s3cret") || !strings.Contains(lines[0], "[redacted]") {
		t.Errorf("the file holds the credential: %q", lines[0])
	}
	if _, err := time.Parse(timeFormat, strings.Join(strings.SplitN(lines[0], " ", 3)[:2], " ")); err != nil {
		t.Errorf("a line does not start with a timestamp: %q", lines[0])
	}
	out, err := l.Export()
	if err != nil || !strings.Contains(out, "[redacted]") {
		t.Errorf("export = %q, %v", out, err)
	}
}

func TestStopDetachesFromTheHostLog(t *testing.T) {
	l, h := newLogger(t)
	h.emit("one")
	l.Stop()
	h.emit("two")
	if got := len(l.Tail(0)); got != 1 {
		t.Errorf("%d lines after Stop, want 1: a disabled log extension records nothing", got)
	}
	l.Start()
	h.emit("three")
	if got := len(l.Tail(0)); got != 2 {
		t.Errorf("%d lines after restart, want 2", got)
	}
}

func TestTailReturnsTheLastLines(t *testing.T) {
	l, h := newLogger(t)
	for i := 0; i < 5; i++ {
		h.emit("line")
	}
	if got := l.Tail(2); len(got) != 2 || len(l.Tail(0)) != 5 {
		t.Errorf("Tail(2) = %d lines, Tail(0) = %d", len(got), len(l.Tail(0)))
	}
}

func TestLogRotatesPastTheLimit(t *testing.T) {
	l, h := newLogger(t)
	MaxBytes = 300
	t.Cleanup(func() { MaxBytes = 5 << 20 })
	for i := 0; i < 20; i++ {
		h.emit(strings.Repeat("x", 40))
	}
	if _, err := os.Stat(l.path() + ".1"); err != nil {
		t.Errorf("no rotated generation: %v", err)
	}
}
