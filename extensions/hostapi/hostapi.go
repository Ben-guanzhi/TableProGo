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
