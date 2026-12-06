// Package readonly is the built-in "enforced read-only" extension (db-dev's
// RunReadOnly): reads are run inside a transaction the SERVER refuses writes
// in. It is the answer to statements that look like a query and change things
// anyway — SELECT ... FOR UPDATE, SELECT ... INTO OUTFILE, a function call
// with side effects. No client-side classifier can tell those apart from a
// plain SELECT; the server can.
//
// It refuses, with the reason, on an engine that has no such transaction.
// Running the statement unenforced instead would make the guard a decoration:
// a user who turned it on believes reads cannot write.
package readonly

import (
	"context"
	"errors"
	"fmt"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/read-only.json).
const (
	ID           = "com.bengz.ext.read-only"
	EntrypointID = "read-only"
)

// SupportedEngines are the ones whose server enforces a read-only transaction.
// SQLite accepts the flag and ignores it; SQL Server has no such transaction;
// both are excluded rather than trusted.
const SupportedEngines = "MySQL、PostgreSQL"

// Enforcer is the extension object.
type Enforcer struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Enforcer { return &Enforcer{host: host} }

// Actions implements extension.SQLAction.
func (e *Enforcer) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{{ID: "run", Title: "只读强制执行"}, {ID: "supported", Title: "引擎是否支持只读强制"}}
}

// Run implements extension.SQLAction.
//
//	run       Args: connId, database, sql — one read, enforced by the server.
//	supported Args: connId — whether the connection's engine can enforce it.
func (e *Enforcer) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	connID, _ := args["connId"].(string)
	switch action {
	case "supported":
		conn, err := e.host.LiveConnection(connID)
		if err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"supported", "engine"}, Rows: [][]any{{hostapi.ServerEnforcesReadOnly(conn.Type), conn.Type}}}, nil
	case "run":
		database, _ := args["database"].(string)
		sql, _ := args["sql"].(string)
		res, err := e.host.QueryReadOnly(ctx, connID, database, sql)
		if err != nil {
			// An engine without a read-only transaction is a refusal, not a
			// failure of this one statement: say so and what the user can do.
			if errors.Is(err, hostapi.ErrNotEnforced) {
				return extension.Chunk{}, fmt.Errorf("%w：%v。该语句未执行。%s 支持只读强制，其余引擎请关闭「只读强制执行」", errReadOnlyUnsupported, err, SupportedEngines)
			}
			return extension.Chunk{}, err
		}
		rows := make([][]any, 0, len(res.Rows))
		rows = append(rows, res.Rows...)
		return extension.Chunk{Columns: res.Columns, Rows: rows}, nil
	}
	return extension.Chunk{}, fmt.Errorf("read-only: unknown action %q", action)
}

// errReadOnlyUnsupported marks a refusal for lack of engine support.
var errReadOnlyUnsupported = errors.New("该引擎无法强制只读执行")
