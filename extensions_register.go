package main

// Composition root for built-in extensions (ADR-001 / P2). This is the ONE file
// of the host that may import the extension packages: it registers them at
// startup and adapts the App to the capability interface they are given. Every
// other file reaches a feature through App.feature and a port interface, so a
// disabled extension is simply absent. extensions_test.go enforces the
// boundary.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ben-guanzhi/dbcore"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/builtin"
	"github.com/Ben-guanzhi/TableProGo/extensions/explain"
	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
	"github.com/Ben-guanzhi/TableProGo/extensions/schemacompare"
	"github.com/Ben-guanzhi/TableProGo/extensions/servermetrics"
	"github.com/Ben-guanzhi/TableProGo/extensions/writeaudit"
)

// statementSink adapts an extension's sink to the host's: the host's event is
// handed over field by field, since neither side names the other's type.
type statementSink struct{ inner hostapi.StatementSink }

func (s statementSink) OnStatement(ev StatementEvent) {
	s.inner.OnStatement(hostapi.StatementEvent{
		ConnID: ev.ConnID, Database: ev.Database, SQL: ev.SQL, Affected: ev.Affected,
		Duration: ev.Duration, Error: ev.Error, Source: ev.Source,
	})
}

// extensionDataDir is where extensions keep their own files, one directory per
// extension id. The host does not read them; they are what uninstall exports.
func (a *App) extensionDataDir() string { return filepath.Join(userDataDir(), "extensions") }

func (h extensionHost) DataPath(extensionID, name string) string {
	if extensionID == "" || name == "" || strings.ContainsAny(name, `/\:`) {
		return ""
	}
	return filepath.Join(h.app.extensionDataDir(), extensionID, name)
}

func (h extensionHost) WriteFile(path string, data []byte) error {
	if !strings.HasPrefix(path, h.app.extensionDataDir()+string(filepath.Separator)) {
		return fmt.Errorf("extension data path is outside the extensions directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

func (h extensionHost) ReadFile(path string) ([]byte, error) {
	if !strings.HasPrefix(path, h.app.extensionDataDir()+string(filepath.Separator)) {
		return nil, fmt.Errorf("extension data path is outside the extensions directory")
	}
	return os.ReadFile(path)
}

func (h extensionHost) ObserveStatements(sink hostapi.StatementSink) func() {
	return h.app.stmtObservers.add(statementSink{inner: sink})
}

// disabledExtensionsEnv lists built-in extensions that must come up disabled:
// a comma-separated list of ids, or "all". It exists for the disable
// regression test and for troubleshooting; the persistent switch is the
// registry file.
const disabledExtensionsEnv = "TABLEPRO_DISABLED_EXTENSIONS"

// disabledBuiltinsFromEnv reads the environment override.
func disabledBuiltinsFromEnv() (map[string]bool, bool) {
	raw := strings.TrimSpace(os.Getenv(disabledExtensionsEnv))
	if raw == "" {
		return nil, false
	}
	out := make(map[string]bool)
	if strings.EqualFold(raw, "all") {
		for _, def := range builtin.All {
			out[def.ID] = true
		}
		return out, true
	}
	for _, id := range strings.Split(raw, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = true
		}
	}
	return out, true
}

// registerBuiltins installs the built-in extensions into the App. The user's
// disabled choices persist in the extension registry file next to the other
// user data; the environment variable overrides them.
func (a *App) registerBuiltins() error {
	store := &extension.FileStore{Path: a.extensionsRegistryPath()}
	disabled := map[string]bool{}
	if records, err := store.Load(context.Background()); err == nil {
		for _, r := range records {
			if r.State == extension.Disabled {
				disabled[r.ID] = true
			}
		}
	}
	if fromEnv, ok := disabledBuiltinsFromEnv(); ok {
		disabled = fromEnv
	}
	reg, err := builtin.NewRegistry(context.Background(), store, extensionHost{app: a}, disabled, adaptBuiltin)
	if err != nil {
		return err
	}
	a.setExtensions(&extensionRuntime{manager: reg.Manager(), points: reg.Points()})
	return nil
}

func (a *App) extensionsRegistryPath() string {
	if dir := filepath.Dir(a.filePath); dir != "." && dir != "" {
		return filepath.Join(dir, "extensions.json")
	}
	return userDataFilePath("extensions.json")
}

// adaptBuiltin wraps an extension object in the port the host asserts it to.
// An extension speaks its own types; where those differ from the App's, the
// conversion lives here rather than in the extension or in the core.
func adaptBuiltin(def builtin.Definition, impl any) any {
	switch def.ID {
	case explain.ID:
		return explainAdapter{inner: impl.(*explain.Reader)}
	case schemacompare.ID:
		return compareAdapter{inner: impl.(*schemacompare.Comparer)}
	case writeaudit.ID:
		return writeAuditAdapter{inner: impl.(*writeaudit.Auditor)}
	case servermetrics.ID:
		return serverMetricsAdapter{inner: impl.(*servermetrics.Collector)}
	}
	return impl
}

// compareAdapter presents the structure compare extension as comparePort. The
// extension defines its own copies of the wire types (it cannot import the
// host's); both carry the same JSON tags, so values cross as JSON instead of
// through a hand-written field-by-field conversion.
type compareAdapter struct{ inner *schemacompare.Comparer }

func convert(dst, src any) error {
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func (c compareAdapter) Compare(ctx context.Context, source, target CompareTarget, opts CompareOptions) (CompareResult, error) {
	var req struct {
		Source  schemacompare.CompareTarget  `json:"source"`
		Target  schemacompare.CompareTarget  `json:"target"`
		Options schemacompare.CompareOptions `json:"options"`
	}
	if err := convert(&req, struct {
		Source  CompareTarget  `json:"source"`
		Target  CompareTarget  `json:"target"`
		Options CompareOptions `json:"options"`
	}{source, target, opts}); err != nil {
		return CompareResult{}, err
	}
	res, err := c.inner.Compare(ctx, req.Source, req.Target, req.Options)
	if err != nil {
		return CompareResult{}, err
	}
	var out CompareResult
	if err := convert(&out, res); err != nil {
		return CompareResult{}, err
	}
	return out, nil
}

// writeAuditAdapter presents the write audit extension as writeAuditPort. The
// extension's Entry type is its own; values cross as JSON so neither side
// names the other's types.
type writeAuditAdapter struct{ inner *writeaudit.Auditor }

func (w writeAuditAdapter) Recent(limit int) []map[string]any {
	entries := w.inner.Recent(limit)
	out := make([]map[string]any, 0, len(entries))
	for i := range entries {
		var m map[string]any
		if err := convert(&m, entries[i]); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out
}

func (w writeAuditAdapter) Clear() error { return w.inner.Clear() }

// serverMetricsAdapter presents the server metrics extension as serverMetricsPort.
type serverMetricsAdapter struct{ inner *servermetrics.Collector }

func (s serverMetricsAdapter) Collect(ctx context.Context, connID string) ([]ServerMetric, error) {
	res, err := s.inner.Run(ctx, servermetrics.ActionCollect, map[string]any{"connId": connID})
	if err != nil {
		return nil, err
	}
	out := make([]ServerMetric, 0, len(res.Rows))
	for _, row := range res.Rows {
		if len(row) == 3 {
			out = append(out, ServerMetric{Group: fmt.Sprint(row[0]), Name: fmt.Sprint(row[1]), Value: fmt.Sprint(row[2])})
		}
	}
	return out, nil
}

func (c compareAdapter) Apply(ctx context.Context, req ApplySyncRequest) (ApplySyncResult, error) {
	var in schemacompare.ApplySyncRequest
	if err := convert(&in, req); err != nil {
		return ApplySyncResult{}, err
	}
	res, err := c.inner.Apply(ctx, in)
	if err != nil {
		return ApplySyncResult{}, err
	}
	var out ApplySyncResult
	if err := convert(&out, res); err != nil {
		return ApplySyncResult{}, err
	}
	return out, nil
}

// explainAdapter presents the EXPLAIN extension as the host's explainPort.
type explainAdapter struct{ inner *explain.Reader }

func (e explainAdapter) Query(ctx context.Context, connID, query, database string) (QueryResult, error) {
	set, err := e.inner.Query(ctx, connID, query, database)
	if err != nil {
		return QueryResult{}, err
	}
	result := QueryResult{
		Columns:       make([]Column, len(set.Columns)),
		Rows:          set.Rows,
		RowCount:      len(set.Rows),
		ExecutionTime: set.ExecutionTime,
	}
	for i, name := range set.Columns {
		result.Columns[i] = Column{Name: name}
	}
	return result, nil
}

func (e explainAdapter) Tree(ctx context.Context, connID, query, database string) (any, error) {
	return e.inner.Tree(ctx, connID, query, database)
}

// extensionHost adapts the App to hostapi.Host: the only surface a built-in
// extension gets. Each method forwards to the App; nothing is computed here
// beyond translating between the App's types and the neutral ones.
type extensionHost struct{ app *App }

func (h extensionHost) Connection(connID string) (hostapi.Connection, error) {
	return h.conn(connID, false)
}

func (h extensionHost) LiveConnection(connID string) (hostapi.Connection, error) {
	return h.conn(connID, true)
}

func (h extensionHost) conn(connID string, live bool) (hostapi.Connection, error) {
	var (
		conn *Connection
		err  error
	)
	if live {
		conn, err = h.app.liveConnection(connID)
	} else {
		conn, err = h.app.connection(connID)
	}
	if err != nil {
		return hostapi.Connection{}, err
	}
	return hostapi.Connection{ID: conn.ID, Name: conn.Name, Type: conn.Type, Plugin: pluginConnection(conn)}, nil
}

func (h extensionHost) Driver(connID, database string) (hostapi.Driver, error) {
	conn, err := h.app.liveConnection(connID)
	if err != nil {
		return nil, err
	}
	return h.app.sqlDriver(conn, database)
}

// Session runs one recipe. Engines without session state send the statement
// through the normal statement path — which also covers plugin-backed
// connections, whose child process classifies it as a read on its own. SQL
// Server's SHOWPLAN_XML and Oracle's PLAN_TABLE are session state: the
// prepare, the plan query and the cleanup must land on one and the same pooled
// connection. A plugin child serves statements one at a time and cannot hold
// that state open, so it is refused rather than mis-routed.
func (h extensionHost) Session(parent context.Context, connID, database string, r hostapi.Recipe) (hostapi.ResultSet, error) {
	conn, err := h.app.connection(connID)
	if err != nil {
		return hostapi.ResultSet{}, err
	}
	ctx, done := h.app.beginRunWith(parent, connID)
	defer done()
	start := time.Now()

	var result QueryResult
	if r.Prepare == "" {
		drv, err := h.app.execDriver(conn, database)
		if err != nil {
			return hostapi.ResultSet{}, err
		}
		result = runDriverStatement(ctx, drv, r.Query, start)
	} else {
		if pluginConnection(conn) {
			return hostapi.ResultSet{}, errors.New("explain on " + conn.Type +
				" needs a dedicated session and is not available for plugin-backed connections")
		}
		db, err := h.app.queryPool(conn, database)
		if err != nil {
			return hostapi.ResultSet{}, err
		}
		session, err := db.Conn(ctx)
		if err != nil {
			return hostapi.ResultSet{}, err
		}
		defer session.Close()
		if _, err := session.ExecContext(ctx, r.Prepare); err != nil {
			return hostapi.ResultSet{}, err
		}
		// The cleanup must run even when the plan query was cancelled, or a pooled
		// connection would come back with SHOWPLAN_XML still on and answer every
		// later statement with a plan instead of running it.
		defer func() {
			_, _ = session.ExecContext(context.WithoutCancel(ctx), r.Cleanup)
		}()
		res, qerr := dbcore.RunQuery(ctx, session, r.Query, nil)
		result = queryResultFrom(res, qerr)
		result.ExecutionTime = time.Since(start).Seconds()
	}
	if result.Error != "" {
		return hostapi.ResultSet{}, errors.New(result.Error)
	}
	return hostapi.ResultSet{
		Columns:       columnNames(result.Columns),
		Rows:          result.Rows,
		ExecutionTime: result.ExecutionTime,
	}, nil
}

func (h extensionHost) BeginRun(connID string) (context.Context, func()) {
	return h.app.beginRun(connID)
}

func (h extensionHost) Columns(connID, database, schema, table string) ([]hostapi.Column, error) {
	cols, err := h.app.GetColumns(connID, database, schema, table)
	if err != nil {
		return nil, err
	}
	out := make([]hostapi.Column, 0, len(cols))
	for _, c := range cols {
		out = append(out, hostapi.Column{Name: c.Name, Type: c.Type})
	}
	return out, nil
}

func (h extensionHost) IsMySQLLike(engineType string) bool { return isMySQLLike(engineType) }

func (h extensionHost) GuardWrite(sql string) (bool, string) {
	verdict := guardWrite(h.app.GetSettings().SafeMode, sql)
	return verdict.Blocked, verdict.Reason
}

func (h extensionHost) ExportMaxRows() int {
	// The setting itself, not the defaulted cap: the extension applies the default.
	return h.app.GetSettings().ExportMaxRows
}

func (h extensionHost) RecordStatement(connID, database, sql string, affected int64) {
	h.app.recordStatement(connID, database, sql, QueryResult{AffectedRows: affected})
}

// Retain registers a cached object with the idle reclaimer; untracking twice
// is harmless.
func (h extensionHost) Retain(obj any, estimatedBytes int64) func() {
	r := h.app.reclaimer
	if r == nil || obj == nil {
		return func() {}
	}
	r.SetActive(obj, true, estimatedBytes, true)
	var once sync.Once
	return func() {
		once.Do(func() {
			r.SetActive(obj, false, 0, true)
			r.Release(estimatedBytes)
		})
	}
}

func (h extensionHost) Logf(format string, args ...any) { log.Printf(format, args...) }

// Query runs one read-only statement for an extension. It is refused unless the
// kernel classifies it as a read and it is a single statement, so an extension
// can never use this to change data. Plugin-backed connections answer through
// their driver; everything else goes through the pool the user's own reads use.
func (h extensionHost) Query(ctx context.Context, connID, database, sql string) (hostapi.ResultSet, error) {
	stmt := strings.TrimSpace(sql)
	if stmt == "" || !dbcore.IsReadQuery(stmt) {
		return hostapi.ResultSet{}, fmt.Errorf("extension query refused: only a read statement is allowed")
	}
	conn, err := h.app.liveConnection(connID)
	if err != nil {
		return hostapi.ResultSet{}, err
	}
	if pluginConnection(conn) {
		drv, err := h.app.pluginDriver(conn)
		if err != nil {
			return hostapi.ResultSet{}, err
		}
		res, err := drv.Execute(ctx, stmt)
		result := queryResultFrom(res, err)
		if result.Error != "" {
			return hostapi.ResultSet{}, errors.New(result.Error)
		}
		return hostapi.ResultSet{Columns: columnNames(result.Columns), Rows: result.Rows}, nil
	}
	db, err := h.app.queryPool(conn, database)
	if err != nil {
		return hostapi.ResultSet{}, err
	}
	res, qerr := dbcore.RunQuery(ctx, db, stmt, nil)
	result := queryResultFrom(res, qerr)
	if result.Error != "" {
		return hostapi.ResultSet{}, errors.New(result.Error)
	}
	return hostapi.ResultSet{Columns: columnNames(result.Columns), Rows: result.Rows}, nil
}
