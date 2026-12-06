package export

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore/sqltext"
	sdkchanges "github.com/Ben-guanzhi/host-sdk/changes"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
	"github.com/Ben-guanzhi/TableProGo/tableproxlsx"
)

// The export has to render a value the way a save would, or the script rebuilds
// the table as something other than what the grid shows.
func TestInsertScriptRendersLiteralsByColumnType(t *testing.T) {
	types := map[string]string{"id": "integer", "name": "varchar(50)", "note": "text"}
	rows := [][]interface{}{
		{float64(1), "O'Brien", nil},
		// A number that arrived as text still has to go out unquoted, and an
		// empty numeric cell is NULL rather than 0.
		{"2", "", "多行\n文本"},
	}

	got, err := insertScript("sqlite", `"parts"`, "parts", []string{"id", "name", "note"}, types, rows)
	if err != nil {
		t.Fatalf("script: %v", err)
	}
	want := `INSERT INTO "parts" ("id", "name", "note") VALUES (1, 'O''Brien', NULL);
INSERT INTO "parts" ("id", "name", "note") VALUES (2, '', '多行
文本');`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// SQL Server needs the national prefix or the wide characters are lost.
	sqlserver, err := insertScript("sqlserver", "[dbo].[parts]", "parts", []string{"id", "name"}, types,
		[][]interface{}{{float64(7), "阿"}})
	if err != nil {
		t.Fatalf("sqlserver script: %v", err)
	}
	if sqlserver != "INSERT INTO [dbo].[parts] ([id], [name]) VALUES (7, N'阿');" {
		t.Errorf("got: %s", sqlserver)
	}
}

// A result that picked fields out of a table can still be shown; only rows that
// came out of the table itself can be written back as INSERT.
func TestInsertScriptRefusesColumnsThatAreNotFields(t *testing.T) {
	types := map[string]string{"id": "integer", "name": "text"}
	one := [][]interface{}{{float64(1), "a"}}

	if _, err := insertScript("sqlite", `"parts"`, "parts", []string{"id", "upper(name)"}, types, one); err == nil ||
		!strings.Contains(err.Error(), "不是表 parts 的字段") {
		t.Errorf("want a refusal for a computed column, got: %v", err)
	}
	if _, err := insertScript("sqlite", `"parts"`, "parts", []string{"id", "id"}, types,
		[][]interface{}{{float64(1), float64(1)}}); err == nil ||
		!strings.Contains(err.Error(), "同名列") {
		t.Errorf("want a refusal for a repeated column, got: %v", err)
	}
	if _, err := insertScript("sqlite", `"parts"`, "parts", []string{"id", "name"}, types,
		[][]interface{}{{float64(1)}}); err == nil ||
		!strings.Contains(err.Error(), "对不上") {
		t.Errorf("want a refusal for a short row, got: %v", err)
	}
}

// A value the column cannot hold has to name the row it came from, or the user
// hunts through a hundred statements for the one bad cell.
func TestInsertScriptPointsAtTheRowThatFailed(t *testing.T) {
	types := map[string]string{"id": "integer", "name": "text"}
	_, err := insertScript("sqlite", `"parts"`, "parts", []string{"id", "name"}, types,
		[][]interface{}{{float64(1), "a"}, {"not a number", "b"}})
	if err == nil || !strings.Contains(err.Error(), "第 2 行的 id") {
		t.Fatalf("want the failure pinned to row 2, got: %v", err)
	}
}

// oldInsertScript is the pre-builder renderer kept verbatim as the oracle for
// the optimized one: join the column list per row, Sprintf one statement per
// row, Join the statements at the end. Byte-for-byte equality with this is the
// whole contract of the strings.Builder rewrite.
func oldInsertScript(
	dbType string, name string, table string,
	resultColumns []string, types map[string]string, rows [][]interface{},
) (string, error) {
	idents := make([]string, len(resultColumns))
	colTypes := make([]string, len(resultColumns))
	for i, col := range resultColumns {
		colType, ok := types[strings.ToLower(col)]
		if !ok {
			return "", fmt.Errorf("结果列 %s 不是表 %s 的字段", col, table)
		}
		ident, err := sqltext.QuoteIdent(dbType, col)
		if err != nil {
			return "", err
		}
		idents[i] = ident
		colTypes[i] = colType
	}
	statements := make([]string, 0, len(rows))
	for _, row := range rows {
		values := make([]string, len(row))
		for j, value := range row {
			literal, err := sdkchanges.ValueLiteral(dbType, colTypes[j], value)
			if err != nil {
				return "", err
			}
			values[j] = literal
		}
		statements = append(statements, fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s);",
			name, strings.Join(idents, ", "), strings.Join(values, ", ")))
	}
	return strings.Join(statements, "\n"), nil
}

// benchExportRows builds a full export: the cap of rows over the columns a
// real table would carry - one integer key, two text columns (one of them
// carrying an apostrophe, because that is the case that pays the escape),
// one number that arrived as text, one NULL.
func benchExportRows(n int) ([]string, map[string]string, [][]interface{}) {
	cols := []string{"id", "name", "note", "score", "city"}
	types := map[string]string{
		"id": "integer", "name": "varchar(50)", "note": "text",
		"score": "decimal(10,2)", "city": "nvarchar(30)",
	}
	rows := make([][]interface{}, n)
	for i := range rows {
		rows[i] = []interface{}{
			float64(i),
			"customer",
			"It's here",
			"12.50",
			"上海浦东",
		}
		if i%3 == 0 {
			rows[i][4] = nil
		}
	}
	return cols, types, rows
}

// The builder must not change one byte of the script, in any dialect, for any
// of the shapes a grid can hold - including the empty result the host layer
// normally refuses earlier.
func TestInsertScriptBuilderMatchesTheOldRendererByteForByte(t *testing.T) {
	cols := []string{"id", "name", "note", "score", "city"}
	types := map[string]string{
		"id": "integer", "name": "varchar(50)", "note": "text",
		"score": "decimal(10,2)", "city": "nvarchar(30)",
	}
	rows := [][]interface{}{
		{float64(1), "O'Brien", nil, "12.50", "上海"},
		{"2", "", "多行\n文本", "0", nil},
		{float64(3), "back\\slash", "a'b'c", "-1.25", "x"},
	}
	for _, dbType := range []string{"sqlite", "mysql", "postgresql", "sqlserver", "oracle"} {
		got, err := insertScript(dbType, `"parts"`, "parts", cols, types, rows)
		want, wantErr := oldInsertScript(dbType, `"parts"`, "parts", cols, types, rows)
		if (err == nil) != (wantErr == nil) || got != want {
			t.Errorf("%s: got %q (%v), want %q (%v)", dbType, got, err, want, wantErr)
		}
		if out, err := insertScript(dbType, `"parts"`, "parts", cols, types, nil); err != nil || out != "" {
			t.Errorf("empty result: got %q with err %v, want empty and no error", out, err)
		}
	}
}

// The mechanism, not just the output: the old loop allocated the row's values
// slice, two Joins and one Sprintf per row - about a dozen allocations per
// row against the builder's literal-only six. If someone restores any per-row
// boilerplate this number moves and the test goes red.
func TestInsertScriptAllocatesOnlyTheLiteralsPerRow(t *testing.T) {
	const rowCount = 1000
	cols, types, rows := benchExportRows(rowCount)
	allocs := testing.AllocsPerRun(20, func() {
		if _, err := insertScript("sqlite", `"parts"`, "parts", cols, types, rows); err != nil {
			t.Fatal(err)
		}
	})
	// Five cells a row render with at most one string each - measured 5.7
	// allocations per row - plus growth headroom for the builder itself. The
	// old loop needed about 12.7 per row (values slice, two joins, one
	// Sprintf); a per-row join creeping back alone also crosses this line.
	if ceiling := float64(rowCount*6 + 64); allocs > ceiling {
		t.Errorf("insertScript allocated %v times for %d rows, ceiling %v: "+
			"the column list must be joined once per export, not once per row", allocs, rowCount, ceiling)
	}
}

func BenchmarkInsertScript(b *testing.B) {
	cols, types, rows := benchExportRows(DefaultMaxRows)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := insertScript("sqlite", `"parts"`, "parts", cols, types, rows)
		if err != nil {
			b.Fatal(err)
		}
		if !strings.HasPrefix(got, "INSERT INTO") {
			b.Fatal("empty script")
		}
	}
}

// BenchmarkInsertScriptOld runs the pre-builder renderer (kept in the test
// file as the equivalence oracle) over the same rows in the same process, so
// the two numbers are directly comparable without trusting absolute costs
// across runs.
func BenchmarkInsertScriptOld(b *testing.B) {
	cols, types, rows := benchExportRows(DefaultMaxRows)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := oldInsertScript("sqlite", `"parts"`, "parts", cols, types, rows)
		if err != nil {
			b.Fatal(err)
		}
		if !strings.HasPrefix(got, "INSERT INTO") {
			b.Fatal("empty script")
		}
	}
}

// fakeHost is the smallest hostapi.Host: it answers the settings questions and
// fails every connection request. The refusals below are decided before any
// connection is touched, which is exactly what they check.
type fakeHost struct{ hostapi.Unimplemented; maxRows int }

func (f fakeHost) Connection(string) (hostapi.Connection, error) {
	return hostapi.Connection{}, errNoHost
}
func (f fakeHost) LiveConnection(string) (hostapi.Connection, error) {
	return hostapi.Connection{}, errNoHost
}
func (f fakeHost) Driver(string, string) (hostapi.Driver, error) { return nil, errNoHost }
func (f fakeHost) BeginRun(string) (context.Context, func()) {
	return context.Background(), func() {}
}
func (f fakeHost) Session(context.Context, string, string, hostapi.Recipe) (hostapi.ResultSet, error) {
	return hostapi.ResultSet{}, errNoHost
}
func (f fakeHost) Columns(string, string, string, string) ([]hostapi.Column, error) {
	return nil, errNoHost
}
func (f fakeHost) IsMySQLLike(string) bool                       { return false }
func (f fakeHost) ExportMaxRows() int                            { return f.maxRows }
func (f fakeHost) RecordStatement(string, string, string, int64) {}
func (f fakeHost) GuardWrite(string) (bool, string)              { return false, "" }
func (fakeHost) Retain(any, int64) func()                        { return func() {} }
func (f fakeHost) Logf(string, ...any)                           {}

var errNoHost = errors.New("fake host: no connection")

// The row cap is a host setting: 0 keeps the built-in default, a configured
// value takes effect, and the refusal says so.
func TestWorkbookToRowCapComesFromTheHost(t *testing.T) {
	one := []tableproxlsx.Column{{Name: "id", Type: "INTEGER"}}
	rows := [][]interface{}{{float64(1)}}

	if err := New(fakeHost{}).WorkbookTo(io.Discard, one, rows); err != nil {
		t.Fatalf("default cap: %v", err)
	}
	err := New(fakeHost{maxRows: 1}).WorkbookTo(io.Discard, one,
		[][]interface{}{{float64(1)}, {float64(2)}, {float64(3)}, {float64(4)}, {float64(5)},
			{float64(6)}, {float64(7)}, {float64(8)}, {float64(9)}, {float64(10)}, {float64(11)}})
	if err == nil || !strings.Contains(err.Error(), "一次最多导出 10 行") {
		t.Fatalf("configured cap should refuse with the cap named, got %v", err)
	}
}

// Guardrails that need no database: with a connection that resolves but has
// no driver behind it, every refusal below is the extension's own.
func TestInsertScriptRefusalsBeforeReadingTheCatalog(t *testing.T) {
	e := New(connectedFakeHost{})
	if _, err := e.InsertScript("c1", "", "", "", []string{"id"}, [][]interface{}{{1}}); err == nil ||
		!strings.Contains(err.Error(), "没有来源表") {
		t.Errorf("want a refusal without a table, got: %v", err)
	}
	if _, err := e.InsertScript("c1", "", "", "t", []string{"id"}, nil); err == nil ||
		!strings.Contains(err.Error(), "没有可导出的行") {
		t.Errorf("want a refusal for an empty result, got: %v", err)
	}
	if _, err := e.InsertScript("c1", "", "", "t", []string{"id"}, [][]interface{}{{1}}); !errors.Is(err, errNoHost) {
		t.Errorf("a valid request must reach the host, got: %v", err)
	}
}

// connectedFakeHost resolves the connection and fails everything behind it.
type connectedFakeHost struct{ fakeHost }

func (connectedFakeHost) Connection(id string) (hostapi.Connection, error) {
	return hostapi.Connection{ID: id, Type: "sqlite"}, nil
}
