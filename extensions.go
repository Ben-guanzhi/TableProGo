package main

// The host side of built-in extensions (ADR-001 / P2). This file holds only
// the seam: how a route finds a feature and how a disabled feature answers.
// It must not import any extension package — extensions are registered once, in
// extensions_register.go, and from then on are reached by entrypoint id.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/tableproxlsx"
	"tablepro-go/internal/catalogmodel"
)

// StatementEvent is one executed statement, as the host hands it to statement
// observers. It is a copy: an observer cannot alter what the host records.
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

// stmtObserverSet is the App's list of statement observers. Its zero value is
// ready to use and holds nobody.
type stmtObserverSet struct {
	mu    sync.Mutex
	sinks []StatementSink
}

// add registers a sink and returns what removes it again. Removing twice is
// harmless.
func (s *stmtObserverSet) add(sink StatementSink) (remove func()) {
	s.mu.Lock()
	s.sinks = append(s.sinks, sink)
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			for i, o := range s.sinks {
				if o == sink {
					s.sinks = append(s.sinks[:i], s.sinks[i+1:]...)
					break
				}
			}
			s.mu.Unlock()
		})
	}
}

// notify hands one executed statement to every observer. It runs after the
// statement, on the query path, and never affects the result: a panicking
// observer is logged and dropped rather than failing the user's query. With no
// observer it does no work beyond the lock.
func (s *stmtObserverSet) notify(ev StatementEvent) {
	s.mu.Lock()
	sinks := append([]StatementSink(nil), s.sinks...)
	s.mu.Unlock()
	for _, sink := range sinks {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("statement observer panicked: %v", r)
				}
			}()
			sink.OnStatement(ev)
		}()
	}
}

// Entrypoint ids of the built-in features. They are the contract between a
// route and the extension that serves it.
const (
	entrySQLFormat   = "sql-format"
	entryDDLTemplate = "ddl-template"
	entryTriggerRead = "trigger-reader"
	entryExport      = "exporter"
)

// errExtensionDisabled is what every feature route answers when the extension
// behind it is switched off or absent.
var errExtensionDisabled = errors.New("内置扩展已禁用")

// extensionRuntime is what the App keeps: the lifecycle manager and the
// entrypoint registry. It is nil when no extension was registered.
type extensionRuntime struct {
	manager *extension.Manager
	points  *extension.Points
}

func (a *App) setExtensions(r *extensionRuntime) { a.ext = r }

// feature resolves an entrypoint and takes a reference on its component for
// the duration of one call. A missing entrypoint is a disabled extension, not
// an error of the caller: the returned error says which one.
// Port for the write audit (P3). Rows are engine-neutral: a list of maps in
// the shape the extension's JSON lines use.
type writeAuditPort interface {
	Recent(limit int) []map[string]any
	Clear() error
}

func (a *App) feature(entrypointID string) (impl any, release func(), err error) {
	disabled := func() (any, func(), error) {
		return nil, nil, fmt.Errorf("%w：%s", errExtensionDisabled, entrypointID)
	}
	if a.ext == nil {
		return disabled()
	}
	impl, owner, ok := a.ext.points.Lookup(entrypointID)
	if !ok {
		return disabled()
	}
	release, err = a.ext.manager.Acquire(owner)
	if err != nil {
		return nil, nil, fmt.Errorf("%w：%s（%s）", errExtensionDisabled, entrypointID, owner)
	}
	return impl, release, nil
}

// Ports the host asserts an entrypoint to. Each is implemented by a built-in
// extension; the host never sees the concrete type.
type sqlFormatPort interface {
	Format(preset, sql string) string
}

type ddlTemplatePort interface {
	CreateTableTemplate(dbType, schema string) string
}

type triggerReaderPort interface {
	TableTriggers(connID, database, schema, table string) []catalogmodel.TriggerInfo
	Definition(connID, database, schema, trigger string) (string, error)
}

type exportPort interface {
	InsertScript(connID, database, schema, table string, columns []string, rows [][]interface{}) (string, error)
	WorkbookTo(w io.Writer, columns []tableproxlsx.Column, rows [][]interface{}) error
	Dictionary(connID, database string) (doc string, tables int, err error)
}

// Port for the server metrics board (P3): the figures of one connection.
type serverMetricsPort interface {
	Collect(ctx context.Context, connID string) ([]ServerMetric, error)
}

// ServerMetric is one figure on the board.
type ServerMetric struct {
	Group string `json:"group"`
	Name  string `json:"name"`
	Value string `json:"value"`
}
