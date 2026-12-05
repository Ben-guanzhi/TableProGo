// Package explain is the built-in "EXPLAIN" extension: the execution plan of a
// statement, as the grid's text and as the tree of the visual plan view. The
// per-engine statement shapes live in the kernel (sqltext.ExplainQuery /
// ExplainPlanStructured) and the session a plan runs in belongs to the host;
// this package decides which statement to ask for and turns the answer into a
// plan tree.
//
// Nothing here executes the statement being planned — EXPLAIN DELETE does not
// delete — so Safe Mode has no say, and the plan never joins a tab's transaction.
package explain

import (
	"context"
	"fmt"
	"strings"

	tableprosql "github.com/Ben-guanzhi/dbcore/sqltext"

	"github.com/Ben-guanzhi/TableProGo/extensions/explainplan"
	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/explain.json).
const (
	ID           = "com.bengz.ext.explain"
	EntrypointID = "explain"
)

// Reader is the extension object the host attaches under EntrypointID.
type Reader struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Reader { return &Reader{host: host} }

// Query returns the human-readable execution plan of query as a result set.
func (r *Reader) Query(ctx context.Context, connID, query, database string) (hostapi.ResultSet, error) {
	conn, err := r.host.Connection(connID)
	if err != nil {
		return hostapi.ResultSet{}, err
	}
	plan, err := tableprosql.ExplainQuery(conn.Type, query)
	if err != nil {
		return hostapi.ResultSet{}, err
	}
	return r.host.Session(ctx, connID, database, hostapi.Recipe{
		Prepare: plan.Prepare, Query: plan.Query, Cleanup: plan.Cleanup,
	})
}

// Tree returns the same plan as an explainplan.Plan: the tree plus its raw
// payload. It asks the engine for its machine-readable format (JSON, XML or
// rows) so a parser can walk it, where Query asks for the text a grid shows.
//
// Oracle has no structured form, so it answers with Format "text" and the
// caller keeps the grid: pretending to draw a plan we could only read as prose
// would be worse than showing the prose.
func (r *Reader) Tree(ctx context.Context, connID, query, database string) (explainplan.Plan, error) {
	conn, err := r.host.Connection(connID)
	if err != nil {
		return explainplan.Plan{}, err
	}
	recipe, format, ok, err := tableprosql.ExplainPlanStructured(conn.Type, query)
	if err != nil {
		return explainplan.Plan{}, err
	}
	if !ok {
		text, err := r.Query(ctx, connID, query, database)
		if err != nil {
			return explainplan.Plan{}, err
		}
		return *explainplan.TextPlan(resultToText(text)), nil
	}
	result, err := r.host.Session(ctx, connID, database, hostapi.Recipe{
		Prepare: recipe.Prepare, Query: recipe.Query, Cleanup: recipe.Cleanup,
	})
	if err != nil {
		return explainplan.Plan{}, err
	}

	payload := resultToText(result)
	switch format {
	case tableprosql.FormatJSON:
		return derefPlan(explainplan.ParseJSON(payload))
	case tableprosql.FormatRows:
		rows := make([][]string, 0, len(result.Rows))
		for _, row := range result.Rows {
			cells := make([]string, len(row))
			for i, cell := range row {
				cells[i] = cellString(cell)
			}
			rows = append(rows, cells)
		}
		return derefPlan(explainplan.ParseRows(result.Columns, rows))
	case tableprosql.FormatXML:
		return derefPlan(explainplan.ParseXML(payload))
	}
	return explainplan.Plan{}, fmt.Errorf("未知的计划格式 %q", format)
}

// derefPlan turns (Plan, error) into the signature the caller wants.
func derefPlan(p *explainplan.Plan, err error) (explainplan.Plan, error) {
	if err != nil {
		return explainplan.Plan{}, err
	}
	if p == nil {
		return explainplan.Plan{}, fmt.Errorf("计划解析返回空")
	}
	return *p, nil
}

// resultToText flattens a result into the payload string a plan parser reads. A
// plan is either one document in one cell (JSON, XML) or a table (SQLite's rows),
// so both shapes are covered.
func resultToText(result hostapi.ResultSet) string {
	if len(result.Columns) == 1 && len(result.Rows) == 1 && len(result.Rows[0]) == 1 {
		return cellString(result.Rows[0][0])
	}
	var b strings.Builder
	b.WriteString(strings.Join(result.Columns, " | "))
	b.WriteString("\n")
	for _, row := range result.Rows {
		cells := make([]string, len(row))
		for i, c := range row {
			cells[i] = cellString(c)
		}
		b.WriteString(strings.Join(cells, " | "))
		b.WriteString("\n")
	}
	return b.String()
}

// cellString flattens a driver cell into text (nil → empty).
func cellString(v any) string {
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
