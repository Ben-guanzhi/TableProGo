package main

import (
	"github.com/Ben-guanzhi/dbcore/ddl"

	hostcatalog "github.com/Ben-guanzhi/host-sdk/catalog"
)

// buildCreateTable reconstructs the DDL from catalog rows. It is a reading aid
// rather than a migration tool, so engine-level storage clauses are left out.
// The assembly and the per-engine default normalization live in the shared
// kernel (dbcore/ddl); this file only maps our catalog shapes onto its inputs
// — no DDL dialect knowledge may grow here (INTEGRATION-PLAN P1-7).
func buildCreateTable(dbType, schema, table string, columns []hostcatalog.ColumnInfo, types map[string]string, indexes []hostcatalog.IndexInfo, foreignKeys []hostcatalog.ForeignKeyInfo) string {
	cols := make([]ddl.Column, len(columns))
	for i, column := range columns {
		cols[i] = ddl.Column{
			Name:         column.Name,
			Type:         column.Type,
			Nullable:     column.Nullable,
			DefaultValue: column.DefaultValue,
		}
	}
	idxs := make([]ddl.Index, len(indexes))
	for i, index := range indexes {
		idxs[i] = ddl.Index{
			Name:    index.Name,
			Unique:  index.Unique,
			Primary: index.Primary,
			Columns: index.Columns,
		}
	}
	fks := make([]ddl.ForeignKey, len(foreignKeys))
	for i, fk := range foreignKeys {
		fks[i] = ddl.ForeignKey{
			Name:       fk.Name,
			Columns:    fk.Columns,
			RefSchema:  fk.RefSchema,
			RefTable:   fk.RefTable,
			RefColumns: fk.RefColumns,
			OnDelete:   fk.OnDelete,
			OnUpdate:   fk.OnUpdate,
		}
	}
	return ddl.CreateTable(dbType, schema, table, cols, types, idxs, fks)
}

// normalizeDefault unwraps the parentheses MSSQL wraps around every default and
// trims the padding Oracle adds to expression text — kernel-owned dialect
// knowledge, re-exported here for the structure page's readable column list.
func normalizeDefault(dbType, value string) string {
	return ddl.NormalizeDefault(dbType, value)
}

// GetCreateTableTemplate renders the starter DDL for "新建表". The renderer is
// the built-in DDL viewer extension; with that extension disabled the call
// answers errExtensionDisabled.
func (a *App) GetCreateTableTemplate(dbType, schema string) (string, error) {
	impl, release, err := a.feature(entryDDLTemplate)
	if err != nil {
		return "", err
	}
	defer release()
	return impl.(ddlTemplatePort).CreateTableTemplate(dbType, schema), nil
}
