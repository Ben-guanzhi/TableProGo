// Package servermetrics is the built-in "server metrics" extension: a board of
// a connection's server-side running figures (db-dev's metrics board), gathered
// from read-only statements. Every query is a read; an engine the extension
// has no queries for says so instead of answering with nothing.
package servermetrics

import (
	"context"
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/server-metrics.json).
const (
	ID            = "com.bengz.ext.server-metrics"
	EntrypointID  = "server-metrics"
	ActionCollect = "collect"
)

// Metric is one figure on the board.
type Metric struct {
	Group string `json:"group"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Collector is the extension object the host attaches under EntrypointID.
type Collector struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Collector { return &Collector{host: host} }

// Actions implements extension.SQLAction.
func (c *Collector) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{{ID: ActionCollect, Title: "服务器指标"}}
}

// Run implements extension.SQLAction: "collect" with a connId gathers the
// board of that connection.
func (c *Collector) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	if action != ActionCollect {
		return extension.Chunk{}, fmt.Errorf("server metrics: unknown action %q", action)
	}
	connID, _ := args["connId"].(string)
	if connID == "" {
		return extension.Chunk{}, fmt.Errorf("server metrics: no connection given")
	}
	metrics, err := c.Collect(ctx, connID)
	if err != nil {
		return extension.Chunk{}, err
	}
	rows := make([][]any, 0, len(metrics))
	for _, m := range metrics {
		rows = append(rows, []any{m.Group, m.Name, m.Value})
	}
	return extension.Chunk{Columns: []string{"group", "name", "value"}, Rows: rows}, nil
}

// probe is one read-only statement and the metrics its answer produces.
type probe struct {
	// group names the section of the board the figures belong to.
	group string
	// query is a read. It answers either (name, value) pairs or a single value.
	query string
	// name labels a single-value answer; "" means the answer is (name, value) pairs.
	name string
	// engines limits the probe to these engine types; empty means every engine.
	engines []string
}

// engineType is what a probe matches on: the host's engine type with
// protocol-compatible spellings folded onto the base name.
var engineAliases = map[string]string{
	"mariadb": "mysql", "aurora-mysql": "mysql", "psql": "postgresql", "postgres": "postgresql",
	"mssql": "sqlserver", "sql server": "sqlserver",
}

// Collect gathers the board of one connection. One failing probe does not
// fail the others: its row shows the reason, which is what a person reading a
// metrics board needs (a missing privilege is itself a finding).
func (c *Collector) Collect(ctx context.Context, connID string) ([]Metric, error) {
	conn, err := c.host.LiveConnection(connID)
	if err != nil {
		return nil, err
	}
	engine := strings.ToLower(strings.TrimSpace(conn.Type))
	if base, ok := engineAliases[engine]; ok {
		engine = base
	}
	var out []Metric
	for _, p := range probes {
		if !p.appliesTo(engine) {
			continue
		}
		out = append(out, c.run(ctx, connID, p)...)
	}
	if len(out) == 0 {
		out = append(out, Metric{Group: "信息", Name: "不支持", Value: "该引擎暂未提供指标"})
	}
	return out, nil
}

func (p probe) appliesTo(engine string) bool {
	if len(p.engines) == 0 {
		return true
	}
	for _, e := range p.engines {
		if e == engine {
			return true
		}
	}
	return false
}

// run executes one probe and turns its answer into metrics.
func (c *Collector) run(ctx context.Context, connID string, p probe) []Metric {
	res, err := c.host.Query(ctx, connID, "", p.query)
	if err != nil {
		return []Metric{{Group: p.group, Name: p.nameLabel(), Value: shortError(err)}}
	}
	if len(res.Columns) < 1 {
		return []Metric{{Group: p.group, Name: p.nameLabel(), Value: "(无数据)"}}
	}
	if p.name != "" {
		// A single value: the first cell of the first row.
		if len(res.Rows) == 0 || len(res.Rows[0]) == 0 {
			return []Metric{{Group: p.group, Name: p.name, Value: "(无数据)"}}
		}
		return []Metric{{Group: p.group, Name: p.name, Value: cellText(res.Rows[0][0])}}
	}
	// (name, value) pairs: one metric per row.
	out := make([]Metric, 0, len(res.Rows))
	for _, row := range res.Rows {
		name, value := "", ""
		if len(row) > 0 {
			name = cellText(row[0])
		}
		if len(row) > 1 {
			value = cellText(row[1])
		}
		out = append(out, Metric{Group: p.group, Name: name, Value: value})
	}
	if len(out) == 0 {
		out = append(out, Metric{Group: p.group, Name: "(无数据)", Value: ""})
	}
	return out
}

func (p probe) nameLabel() string {
	if p.name != "" {
		return p.name
	}
	return "(查询失败)"
}

func cellText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []byte:
		return strings.TrimSpace(string(x))
	case string:
		return strings.TrimSpace(x)
	default:
		return strings.TrimSpace(fmt.Sprint(x))
	}
}

// shortError keeps the first line and a bounded length: a board row is one
// line, and the driver's error often carries a SQLSTATE prefix worth keeping.
func shortError(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}
