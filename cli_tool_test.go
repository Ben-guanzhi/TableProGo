package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/extension"
)

// The command line is a contract a script depends on: one action, one answer,
// and a usage error when the flags do not name one.
func TestParseCLIRequestChecksTheFlags(t *testing.T) {
	if _, err := parseCLIRequest(cliOptions{}); err == nil {
		t.Error("no action must be a usage error")
	}
	if _, err := parseCLIRequest(cliOptions{cliList: true, cliSQL: "SELECT 1"}); err == nil {
		t.Error("two actions must be a usage error")
	}
	if _, err := parseCLIRequest(cliOptions{cliSQL: "SELECT 1"}); err == nil {
		t.Error("a query without --conn must be a usage error")
	}
	if _, err := parseCLIRequest(cliOptions{cliTable: "t"}); err == nil {
		t.Error("a dump without --conn must be a usage error")
	}
	if _, err := parseCLIRequest(cliOptions{cliList: true, cliFormat: "yaml"}); err == nil {
		t.Error("an unknown format must be a usage error")
	}
	if _, err := parseCLIRequest(cliOptions{cliList: true, cliLimit: cliMaxLimit + 1}); err == nil {
		t.Error("an over-large limit must be a usage error")
	}
	req, err := parseCLIRequest(cliOptions{cliSQL: "SELECT 1", cliConn: "c1", cliFormat: "csv"})
	if err != nil || req.action != "query" || req.format != "csv" || req.connID != "c1" {
		t.Errorf("req = %+v, %v", req, err)
	}
	// A bare --list needs nothing else, and defaults to the table format.
	req, err = parseCLIRequest(cliOptions{cliList: true})
	if err != nil || req.action != "list" || req.format != "table" {
		t.Errorf("list req = %+v, %v", req, err)
	}
	if (cliOptions{cliFormat: "json"}).cliActive() != true || (cliOptions{}).cliActive() != false {
		t.Error("cliActive disagrees with the flags")
	}
}

// One process answers all three actions against a real database, and each
// format is machine-readable in the way its name promises.
func TestCLIToolAnswersOnSQLite(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)

	var out bytes.Buffer
	code := runCLIToolTo(&out, app, cliRequest{action: "list", format: "json"})
	if code != 0 {
		t.Fatalf("list exit %d", code)
	}
	var listed []map[string]any
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("list is not a JSON array: %v (%s)", err, out.String())
	}
	if len(listed) != 1 || listed[0]["id"] != "c1" || listed[0]["name"] != "safe" {
		t.Errorf("list = %v", listed)
	}

	out.Reset()
	code = runCLIToolTo(&out, app, cliRequest{action: "query", connID: "c1", sql: "SELECT id, name FROM t ORDER BY id", format: "csv", limit: 1})
	if code != 0 {
		t.Fatalf("query exit %d", code)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || lines[0] != "id,name" || lines[1] != "1,a" {
		t.Errorf("csv = %q", out.String())
	}

	// dump quotes the table for the engine and applies the row cap.
	out.Reset()
	code = runCLIToolTo(&out, app, cliRequest{action: "dump", connID: "c1", table: "t", format: "json"})
	if code != 0 {
		t.Fatalf("dump exit %d", code)
	}
	var dumped []map[string]any
	if err := json.Unmarshal(out.Bytes(), &dumped); err != nil || len(dumped) != 2 || dumped[1]["name"] != "b" {
		t.Errorf("dump = %v (%v)", dumped, err)
	}

	// The table format is the human one: a header, a separator, then rows.
	out.Reset()
	code = runCLIToolTo(&out, app, cliRequest{action: "query", connID: "c1", sql: "SELECT name FROM t ORDER BY id", format: "table"})
	if code != 0 {
		t.Fatalf("table exit %d", code)
	}
	lines = strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || lines[0] != "name" || !strings.HasPrefix(lines[1], "--") || lines[2] != "a" {
		t.Errorf("table = %q", out.String())
	}

	// A statement that is not a read is refused by the read-only path, and the
	// answer is a non-zero exit rather than a half-written table.
	code = runCLIToolTo(&out, app, cliRequest{action: "query", connID: "c1", sql: "DELETE FROM t", format: "json"})
	if code == 0 {
		t.Error("a write ran from the command line")
	}
	if r := app.ExecuteQuery("c1", "SELECT COUNT(*) FROM t", ""); r.Error != "" || r.Rows[0][0] != int64(2) {
		t.Errorf("the command line changed the table: %v %v", r.Error, r.Rows)
	}
}

// The renderers themselves, with the shapes a script has to rely on: a NULL,
// a value that must be quoted for CSV, and a column wider than the table cap.
func TestRenderShapes(t *testing.T) {
	chunk := extension.Chunk{Columns: []string{"a", "b", "wide"}, Rows: [][]any{
		{int64(1), nil, strings.Repeat("x", 80)},
		{"two,three", "plain", "y"},
	}}

	var buf bytes.Buffer
	if err := renderChunk(&buf, chunk, "csv"); err != nil {
		t.Fatal(err)
	}
	want := "a,b,wide\n1,," + strings.Repeat("x", 80) + "\n\"two,three\",plain,y\n"
	if buf.String() != want {
		t.Errorf("csv = %q, want %q", buf.String(), want)
	}

	buf.Reset()
	if err := renderChunk(&buf, chunk, "json"); err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got[0]["b"] != nil || got[1]["a"] != "two,three" {
		t.Errorf("json = %v", got)
	}

	buf.Reset()
	if err := renderChunk(&buf, chunk, "table"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), strings.Repeat("x", 61)) || !strings.Contains(buf.String(), "…") {
		t.Errorf("the over-wide column was not truncated to the 60-cell cap: %q", buf.String())
	}
}
