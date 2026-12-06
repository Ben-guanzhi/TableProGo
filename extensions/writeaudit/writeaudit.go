// Package writeaudit is the built-in "write audit" extension: a durable log of
// the statements that changed data or structure, kept apart from the query
// history so that clearing history does not erase it (db-dev's
// write-audit.jsonl). It observes statements the host has already run; it
// never runs or blocks one.
package writeaudit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ben-guanzhi/dbcore/sqlrisk"
	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/write-audit.json).
const (
	ID           = "com.bengz.ext.write-audit"
	EntrypointID = "write-audit"
	fileName     = "write-audit.jsonl"
)

// MaxBytes is when the log is rotated: the file becomes .1 (one generation is
// kept) and a new one starts. An audit must not grow without bound. A
// variable, not a constant, only so a test can lower it.
var MaxBytes int64 = 5 << 20

// headRunes is how much of a statement an entry keeps. The full text is in the
// query history; the audit records what happened, and a multi-kilobyte INSERT
// on one line is harder to read than to re-run.
const headRunes = 200

// Entry is one audited statement.
type Entry struct {
	Time   time.Time `json:"ts"`
	ConnID string    `json:"connId,omitempty"`
	// Connection is the connection's display name, for a reader of the file.
	Connection string `json:"connection,omitempty"`
	Database   string `json:"database,omitempty"`
	// Kind is the kernel's verdict level: write or destructive.
	Kind string `json:"kind"`
	// Summary is the kernel's one-line description, e.g. "DELETE 没有 WHERE：整表改写".
	Summary string `json:"summary"`
	// Head is the start of the statement, whitespace collapsed.
	Head     string `json:"head"`
	Affected int64  `json:"affected"`
	// DurationMs is the statement's wall time in milliseconds.
	DurationMs int64  `json:"durationMs"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	// Source says who ran it: "" the user, "mcp" a client, "llm" an assistant.
	Source string `json:"source,omitempty"`
}

// Actions the extension offers through the sql-action extension point.
const (
	ActionList   = "list"
	ActionClear  = "clear"
	ActionExport = "export"
)

// Auditor is the extension object the host attaches under EntrypointID. It
// implements extension.SQLAction: the log is read, cleared and exported through
// Run, so the host needs no method of its own to reach it.
type Auditor struct {
	host hostapi.Host
	mu   sync.Mutex
	stop func()
	// names caches connection names so a line can say "prod" instead of an id.
	names map[string]string
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Auditor {
	return &Auditor{host: host, names: map[string]string{}}
}

// Start subscribes to the host's statements. Called on enable.
func (a *Auditor) Start() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		return
	}
	a.stop = a.host.ObserveStatements(a)
}

// Stop unsubscribes. Called on disable, and what makes uninstall leave no
// reference behind (ADR-001 R10).
func (a *Auditor) Stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		a.stop()
		a.stop = nil
	}
}

// OnStatement implements hostapi.StatementSink. It runs on the query path, so
// it never reports an error upward: losing an audit line must not fail the
// user's statement. Only statements the kernel rates as writes are recorded.
func (a *Auditor) OnStatement(ev hostapi.StatementEvent) {
	risk := sqlrisk.Assess(ev.SQL)
	if risk.Level == sqlrisk.LevelRead {
		return
	}
	a.append(Entry{
		Time:       time.Now(),
		ConnID:     ev.ConnID,
		Connection: a.connectionName(ev.ConnID),
		Database:   ev.Database,
		Kind:       string(risk.Level),
		Summary:    risk.Summary,
		Head:       head(ev.SQL),
		Affected:   ev.Affected,
		DurationMs: ev.Duration.Milliseconds(),
		OK:         ev.Error == "",
		Error:      firstLine(ev.Error),
		Source:     ev.Source,
	})
}

// connectionName resolves a connection id once and remembers it.
func (a *Auditor) connectionName(connID string) string {
	if connID == "" {
		return ""
	}
	a.mu.Lock()
	name, ok := a.names[connID]
	a.mu.Unlock()
	if ok {
		return name
	}
	c, err := a.host.Connection(connID)
	if err != nil {
		return ""
	}
	a.mu.Lock()
	a.names[connID] = c.Name
	a.mu.Unlock()
	return c.Name
}

func (a *Auditor) path() string { return a.host.DataPath(ID, fileName) }

// append writes one line, rotating first when the file has grown past MaxBytes.
// Rotation and append share one lock so concurrent statements cannot scatter
// across two files.
func (a *Auditor) append(e Entry) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.path()
	if p == "" {
		return
	}
	// The extension's data directory may not exist yet: this can be the first
	// line ever written.
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		a.host.Logf("write audit: %v", err)
		return
	}
	if info, err := os.Stat(p); err == nil && info.Size() > MaxBytes {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		a.host.Logf("write audit: %v", err)
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// Recent returns the last limit audited statements, oldest first. limit <= 0
// means all. A missing file is an empty list; a damaged line is skipped rather
// than failing the whole read.
func (a *Auditor) Recent(limit int) []Entry {
	b, err := os.ReadFile(a.path())
	if err != nil {
		return []Entry{}
	}
	out := []Entry{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var e Entry
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// Clear removes the log, the rotated generation included: "clear" means clear.
func (a *Auditor) Clear() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.path()
	if p == "" {
		return fmt.Errorf("host offers no data directory")
	}
	for _, f := range []string{p, p + ".1"} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Export returns the log as a JSON array (ADR-001 R10: user data is exportable
// before uninstall).
func (a *Auditor) Export() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, err := os.ReadFile(a.path())
	if err != nil {
		if os.IsNotExist(err) {
			return "[]", nil
		}
		return "", err
	}
	var buf strings.Builder
	buf.WriteByte('[')
	first := true
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		buf.WriteString(line)
	}
	buf.WriteByte(']')
	return buf.String(), nil
}

// Actions implements extension.SQLAction.
func (a *Auditor) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{
		{ID: ActionList, Title: "查看写操作审计"},
		{ID: ActionClear, Title: "清空写操作审计"},
		{ID: ActionExport, Title: "导出写操作审计"},
	}
}

// Run implements extension.SQLAction. "limit" narrows list; the other actions
// take no arguments.
func (a *Auditor) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	switch action {
	case ActionList:
		limit := 0
		if n, ok := args["limit"].(float64); ok && n > 0 {
			limit = int(n)
		}
		return extension.Chunk{Columns: auditColumns, Rows: auditRows(a.Recent(limit))}, nil
	case ActionClear:
		if err := a.Clear(); err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"cleared"}, Rows: [][]any{{true}}}, nil
	case ActionExport:
		out, err := a.Export()
		if err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"json"}, Rows: [][]any{{out}}}, nil
	}
	return extension.Chunk{}, fmt.Errorf("write audit: unknown action %q", action)
}

// auditColumns is the grid shape of the list action, in Entry's field order.
var auditColumns = []string{"ts", "connection", "database", "kind", "summary", "head", "affected", "durationMs", "ok", "error", "source"}

func auditRows(entries []Entry) [][]any {
	out := make([][]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, []any{
			e.Time.Format(time.RFC3339Nano), e.Connection, e.Database, e.Kind, e.Summary, e.Head,
			e.Affected, e.DurationMs, e.OK, e.Error, e.Source,
		})
	}
	return out
}

// DataFiles names the files this extension owns, for the host's uninstall.
func (a *Auditor) DataFiles() []string {
	files := []string{}
	for _, p := range []string{a.path(), a.path() + ".1"} {
		if _, err := os.Stat(p); err == nil {
			files = append(files, p)
		}
	}
	return files
}

func head(sql string) string {
	s := strings.Join(strings.Fields(sql), " ")
	if r := []rune(s); len(r) > headRunes {
		return string(r[:headRunes]) + "…"
	}
	return s
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}
