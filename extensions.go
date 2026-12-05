package main

// The host side of built-in extensions (ADR-001 / P2). This file holds only
// the seam: how a route finds a feature and how a disabled feature answers.
// It must not import any extension package — extensions are registered once, in
// extensions_register.go, and from then on are reached by entrypoint id.

import (
	"errors"
	"fmt"
	"io"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/tableproxlsx"
	"tablepro-go/internal/catalogmodel"
)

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
