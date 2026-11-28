// Package changes rebuilds the grid's queued edits into SQL statements.
//
// L2 host-sdk owns the renderer now; this package is a thin adapter that keeps
// the product's import path, type names and API unchanged. All SQL text is
// produced by host-sdk/changes, which delegates every dialect decision to
// dbcore/sqltext.
package changes

import sdk "github.com/Ben-guanzhi/host-sdk/changes"

type CellEdit = sdk.CellEdit
type RowChange = sdk.RowChange
type ChangeSet = sdk.ChangeSet
type Statement = sdk.Statement

const (
	KindUpdate = sdk.KindUpdate
	KindInsert = sdk.KindInsert
	KindDelete = sdk.KindDelete
)

func ValueLiteral(dbType, colType string, value interface{}) (string, error) {
	return sdk.ValueLiteral(dbType, colType, value)
}

func NumericColumnLiteral(dbType string, numeric bool, value interface{}) (string, error) {
	return sdk.NumericColumnLiteral(dbType, numeric, value)
}

func Predicate(dbType, colType, quotedColumn string, value interface{}) (string, error) {
	return sdk.Predicate(dbType, colType, quotedColumn, value)
}

func NumberLiteral(value float64) string { return sdk.NumberLiteral(value) }

func ExactNumberLiteral(text string) (string, bool) { return sdk.ExactNumberLiteral(text) }

func Build(dbType, name string, resultColumns, keyColumns []string, types map[string]string, changes []RowChange) ([]string, error) {
	return sdk.Build(dbType, name, resultColumns, keyColumns, types, changes)
}

func BuildPlan(dbType, name string, resultColumns, keyColumns []string, types map[string]string, changes []RowChange) ([]Statement, error) {
	return sdk.BuildPlan(dbType, name, resultColumns, keyColumns, types, changes)
}

func BuildUpdates(dbType, name string, resultColumns, keyColumns []string, types map[string]string, changes []RowChange) ([]string, error) {
	return sdk.BuildUpdates(dbType, name, resultColumns, keyColumns, types, changes)
}
