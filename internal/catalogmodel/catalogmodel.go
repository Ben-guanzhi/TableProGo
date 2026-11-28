// Package catalogmodel holds the metadata shapes the clients exchange with the
// kernel: tables, columns, indexes, foreign keys and the reconstructed DDL.
//
// L2 host-sdk owns these shapes now; this package keeps the product's import
// path and type names via type aliases, so existing code and JSON tags are
// unchanged. Column stays local: it is a result-grid shape, not a catalog one.
package catalogmodel

import sdk "github.com/Ben-guanzhi/host-sdk/catalog"

type TableInfo = sdk.TableInfo
type ColumnInfo = sdk.ColumnInfo
type IndexInfo = sdk.IndexInfo
type ForeignKeyInfo = sdk.ForeignKeyInfo
type TableStructure = sdk.TableStructure
type PartitionInfo = sdk.PartitionInfo
type EnumTypeInfo = sdk.EnumTypeInfo
type CheckInfo = sdk.CheckInfo
type RoutineInfo = sdk.RoutineInfo
type TriggerInfo = sdk.TriggerInfo

// Column is one result column as the grid names it. It is kept here because
// host-sdk/catalog models persisted catalog objects, not result columns.
type Column struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Nullable  bool   `json:"nullable"`
	Table     string `json:"table,omitempty"`
	IsDecimal bool   `json:"isDecimal,omitempty"`
}
