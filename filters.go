package main

// The filter bar's WHERE rendering lives in host-sdk/filters (ADR-005); the
// aliases keep the call sites (query.go, changes.go, the API) unchanged.

import (
	hostcatalog "github.com/Ben-guanzhi/host-sdk/catalog"
	hostfilters "github.com/Ben-guanzhi/host-sdk/filters"
)

// TableFilter is one condition of the data page's filter bar.
type TableFilter = hostfilters.Condition

// The comparisons the bar offers.
const (
	filterEq       = hostfilters.Eq
	filterNe       = hostfilters.Ne
	filterGT       = hostfilters.GT
	filterGTE      = hostfilters.GTE
	filterLT       = hostfilters.LT
	filterLTE      = hostfilters.LTE
	filterContains = hostfilters.Contains
	filterIsNull   = hostfilters.IsNull
	filterNotNull  = hostfilters.NotNull
)

// tableWhere renders the bar's conditions into the WHERE of the data page's
// query, reading the catalog first.
func (a *App) tableWhere(connID, database, schema, table string, list []TableFilter) (string, error) {
	if len(list) == 0 {
		return "", nil
	}
	conn, err := a.connection(connID)
	if err != nil {
		return "", err
	}
	schema = defaultSchema(conn.Type, schema)
	columns, err := a.GetColumns(connID, database, schema, table)
	if err != nil {
		return "", err
	}
	return tableWhereFrom(conn, table, columns, list)
}

// tableWhereFrom renders the conditions from columns that were read once
// already: a data page needs the same catalog rows for its key ORDER BY and its
// filter WHERE, and used to fetch them twice.
func tableWhereFrom(conn *Connection, table string, columns []ColumnInfo, list []TableFilter) (string, error) {
	cols := make([]hostcatalog.ColumnInfo, len(columns))
	for i, col := range columns {
		cols[i] = hostcatalog.ColumnInfo{Name: col.Name, Type: col.Type}
	}
	return hostfilters.Where(conn.Type, table, cols, list)
}
