package main

import "context"

// Execution plans are served by the built-in EXPLAIN extension (entrypoint
// explain). The App keeps its historical API: a grid for the text plan and an
// opaque tree for the visual view. The host owns the session a plan runs in
// (extensionHost.Session in extensions_register.go); the extension chooses the
// statement and reads the answer.

const entryExplain = "explain"

type explainPort interface {
	// Query returns the human-readable plan as a grid.
	Query(ctx context.Context, connID, query, database string) (QueryResult, error)
	// Tree returns the plan tree. The value is opaque to the host: it is
	// serialized to the client as the extension produced it.
	Tree(ctx context.Context, connID, query, database string) (any, error)
}

// ExplainQuery returns the execution plan of query against database, rendered
// as a result grid. Nothing in a plan executes the statement — EXPLAIN DELETE
// does not delete — so Safe Mode has no say here, and the plan does not join a
// tab's transaction.
func (a *App) ExplainQuery(connID string, query string, database string) QueryResult {
	impl, release, err := a.feature(entryExplain)
	if err != nil {
		return QueryResult{Error: err.Error()}
	}
	defer release()
	result, err := impl.(explainPort).Query(context.Background(), connID, query, database)
	if err != nil {
		return QueryResult{Error: err.Error()}
	}
	return result
}

// ExplainPlanTree returns the same plan as a tree plus its raw payload, for
// the visual plan view.
func (a *App) ExplainPlanTree(connID string, query string, database string) (any, error) {
	impl, release, err := a.feature(entryExplain)
	if err != nil {
		return nil, err
	}
	defer release()
	return impl.(explainPort).Tree(context.Background(), connID, query, database)
}

// columnNames returns the display names of a result's columns.
func columnNames(columns []Column) []string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = c.Name
	}
	return out
}
