package writeaudit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fakeHost is the slice of hostapi.Host the auditor uses: a data directory and
// the statement subscription.
type fakeHost struct {
	hostapi.Base
	dir   string
	mu    sync.Mutex
	sinks map[hostapi.StatementSink]bool
	conns map[string]hostapi.Connection
	logs  []string
}

func newFakeHost(t *testing.T) *fakeHost {
	return &fakeHost{
		dir:   t.TempDir(),
		sinks: map[hostapi.StatementSink]bool{},
		conns: map[string]hostapi.Connection{"c1": {ID: "c1", Name: "prod", Type: "mysql"}},
	}
}

// DataPath mirrors the contract: "" when the host offers no directory.
func (h *fakeHost) DataPath(extensionID, name string) string {
	if h.dir == "" {
		return ""
	}
	return filepath.Join(h.dir, extensionID, name)
}
func (h *fakeHost) WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
func (h *fakeHost) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
func (h *fakeHost) ObserveStatements(s hostapi.StatementSink) func() {
	h.mu.Lock()
	h.sinks[s] = true
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.sinks, s)
			h.mu.Unlock()
		})
	}
}
func (h *fakeHost) Connection(id string) (hostapi.Connection, error) {
	c, ok := h.conns[id]
	if !ok {
		return hostapi.Connection{}, os.ErrNotExist
	}
	return c, nil
}
func (h *fakeHost) Logf(format string, args ...any) {
	h.logs = append(h.logs, strings.TrimSpace(format))
}

// emit delivers a statement to every subscribed sink, as the host does.
func (h *fakeHost) emit(sql string, affected int64, errMsg, source string) {
	h.mu.Lock()
	sinks := make([]hostapi.StatementSink, 0, len(h.sinks))
	for s := range h.sinks {
		sinks = append(sinks, s)
	}
	h.mu.Unlock()
	for _, s := range sinks {
		s.OnStatement(hostapi.StatementEvent{
			ConnID: "c1", Database: "shop", SQL: sql, Affected: affected,
			Duration: 12 * time.Millisecond, Error: errMsg, Source: source,
		})
	}
}

func newAuditor(t *testing.T) (*Auditor, *fakeHost) {
	t.Helper()
	h := newFakeHost(t)
	a := New(h)
	a.Start()
	t.Cleanup(a.Stop)
	return a, h
}

func TestOnlyWritesAreAudited(t *testing.T) {
	a, h := newAuditor(t)
	h.emit("SELECT * FROM orders", 0, "", "")
	h.emit("-- just a comment\nSELECT 1", 0, "", "")
	h.emit("INSERT INTO orders(id) VALUES (1)", 1, "", "")
	h.emit("UPDATE orders SET paid = 1 WHERE id = 2", 1, "", "")
	h.emit("DELETE FROM orders", 0, "blocked by safe mode", "")
	h.emit("DROP TABLE orders", 0, "", "mcp")

	got := a.Recent(0)
	if len(got) != 4 {
		t.Fatalf("audited %d statements, want 4 (the two reads are not)", len(got))
	}
	if got[0].Kind != "write" || got[0].Affected != 1 || !got[0].OK {
		t.Errorf("insert = %+v", got[0])
	}
	if got[2].OK || got[2].Error != "blocked by safe mode" || got[2].Kind != "destructive" {
		t.Errorf("unbounded delete = %+v", got[2])
	}
	if got[3].Source != "mcp" || got[3].Connection != "prod" || got[3].ConnID != "c1" {
		t.Errorf("drop from mcp = %+v", got[3])
	}
}

func TestStatementHeadIsCollapsedAndBounded(t *testing.T) {
	long := "INSERT INTO t VALUES (" + strings.Repeat("x", 500) + ")"
	h := head("  INSERT\n\tINTO t\n   VALUES (1)  ")
	if h != "INSERT INTO t VALUES (1)" {
		t.Errorf("head = %q", h)
	}
	if got := []rune(head(long)); len(got) != headRunes+1 || got[headRunes] != '…' {
		t.Errorf("a long statement keeps %d runes, want %d and an ellipsis", len(got), headRunes)
	}
}

func TestStopEndsTheSubscription(t *testing.T) {
	a, h := newAuditor(t)
	h.emit("INSERT INTO t VALUES (1)", 1, "", "")
	a.Stop()
	h.emit("INSERT INTO t VALUES (2)", 1, "", "")

	if got := len(a.Recent(0)); got != 1 {
		t.Fatalf("%d entries after Stop, want 1: a stopped audit must record nothing", got)
	}
	// Stopping twice is harmless, and Start subscribes again.
	a.Stop()
	a.Start()
	h.emit("INSERT INTO t VALUES (3)", 1, "", "")
	if got := len(a.Recent(0)); got != 2 {
		t.Errorf("%d entries after restart, want 2", got)
	}
}

func TestRecentReturnsTheTailAndSkipsDamagedLines(t *testing.T) {
	a, h := newAuditor(t)
	h.emit("INSERT INTO t VALUES (1)", 1, "", "")
	h.emit("INSERT INTO t VALUES (2)", 1, "", "")
	h.emit("INSERT INTO t VALUES (3)", 1, "", "")

	got := a.Recent(2)
	if len(got) != 2 || !strings.Contains(got[0].Head, "(2)") || !strings.Contains(got[1].Head, "(3)") {
		t.Fatalf("Recent(2) = %d entries (%q, %q); want the last two, oldest first", len(got), got[0].Head, got[1].Head)
	}

	f, _ := os.OpenFile(a.path(), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("{not json\n\n")
	_ = f.Close()
	if got := a.Recent(0); len(got) != 3 {
		t.Errorf("a damaged line must be skipped, got %d entries", len(got))
	}
}

func TestClearAndExport(t *testing.T) {
	a, h := newAuditor(t)
	out, err := a.Export()
	if err != nil || out != "[]" {
		t.Fatalf("empty export = %q, %v; want []", out, err)
	}
	h.emit("INSERT INTO t VALUES (1)", 1, "", "")
	out, err = a.Export()
	if err != nil {
		t.Fatal(err)
	}
	var entries []Entry
	if err := json.Unmarshal([]byte(out), &entries); err != nil || len(entries) != 1 {
		t.Fatalf("export is not a JSON array of one entry: %v, %s", err, out)
	}
	if err := a.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.path()); !os.IsNotExist(err) {
		t.Errorf("the log file survived Clear")
	}
	if got := a.Recent(0); len(got) != 0 {
		t.Errorf("%d entries after Clear", len(got))
	}
	if err := a.Clear(); err != nil {
		t.Errorf("Clear on an empty log must be harmless: %v", err)
	}
}

func TestLogRotatesPastTheLimit(t *testing.T) {
	a, h := newAuditor(t)
	// Shrink the limit for the test rather than writing 5 MB.
	MaxBytes = 300
	t.Cleanup(func() { MaxBytes = 5 << 20 })

	for i := 0; i < 20; i++ {
		h.emit("INSERT INTO t VALUES ("+strings.Repeat("y", 40)+")", 1, "", "")
	}
	if _, err := os.Stat(a.path() + ".1"); err != nil {
		t.Errorf("no rotated generation was written: %v", err)
	}
	if info, err := os.Stat(a.path()); err != nil || info.Size() > 600 {
		t.Errorf("current log is %d bytes after rotation", info.Size())
	}
	if len(a.DataFiles()) != 2 {
		t.Errorf("DataFiles = %v, want the log and its .1", a.DataFiles())
	}
}

func TestNoDataDirectoryMeansNoCrash(t *testing.T) {
	h := newFakeHost(t)
	// A host that offers no data directory answers "" from DataPath.
	h.dir = ""
	a := New(h)
	a.Start()
	h.emit("INSERT INTO t VALUES (1)", 1, "", "")
	if got := a.Recent(0); len(got) != 0 {
		t.Errorf("%d entries without a data directory", len(got))
	}
	if err := a.Clear(); err == nil {
		t.Error("Clear must say why it cannot clear")
	}
}
