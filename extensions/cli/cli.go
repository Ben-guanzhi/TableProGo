// Package cli is the built-in "command line" extension (db-dev's tabula-cli):
// the three things a script needs — which connections are saved, run a query
// on one of them, dump a table — answered without a window.
//
// Every statement is a read. It goes through the host's read-only extension
// query, so a script holding the CLI can never change data; a write is the
// interactive application's job, where Safe Mode and the review dialog apply.
package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/dbcore/sqltext"
	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/cli.json).
const (
	ID           = "com.bengz.ext.cli"
	EntrypointID = "cli"
)

// DefaultLimit caps a query's answer when the caller names none. A script
// usually wants a few rows; a whole table is what dump is for.
const DefaultLimit = 200

// MaxLimit is the most a caller may ask for in one go.
const MaxLimit = 10000

// Runner is the extension object.
type Runner struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Runner { return &Runner{host: host} }

// Actions implements extension.SQLAction.
func (r *Runner) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{
		{ID: "list", Title: "已保存的连接"},
		{ID: "query", Title: "执行查询"},
		{ID: "dump", Title: "导出表"},
	}
}

// Run implements extension.SQLAction.
//
//	list  — id, name, type, host of every saved connection
//	query — Args: connId, sql, database?, limit?
//	dump  — Args: connId, table, schema?, database?, limit?
//
// query and dump return the answer's own columns.
func (r *Runner) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	switch action {
	case "list":
		conns, err := r.host.Connections()
		if err != nil {
			return extension.Chunk{}, err
		}
		rows := make([][]any, 0, len(conns))
		for _, c := range conns {
			rows = append(rows, []any{c.ID, c.Name, c.Type})
		}
		return extension.Chunk{Columns: []string{"id", "name", "type"}, Rows: rows}, nil
	case "query":
		connID, sql := str(args["connId"]), str(args["sql"])
		if connID == "" || strings.TrimSpace(sql) == "" {
			return extension.Chunk{}, fmt.Errorf("query 需要 connId 和 sql")
		}
		return r.run(ctx, connID, str(args["database"]), sql, limitOf(args))
	case "dump":
		connID, table := str(args["connId"]), str(args["table"])
		if connID == "" || strings.TrimSpace(table) == "" {
			return extension.Chunk{}, fmt.Errorf("dump 需要 connId 和 table")
		}
		conn, err := r.open(ctx, connID)
		if err != nil {
			return extension.Chunk{}, err
		}
		database, schema := str(args["database"]), str(args["schema"])
		// The table name is quoted by the kernel for the connection's engine:
		// an identifier typed on a command line is data, never syntax.
		name, err := tableRef(conn.Type, database, schema, table)
		if err != nil {
			return extension.Chunk{}, err
		}
		return r.run(ctx, connID, database, "SELECT * FROM "+name, limitOf(args))
	}
	return extension.Chunk{}, fmt.Errorf("cli: unknown action %q", action)
}

// run executes one read on a connection that is opened if necessary.
func (r *Runner) run(ctx context.Context, connID, database, sql string, limit int) (extension.Chunk, error) {
	if _, err := r.open(ctx, connID); err != nil {
		return extension.Chunk{}, err
	}
	res, err := r.host.Query(ctx, connID, database, sql)
	if err != nil {
		return extension.Chunk{}, err
	}
	if limit > 0 && len(res.Rows) > limit {
		res.Rows = res.Rows[:limit]
	}
	rows := make([][]any, 0, len(res.Rows))
	rows = append(rows, res.Rows...)
	return extension.Chunk{Columns: res.Columns, Rows: rows}, nil
}

// open makes sure the connection is live: it tries the query path first, and
// connects only when the connection is not open.
func (r *Runner) open(ctx context.Context, connID string) (hostapi.Connection, error) {
	conn, err := r.host.LiveConnection(connID)
	if err == nil {
		return conn, nil
	}
	if cerr := r.host.OpenConnection(connID); cerr != nil {
		return hostapi.Connection{}, fmt.Errorf("打开连接 %s: %w", connID, cerr)
	}
	return r.host.LiveConnection(connID)
}

// tableRef quotes a table reference for the connection's engine, mirroring
// sqltext's dialect table (MySQL database.table, SQL Server
// database.schema.table, PostgreSQL schema.table, the rest the bare table).
//
// Unlike sqltext.QualifiedTable it omits the parts the caller left empty: a
// command line does not always name a schema, and the session's own defaults
// then apply. sqltext's helper requires every part, which suits catalog
// queries — where an empty schema means "I do not know which schema" — but
// not this call shape.
func tableRef(engine, database, schema, table string) (string, error) {
	kind := sqltext.Normalize(engine)
	schema = sqltext.DefaultTableSchema(kind, schema)
	var parts []string
	switch kind {
	case sqltext.MySQL:
		parts = []string{database, table}
	case sqltext.SQLServer:
		parts = []string{database, schema, table}
	case sqltext.Postgres:
		parts = []string{schema, table}
	default: // sqlite, oracle, dm: a table is named on its own
		parts = []string{table}
	}
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		q, err := sqltext.QuoteIdent(kind, p)
		if err != nil {
			return "", err
		}
		quoted = append(quoted, q)
	}
	if len(quoted) == 0 {
		return "", fmt.Errorf("dump 需要一个表名")
	}
	return strings.Join(quoted, "."), nil
}

// limitOf reads the requested row cap: 0 or absent means DefaultLimit.
func limitOf(args map[string]any) int {
	switch n := args["limit"].(type) {
	case float64:
		if n > 0 {
			return int(min(n, MaxLimit))
		}
	case int:
		if n > 0 {
			return min(n, MaxLimit)
		}
	}
	return DefaultLimit
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
