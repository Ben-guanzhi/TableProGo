package main

import (
	"context"
	"time"
)

// enforcedRead runs one read through the read-only extension and applies the
// row cap. The extension answers with the server's own refusal when the
// statement writes, so what comes back is either real rows or a real error.
//
// A statement the user runs with the switch on must never fall through to the
// ordinary path: if the extension is disabled, that is reported, not worked
// around — otherwise turning the extension off would quietly turn the guard off.
func (a *App) enforcedRead(ctx context.Context, conn *Connection, database, query string, limit int, start time.Time) QueryResult {
	impl, release, err := a.feature(entryReadOnly)
	if err != nil {
		return QueryResult{Error: "已开启「只读强制执行」，但内置扩展已禁用：" + err.Error()}
	}
	defer release()
	chunk, err := impl.(enforcedReadPort).Run(ctx, "run", map[string]any{
		"connId": conn.ID, "database": database, "sql": query,
	})
	if err != nil {
		return QueryResult{Error: err.Error(), ExecutionTime: time.Since(start).Seconds()}
	}
	result := QueryResult{Rows: chunk.Rows, RowCount: len(chunk.Rows), ExecutionTime: time.Since(start).Seconds()}
	result.Columns = make([]Column, len(chunk.Columns))
	for i, name := range chunk.Columns {
		result.Columns[i] = Column{Name: name}
	}
	// The whole answer was fetched, so an over-long one is known to be cut.
	if limit > 0 && len(result.Rows) > limit {
		result.Rows = result.Rows[:limit]
		result.RowCount = limit
		result.Truncated = true
	}
	return result
}
