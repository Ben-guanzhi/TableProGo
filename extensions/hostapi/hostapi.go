// Package hostapi is what a built-in extension is allowed to ask of its host.
//
// The host (TableProGo) implements it; an extension receives it in its
// constructor and never reaches into the host otherwise. It is deliberately
// narrow: connections, a driver to read with, run registration so a statement
// can be cancelled, and the few settings a feature needs. Anything an extension
// wants beyond this list is a change to this file, reviewed like any other
// contract — that is the point of the seam (ADR-001 R8: the host does not
// depend on extensions, extensions depend only on this).
//
// Tests implement it with a fake backed by an in-memory database, so extension
// tests never construct the real application.
package hostapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Ben-guanzhi/dbcore"
)

// Connection is the identity of one database connection, without its handle.
type Connection struct {
	ID   string
	Name string
	Type string
	// Plugin is true when a child process holds the connection (a plugin
	// engine); such a connection has no pool but still answers reads.
	Plugin bool
}

// Column is the part of a column definition an export needs.
type Column struct {
	Name string
	Type string
}

// Driver is the read/execute surface of an open connection. It is the kernel's
// own driver type, so no engine detail is introduced here.
type Driver = dbcore.SQLDriver

// Recipe is one statement to run, with the session state some engines need
// around it: when Prepare is set, Prepare, Query and Cleanup must run on one
// and the same pooled connection (SQL Server SHOWPLAN_XML, Oracle PLAN_TABLE).
type Recipe struct {
	Prepare string
	Query   string
	Cleanup string
}

// ResultSet is a statement's answer in engine-neutral form: column names and
// cells. ExecutionTime is the measured statement time in seconds.
type ResultSet struct {
	Columns       []string
	Rows          [][]any
	ExecutionTime float64
}

// Host is provided by the application to every built-in extension.
type Host interface {
	// Connection returns a registered connection, open or not.
	Connection(connID string) (Connection, error)
	// LiveConnection returns a registered, open connection.
	LiveConnection(connID string) (Connection, error)
	// Driver returns the driver for a connection and database.
	Driver(connID, database string) (Driver, error)
	// Session runs one recipe and returns its answer. The host owns the
	// session handling (dedicated pooled connection or one-shot driver, plugin
	// connections, cancellation); the extension only interprets the answer.
	Session(ctx context.Context, connID, database string, r Recipe) (ResultSet, error)
	// BeginRun registers a statement run so it can be cancelled, and returns
	// its context and a done function.
	BeginRun(connID string) (context.Context, func())
	// Columns returns the columns of a table.
	Columns(connID, database, schema, table string) ([]Column, error)
	// IsMySQLLike reports whether an engine type speaks the MySQL dialect
	// (including protocol-compatible engines).
	IsMySQLLike(engineType string) bool
	// GuardWrite applies the user's write-confirmation level to a write
	// statement: blocked says it must not run and reason says why.
	GuardWrite(sql string) (blocked bool, reason string)
	// ExportMaxRows is the row cap for exports; 0 or less means unlimited.
	ExportMaxRows() int
	// RecordStatement adds an executed statement to the user's history.
	RecordStatement(connID, database, sql string, affected int64)
	// Retain accounts for memory an extension keeps between calls (a cached
	// plan) with the host's idle reclaimer. The returned function ends the
	// accounting once the object is dropped.
	Retain(obj any, estimatedBytes int64) (untrack func())
	// Logf writes a diagnostic line to the application log.
	Logf(format string, args ...any)

	// DataPath is where an extension may keep its own user data: a file under
	// the host's data directory, named for the extension. The host does not
	// read or write it; the extension owns the format. It is what uninstall
	// exports (ADR-001 R10).
	DataPath(extensionID, name string) string
	// WriteFile saves bytes to DataPath atomically (temporary file, then
	// rename), so a crash leaves the previous content in place.
	WriteFile(path string, data []byte) error
	// ReadFile returns a file written with WriteFile, or an error wrapping
	// fs.ErrNotExist when there is none yet.
	ReadFile(path string) ([]byte, error)
	// Query runs one read-only statement on a connection and returns its
	// answer. The host applies the same statement classification and
	// cancellation it applies to the user's own reads; a write is refused.
	Query(ctx context.Context, connID, database, sql string) (ResultSet, error)
	// ObserveStatements registers a sink that sees every statement the user
	// executes, after it has run, together with its outcome. The returned
	// function stops the delivery; it is what Disable calls.
	ObserveStatements(sink StatementSink) (stop func())

	// AttachLog registers a sink that receives every line the application
	// logs. The returned function detaches it; it is what Disable calls.
	AttachLog(sink LogTee) (stop func())
	// Connections lists the saved connections without their secrets.
	Connections() ([]Connection, error)
	// OpenConnection connects a saved connection that is not open, so a
	// connection named from outside (a command line, a URI) can be used.
	OpenConnection(connID string) error
	// ExportConnections returns every saved connection with its credentials,
	// in the host's own format. It is for moving a profile between machines:
	// the caller is trusted with the secrets and must protect them.
	ExportConnections() ([]byte, error)
	// ImportConnections adds the connections of an ExportConnections blob,
	// renaming on a clash like the interactive import. It returns how many
	// were added.
	ImportConnections(data []byte) (int, error)
	// QueryReadOnly runs one read-only statement inside a transaction the
	// server itself enforces as read-only, on engines that have one
	// (PostgreSQL, MySQL). Elsewhere it returns an error wrapping
	// ErrNotEnforced; the caller decides whether to run the statement anyway.
	QueryReadOnly(ctx context.Context, connID, database, sql string) (ResultSet, error)
	// PolicyCheck asks the host's policy extensions whether a capability is
	// allowed — an extension that is about to do something an administrator
	// may have switched off asks first.
	PolicyCheck(capability string, args map[string]any) (allowed bool, reason string)
	// WriteExternalFile and ReadExternalFile reach a file the user named,
	// outside the extension's own data directory (a shared folder). They are
	// for moving data the user asked to move, and nothing else.
	WriteExternalFile(path string, data []byte) error
	ReadExternalFile(path string) ([]byte, error)
	// EffectiveSetting returns a setting after the host applied every policy
	// to it: what is in force, which can be stricter than what the user chose.
	// The second result is false for an unknown setting.
	EffectiveSetting(name string) (value any, ok bool)
}

// ErrNotEnforced says the engine has no server-side read-only transaction.
var ErrNotEnforced = errors.New("hostapi: the engine cannot enforce a read-only transaction")

// LogTee receives the application's log lines.
type LogTee interface {
	WriteLog(level, message string)
}

// StatementEvent is one executed statement, as delivered to a StatementSink.
// It is a copy: a sink cannot alter what the host records.
type StatementEvent struct {
	ConnID   string
	Database string
	SQL      string
	// Affected is the number of rows a write changed; 0 for a read.
	Affected int64
	// Duration is the statement's wall time.
	Duration time.Duration
	// Error is "" when the statement succeeded.
	Error string
	// Source says who ran it: "" the user, "mcp" a client, "llm" an assistant.
	Source string
}

// StatementSink receives executed statements. It must return quickly and must
// not run statements of its own: the host calls it on the query path.
type StatementSink interface {
	OnStatement(ev StatementEvent)
}

// Unimplemented carries the Host methods an extension rarely needs, with
// answers that say so. A test's fake host embeds it and implements only the
// methods its extension calls; the real host implements all of them.
type Unimplemented struct{}

// ErrUnsupportedHost is what Unimplemented returns.
var ErrUnsupportedHost = errors.New("hostapi: the host does not offer this capability")

func (Unimplemented) DataPath(string, string) string  { return "" }
func (Unimplemented) WriteFile(string, []byte) error  { return ErrUnsupportedHost }
func (Unimplemented) ReadFile(string) ([]byte, error) { return nil, ErrUnsupportedHost }
func (Unimplemented) Query(context.Context, string, string, string) (ResultSet, error) {
	return ResultSet{}, ErrUnsupportedHost
}
func (Unimplemented) ObserveStatements(StatementSink) func() { return func() {} }

// Base is the part of Host every extension sees and most fakes can share. It
// embeds Unimplemented and answers the remaining methods with "nothing
// available": no connections, no settings, a no-op log. A test's fake host
// embeds Base and overrides only what its extension calls.
type Base struct{ Unimplemented }

// ErrNoHost is what Base returns where the real host would hand out a connection.
var ErrNoHost = errors.New("hostapi: the fake host has no connection")

func (Base) Connection(string) (Connection, error)     { return Connection{}, ErrNoHost }
func (Base) LiveConnection(string) (Connection, error) { return Connection{}, ErrNoHost }
func (Base) Driver(string, string) (Driver, error)     { return nil, ErrNoHost }
func (Base) BeginRun(string) (context.Context, func()) { return context.Background(), func() {} }
func (Base) Session(context.Context, string, string, Recipe) (ResultSet, error) {
	return ResultSet{}, ErrNoHost
}
func (Base) Columns(string, string, string, string) ([]Column, error) { return nil, ErrNoHost }
func (Base) IsMySQLLike(string) bool                                  { return false }
func (Base) ExportMaxRows() int                                       { return 0 }
func (Base) RecordStatement(string, string, string, int64)            {}
func (Base) GuardWrite(string) (bool, string)                         { return false, "" }
func (Base) Retain(any, int64) func()                                 { return func() {} }
func (Base) Logf(string, ...any)                                      {}

func (Unimplemented) AttachLog(LogTee) func()               { return func() {} }
func (Unimplemented) Connections() ([]Connection, error)    { return nil, ErrUnsupportedHost }
func (Unimplemented) OpenConnection(string) error           { return ErrUnsupportedHost }
func (Unimplemented) ExportConnections() ([]byte, error)    { return nil, ErrUnsupportedHost }
func (Unimplemented) ImportConnections([]byte) (int, error) { return 0, ErrUnsupportedHost }
func (Unimplemented) QueryReadOnly(context.Context, string, string, string) (ResultSet, error) {
	return ResultSet{}, ErrUnsupportedHost
}
func (Unimplemented) EffectiveSetting(string) (any, bool) { return nil, false }

func (Base) Connections() ([]Connection, error)    { return nil, ErrNoHost }
func (Base) OpenConnection(string) error           { return ErrNoHost }
func (Base) ExportConnections() ([]byte, error)    { return nil, ErrNoHost }
func (Base) ImportConnections([]byte) (int, error) { return 0, ErrNoHost }
func (Base) QueryReadOnly(context.Context, string, string, string) (ResultSet, error) {
	return ResultSet{}, ErrNotEnforced
}
func (Base) EffectiveSetting(string) (any, bool) { return nil, false }

// Policy is a capability the host is about to exercise, with what a policy
// extension needs in order to decide. It observes and vetoes; it never
// performs the operation. Known capabilities:
//
//	setting   Args: name, value (the user's choice) — a floor may replace it
//	ai        the assistant is asked a question
//	mcp       an MCP client is served (the built-in server)
//	plugins   a plugin is enabled or run
//	sync      the profile is written to or read from a shared folder
//	mcp.tool  Args: token, tool, sql — an MCP client presenting its own token
//	license   the licence state is asked for
type Policy struct {
	Capability string
	Args       map[string]any
}

// PolicyDecision is a policy's answer for one capability. The second result
// of Check says whether the extension has an opinion at all.
type PolicyDecision struct {
	Allowed bool
	Reason  string
	// Value, when set, replaces the user's choice for a setting.
	Value any
}

// PolicyEnforcer is what a policy extension implements.
type PolicyEnforcer interface {
	Policies() []string
	Check(ctx context.Context, p Policy) (PolicyDecision, bool)
}

// ServerEnforcesReadOnly reports whether an engine's server refuses a write
// inside a read-only transaction. SQLite accepts the flag and ignores it, and
// SQL Server has no such transaction, so both are false: a guard that can be
// walked through is worse than none.
func ServerEnforcesReadOnly(engineType string) bool {
	switch strings.ToLower(strings.TrimSpace(engineType)) {
	case "mysql", "mariadb", "postgresql":
		return true
	}
	return false
}

func (Unimplemented) PolicyCheck(string, map[string]any) (bool, string) {
	return true, ""
}
func (Unimplemented) WriteExternalFile(string, []byte) error { return ErrUnsupportedHost }
func (Unimplemented) ReadExternalFile(string) ([]byte, error) {
	return nil, ErrUnsupportedHost
}

func (Base) PolicyCheck(string, map[string]any) (bool, string) { return true, "" }
func (Base) WriteExternalFile(string, []byte) error            { return ErrNoHost }
func (Base) ReadExternalFile(string) ([]byte, error)           { return nil, ErrNoHost }
