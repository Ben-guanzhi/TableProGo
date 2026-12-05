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
}
