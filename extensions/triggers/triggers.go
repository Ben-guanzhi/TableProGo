// Package triggers is the built-in "trigger reading" extension: the trigger
// list on the structure page and the definition view behind it. The dialect
// recipes live in the kernel (sqltext.TriggersQuery / TriggerDefinitionQuery);
// this package only wires them to a connection — resolve the schema, run the
// query, map the rows.
package triggers

import (
	"fmt"

	"github.com/Ben-guanzhi/dbcore"
	tableprosql "github.com/Ben-guanzhi/dbcore/sqltext"
	sdkcatalog "github.com/Ben-guanzhi/host-sdk/catalog"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/triggers.json).
const (
	ID           = "com.bengz.ext.triggers"
	EntrypointID = "trigger-reader"
)

// Reader is the extension object the host attaches under EntrypointID.
type Reader struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Reader { return &Reader{host: host} }

// TableTriggers lists the triggers of one table. A read failure must not take
// the structure page down with it, so it is logged and answered with an empty
// list rather than returned.
func (r *Reader) TableTriggers(connID, database, schema, table string) []sdkcatalog.TriggerInfo {
	conn, err := r.host.Connection(connID)
	if err != nil {
		r.host.Logf("triggers: %v", err)
		return nil
	}
	query, args, err := tableprosql.TriggersQuery(conn.Type, r.objectSchema(conn, database, schema), table)
	if err != nil {
		r.host.Logf("triggers: %v", err)
		return nil
	}
	rows, err := r.query(connID, database, query, args)
	if err != nil {
		r.host.Logf("triggers: %v", err)
		return nil
	}
	out := make([]sdkcatalog.TriggerInfo, 0, len(rows))
	for _, row := range rows {
		t := sdkcatalog.TriggerInfo{}
		if len(row) > 0 {
			t.Name = cellString(row[0])
		}
		if len(row) > 1 {
			t.Timing = cellString(row[1])
		}
		if len(row) > 2 {
			t.Event = cellString(row[2])
		}
		if len(row) > 3 {
			t.Enabled = cellString(row[3])
		}
		out = append(out, t)
	}
	return out
}

// Definition returns one trigger's definition text.
func (r *Reader) Definition(connID, database, schema, trigger string) (string, error) {
	conn, err := r.host.Connection(connID)
	if err != nil {
		return "", err
	}
	if conn.Type == "redis" {
		return "", fmt.Errorf("Redis 没有触发器")
	}
	query, args, err := tableprosql.TriggerDefinitionQuery(conn.Type, r.objectSchema(conn, database, schema), trigger)
	if err != nil {
		return "", err
	}
	rows, err := r.query(connID, database, query, args)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 || len(rows[0]) == 0 {
		return "", fmt.Errorf("触发器 %s 不存在或已被删除", trigger)
	}
	return cellString(rows[0][0]), nil
}

// objectSchema resolves the namespace of schema-level objects: MySQL uses the
// database as its schema, PostgreSQL defaults to public.
func (r *Reader) objectSchema(conn hostapi.Connection, database, schema string) string {
	if r.host.IsMySQLLike(conn.Type) {
		if schema == "" {
			return database
		}
		return schema
	}
	return tableprosql.DefaultTableSchema(conn.Type, schema)
}

// query runs a read under the host's run registry and returns the rows.
func (r *Reader) query(connID, database, query string, args []interface{}) ([][]dbcore.Value, error) {
	ctx, done := r.host.BeginRun(connID)
	defer done()
	drv, err := r.host.Driver(connID, database)
	if err != nil {
		return nil, err
	}
	bound := make([]dbcore.Value, 0, len(args))
	for _, arg := range args {
		bound = append(bound, dbcore.ValueOf(arg))
	}
	res, err := drv.Execute(ctx, query, bound...)
	if err != nil {
		return nil, err
	}
	return res.Rows, nil
}

// cellString flattens a driver cell into text (nil → empty).
func cellString(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprintf("%v", x)
	}
}
