package main

import (
	"github.com/Ben-guanzhi/TableProGo/tableproxlsx"
	"io"
)

// insertExportMaxRows is the INSERT-script cap when the user has not set one
// (two pages of headroom above the grid). The xlsx export allows ten times as
// many; each refusal names its own format.
const insertExportMaxRows = 10000

// Export (INSERT script, XLSX workbook, Markdown data dictionary) is the
// built-in export extension (entrypoint exporter). The methods below keep the
// App's historical API for the routes and the tests; each one resolves the
// extension, holds a reference for the call and answers errExtensionDisabled
// when the extension is switched off.

// InsertScript turns the rows on screen into a script that recreates them.
func (a *App) InsertScript(connID, database, schema, table string, columns []string, rows [][]interface{}) (string, error) {
	impl, release, err := a.feature(entryExport)
	if err != nil {
		return "", err
	}
	defer release()
	return impl.(exportPort).InsertScript(connID, database, schema, table, columns, rows)
}

// WorkbookTo streams the rows on screen into w as an xlsx file (P1-13).
//
// The old path returned the whole workbook base64-encoded inside a JSON body,
// which meant the server held it twice (the file plus its base64) and the
// client decoded it again. Streaming keeps exactly one full-size copy, in the
// response, and lets excelize write rows to disk as they are produced.
func (a *App) WorkbookTo(w io.Writer, columns []tableproxlsx.Column, rows [][]interface{}) error {
	impl, release, err := a.feature(entryExport)
	if err != nil {
		return err
	}
	defer release()
	return impl.(exportPort).WorkbookTo(w, columns, rows)
}

// xlsxMimeType is the content type an xlsx download is served with.
const xlsxMimeType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// dictionaryRequest is the export-dictionary request body.
type dictionaryRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
}

// dictionaryResponse returns the Markdown text and the table count.
type dictionaryResponse struct {
	Doc    string `json:"doc"`
	Tables int    `json:"tables"`
}

// exportDictionary renders the structure of the connection's database as a
// Markdown data dictionary.
func (a *App) exportDictionary(req dictionaryRequest) (any, error) {
	impl, release, err := a.feature(entryExport)
	if err != nil {
		return nil, err
	}
	defer release()
	doc, tables, err := impl.(exportPort).Dictionary(req.ConnID, req.Database)
	if err != nil {
		return nil, err
	}
	return dictionaryResponse{Doc: doc, Tables: tables}, nil
}
