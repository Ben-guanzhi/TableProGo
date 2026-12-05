// Package export is the built-in "export" extension: the INSERT script, the
// XLSX workbook and the Markdown data dictionary. Rendering lives in the kernel
// (dbcore.ExportDictionary), the xlsx module and dbcore/sqltext; this package
// reads the catalog a save would read, enforces the row cap and owns nothing else.
package export

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/sqltext"
	sdkchanges "github.com/Ben-guanzhi/host-sdk/changes"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
	"github.com/Ben-guanzhi/TableProGo/tableproxlsx"
)

// Built-in extension identity (manifest: builtin/manifests/export.json).
const (
	ID           = "com.bengz.ext.export"
	EntrypointID = "exporter"
)

// DefaultMaxRows is the INSERT-script cap when the user has not set one. The
// grid holds at most a page — paging tops out at 5000 rows — so this is two
// pages of headroom. The xlsx export allows ten times as many, because a
// workbook is a compressed archive and a script grows with the row count. The
// caps differ on purpose; each refusal names its own format.
const DefaultMaxRows = 10000

// Exporter is the extension object the host attaches under EntrypointID.
type Exporter struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Exporter { return &Exporter{host: host} }

func (e *Exporter) maxRows() int {
	if n := e.host.ExportMaxRows(); n > 0 {
		return n
	}
	return DefaultMaxRows
}

// InsertScript turns the rows on screen into a script that recreates them. It
// reads the catalog for the same table a save would write to, so a result that
// is not backed by one table is refused rather than guessed at.
func (e *Exporter) InsertScript(connID, database, schema, table string, columns []string, rows [][]interface{}) (string, error) {
	conn, err := e.host.Connection(connID)
	if err != nil {
		return "", err
	}
	if table == "" {
		return "", fmt.Errorf("当前结果没有来源表，无法生成 INSERT")
	}
	if len(columns) == 0 {
		return "", fmt.Errorf("当前结果没有列，无法导出 INSERT")
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("当前结果为空，没有可导出的行")
	}
	if maxRows := e.maxRows(); len(rows) > maxRows {
		return "", fmt.Errorf("一次最多导出 %d 行（INSERT 脚本）：可在「设置」调整导出行数上限，或翻页/缩小范围", maxRows)
	}
	schema = sqltext.DefaultTableSchema(conn.Type, schema)

	name, err := sqltext.QualifiedTable(conn.Type, database, schema, table)
	if err != nil {
		return "", err
	}
	tableColumns, err := e.host.Columns(connID, database, schema, table)
	if err != nil {
		return "", err
	}
	types := make(map[string]string, len(tableColumns))
	for _, col := range tableColumns {
		types[strings.ToLower(col.Name)] = col.Type
	}
	return insertScript(conn.Type, name, table, columns, types, rows)
}

// insertScript renders one INSERT per row, with every literal written the way a
// save writes it: the column's declared type decides whether "7" is a number or
// text, and the dialect decides the quoting. Values are matched to columns by
// position, which is the only mapping a result that came out of this table has.
func insertScript(
	dbType string,
	name string,
	table string,
	resultColumns []string,
	types map[string]string,
	rows [][]interface{},
) (string, error) {
	idents := make([]string, len(resultColumns))
	numeric := make([]bool, len(resultColumns))
	seen := make(map[string]bool, len(resultColumns))
	for i, col := range resultColumns {
		lower := strings.ToLower(col)
		if seen[lower] {
			return "", fmt.Errorf("结果里有同名列 %s，无法确定该写入哪个字段", col)
		}
		seen[lower] = true
		colType, ok := types[lower]
		if !ok {
			return "", fmt.Errorf(
				"结果列 %s 不是表 %s 的字段（别名或计算列还原不出 INSERT）", col, table)
		}
		ident, err := sqltext.QuoteIdent(dbType, col)
		if err != nil {
			return "", err
		}
		idents[i] = ident
		// The numeric verdict is a property of the column, not the cell: fold
		// the declared type once here instead of once per row per cell (a
		// 10 000-row export otherwise folds the same five types 50 000 times).
		numeric[i] = sqltext.TypeIsNumeric(colType)
	}

	// The head is the same text in every row: it was re-joined per row before,
	// which is one strings.Join and one throwaway statement string per row for
	// a constant. Rendering into one grown builder instead of a slice of
	// statements plus a final Join also drops the second full copy of the
	// script. CLRS ch17's dynamic-table analysis: appending without a bound
	// costs O(1) amortised but a real doubling copy per grow - paying for the
	// size once up front is cheaper than being clever about it.
	head := "INSERT INTO " + name + " (" + strings.Join(idents, ", ") + ") VALUES ("
	var script strings.Builder
	script.Grow(len(rows) * (len(head) + 32))
	for i, row := range rows {
		if len(row) != len(resultColumns) {
			return "", fmt.Errorf("第 %d 行有 %d 个值，和 %d 列对不上", i+1, len(row), len(resultColumns))
		}
		if i > 0 {
			script.WriteByte('\n')
		}
		script.WriteString(head)
		for j, value := range row {
			literal, err := sdkchanges.NumericColumnLiteral(dbType, numeric[j], value)
			if err != nil {
				return "", fmt.Errorf("第 %d 行的 %s：%w", i+1, resultColumns[j], err)
			}
			if j > 0 {
				script.WriteString(", ")
			}
			script.WriteString(literal)
		}
		script.WriteString(");")
	}
	return script.String(), nil
}

// WorkbookTo streams the rows on screen into w as an xlsx file.
func (e *Exporter) WorkbookTo(w io.Writer, columns []tableproxlsx.Column, rows [][]interface{}) error {
	if len(columns) == 0 {
		return fmt.Errorf("当前结果没有列，无法导出 XLSX")
	}
	if len(rows) == 0 {
		return fmt.Errorf("当前结果为空，没有可导出的行")
	}
	// Ten times the INSERT-script limit, the ratio the two formats always had.
	if max := e.maxRows() * 10; len(rows) > max {
		return fmt.Errorf("一次最多导出 %d 行（XLSX）：可在「设置」调整导出行数上限，或翻页/缩小范围", max)
	}
	return tableproxlsx.WriteWorkbook(w, columns, rows)
}

// Dictionary renders the structure of a database as a Markdown data dictionary
// and returns it with the number of tables it describes.
func (e *Exporter) Dictionary(connID, database string) (doc string, tables int, err error) {
	if _, err := e.host.LiveConnection(connID); err != nil {
		return "", 0, err
	}
	drv, err := e.host.Driver(connID, database)
	if err != nil {
		return "", 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	doc, err = dbcore.ExportDictionary(ctx, drv, "", nil)
	if err != nil {
		return "", 0, err
	}
	return doc, strings.Count(doc, "\n## "), nil
}
