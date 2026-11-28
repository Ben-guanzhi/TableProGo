// Package paging adapts the L2 host-sdk paging surface to the grid's
// catalogmodel shapes; call sites and tests are unchanged.
//
// The seek algorithm — which types can round-trip a text cursor, how a composite
// key expands into a portable WHERE, parameter spelling per engine — lives only
// in dbcore via host-sdk. This file is a thin adapter: it maps catalogmodel
// shapes onto the SDK's neutral shapes, nothing more.
package paging

import (
	hostcatalog "github.com/Ben-guanzhi/host-sdk/catalog"
	hostgrid "github.com/Ben-guanzhi/host-sdk/gridmodel"
	hostpaging "github.com/Ben-guanzhi/host-sdk/paging"

	"tablepro-go/internal/catalogmodel"
)

type Kind = hostpaging.Kind

const (
	NotSeekable = hostpaging.NotSeekable
	Integer     = hostpaging.Integer
	Text        = hostpaging.Text
)

type Key = hostpaging.Key

// Keys returns the seek key for the page's primary-key columns, or nil when the
// page must be read by OFFSET. The catalog column shape is adapted at the
// boundary; the algorithm stays in the SDK/kernel.
func Keys(dbType string, columns []catalogmodel.ColumnInfo, columnsErr error) []Key {
	cols := make([]hostcatalog.ColumnInfo, len(columns))
	for i, col := range columns {
		cols[i] = hostcatalog.ColumnInfo{
			Name:         col.Name,
			Type:         col.Type,
			IsPrimaryKey: col.IsPrimaryKey,
		}
	}
	return hostpaging.Keys(dbType, cols, columnsErr)
}

func SeekableKeyType(colType string) Kind { return hostpaging.SeekableKeyType(colType) }

func Order(keys []Key, backward bool) string { return hostpaging.Order(keys, backward) }

func Where(dbType string, keys []Key, cursor []string, backward bool) (string, []interface{}, error) {
	return hostpaging.Where(dbType, keys, cursor, backward)
}

func PageCursors(rows [][]interface{}, keys []Key, columns []catalogmodel.Column) (start, end []string) {
	cols := make([]hostgrid.Column, len(columns))
	for i, col := range columns {
		cols[i] = hostgrid.Column{Name: col.Name}
	}
	return hostpaging.PageCursors(rows, keys, cols)
}

func ReversePage(rows [][]interface{}) { hostpaging.ReversePage(rows) }
