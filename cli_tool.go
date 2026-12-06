package main

// The command-line form of the cli built-in extension: one process, one
// answer, no window. `--list`, `--sql` and `--table` are the three things a
// script needs from a saved connection, and the statements all go through the
// extension's read-only query path, so a script cannot change data.
//
// Exit codes follow the job form: 0 success, 1 the database answered with an
// error, 2 the command line was wrong.

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/extension"
)

// cliMaxLimit mirrors extensions/cli.MaxLimit: the most rows one command-line
// answer may carry. The host repeats it so an over-large --limit is a usage
// error here rather than a silent clamp inside the extension.
const cliMaxLimit = 10000

// cliRequest is the resolved command line: which of the three actions to run
// and with what arguments.
type cliRequest struct {
	action   string // list | query | dump
	connID   string
	sql      string
	table    string
	database string
	schema   string
	limit    int
	format   string // table | json | csv
}

// runCLITool runs one command-line request and renders the answer. It returns
// the process exit code, so main only has to os.Exit it.
func runCLITool(app *App, req cliRequest) int {
	return runCLIToolTo(os.Stdout, app, req)
}

// runCLIToolTo is runCLITool with the output stream named, so a test can read
// the answer instead of the process's stdout.
func runCLIToolTo(w io.Writer, app *App, req cliRequest) int {
	chunk, err := app.RunExtensionAction(context.Background(), "cli", req.action, map[string]any{
		"connId":   req.connID,
		"sql":      req.sql,
		"table":    req.table,
		"database": req.database,
		"schema":   req.schema,
		"limit":    req.limit,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "cli: %v\n", err)
		return 1
	}
	if err := renderChunk(w, chunk, req.format); err != nil {
		fmt.Fprintf(os.Stderr, "cli: %v\n", err)
		return 1
	}
	return 0
}

// renderChunk writes one result set in the requested shape. table is the
// human default; json and csv are for a script that pipes the answer on.
func renderChunk(w io.Writer, chunk extension.Chunk, format string) error {
	switch format {
	case "json":
		return renderJSON(w, chunk)
	case "csv":
		return renderCSV(w, chunk)
	default:
		return renderTable(w, chunk)
	}
}

// renderJSON writes one object per row, keyed by column name, so a script can
// pick fields by name. A NULL is null; a value the driver returned as bytes is
// the text it decodes to.
func renderJSON(w io.Writer, chunk extension.Chunk) error {
	rows := make([]map[string]any, 0, len(chunk.Rows))
	for _, r := range chunk.Rows {
		obj := make(map[string]any, len(chunk.Columns))
		for i, c := range chunk.Columns {
			if i < len(r) {
				obj[c] = jsonValue(r[i])
			}
		}
		rows = append(rows, obj)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(rows)
}

// jsonValue turns a driver value into something encoding/json renders as the
// reader expects: bytes become text, everything else keeps its JSON type.
func jsonValue(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

func renderCSV(w io.Writer, chunk extension.Chunk) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(chunk.Columns); err != nil {
		return err
	}
	for _, r := range chunk.Rows {
		rec := make([]string, len(chunk.Columns))
		for i := range chunk.Columns {
			if i < len(r) {
				rec[i] = cellText(r[i])
			}
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// renderTable writes an aligned, header-separated table — the shape a person
// reads in a terminal. Columns are sized to their widest cell, capped so one
// long value cannot push the rest off screen.
func renderTable(w io.Writer, chunk extension.Chunk) error {
	const maxCell = 60
	cells := make([][]string, len(chunk.Rows))
	for i, r := range chunk.Rows {
		cells[i] = make([]string, len(chunk.Columns))
		for j := range chunk.Columns {
			if j < len(r) {
				cells[i][j] = cellText(r[j])
			}
		}
	}
	widths := make([]int, len(chunk.Columns))
	for i, c := range chunk.Columns {
		widths[i] = len([]rune(c))
	}
	for _, row := range cells {
		for j, c := range row {
			if n := len([]rune(c)); n > widths[j] {
				widths[j] = n
			}
		}
	}
	for j, width := range widths {
		if width > maxCell {
			widths[j] = maxCell
		}
	}
	writeRow := func(vals []string) error {
		parts := make([]string, len(widths))
		for j, width := range widths {
			v := ""
			if j < len(vals) {
				v = vals[j]
			}
			parts[j] = truncate(v, width)
			// Every column but the last is padded to align the next one; the
			// last is not, so a line does not end in a run of spaces.
			if j < len(widths)-1 {
				parts[j] = padRight(parts[j], width)
			}
		}
		_, err := fmt.Fprintln(w, strings.Join(parts, "  "))
		return err
	}
	if err := writeRow(chunk.Columns); err != nil {
		return err
	}
	sep := make([]string, len(widths))
	for j, width := range widths {
		sep[j] = strings.Repeat("-", width)
	}
	if _, err := fmt.Fprintln(w, strings.Join(sep, "  ")); err != nil {
		return err
	}
	for _, row := range cells {
		if err := writeRow(row); err != nil {
			return err
		}
	}
	return nil
}

func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(x)
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(x)
	}
}

func truncate(s string, width int) string {
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	if width <= 1 {
		return string(r[:width])
	}
	return string(r[:width-1]) + "…"
}

func padRight(s string, width int) string {
	if n := width - len([]rune(s)); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

// deepLink returns the tabula:// link this command line carries: the --url
// value, or the first positional argument that is one.
func (o cliOptions) deepLink() (string, bool) {
	if o.cliURL != "" {
		return o.cliURL, true
	}
	for _, arg := range o.args {
		if isTabulaURL(arg) {
			return arg, true
		}
	}
	return "", false
}

// cliActive reports whether any command-line flag was passed, so main knows to
// take the headless path instead of opening a window.
func (o cliOptions) cliActive() bool {
	return o.cliList || o.cliSQL != "" || o.cliTable != "" || o.cliConn != "" ||
		o.cliDatabase != "" || o.cliSchema != "" || o.cliLimit != 0 || o.cliFormat != ""
}

// parseCLIRequest validates the flags into one request, or returns a usage
// error (exit 2). Exactly one action is allowed, and it must be usable: the
// query and dump actions name a connection.
func parseCLIRequest(opts cliOptions) (cliRequest, error) {
	req := cliRequest{
		connID:   opts.cliConn,
		sql:      opts.cliSQL,
		table:    opts.cliTable,
		database: opts.cliDatabase,
		schema:   opts.cliSchema,
		limit:    opts.cliLimit,
		format:   opts.cliFormat,
	}
	if req.format == "" {
		req.format = "table"
	}
	switch req.format {
	case "table", "json", "csv":
	default:
		return req, fmt.Errorf("invalid --format %q: want table, json or csv", req.format)
	}
	if req.limit < 0 || req.limit > cliMaxLimit {
		return req, fmt.Errorf("invalid --limit %d: want 1-%d", req.limit, cliMaxLimit)
	}
	// Count the actions the caller asked for; more than one is a mistake, and
	// silently picking one would hide it.
	actions := 0
	for _, on := range []bool{opts.cliList, req.sql != "", req.table != ""} {
		if on {
			actions++
		}
	}
	if actions == 0 {
		return req, fmt.Errorf("nothing to do: pass --list, --sql=<语句> or --table=<表>")
	}
	if actions > 1 {
		return req, fmt.Errorf("pass only one of --list, --sql and --table")
	}
	switch {
	case opts.cliList:
		req.action = "list"
	case req.sql != "":
		req.action = "query"
	case req.table != "":
		req.action = "dump"
	}
	if req.action != "list" && req.connID == "" {
		return req, fmt.Errorf("--%s needs --conn=<已保存的连接 id>", req.action)
	}
	return req, nil
}
