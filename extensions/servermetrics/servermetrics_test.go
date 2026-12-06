package servermetrics

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fakeHost answers LiveConnection for a chosen engine and records the queries
// the extension runs, answering each from a scripted table.
type fakeHost struct {
	hostapi.Base
	engine  string
	queries []string
	answers map[string]hostapi.ResultSet
	fail    map[string]error
}

func (h *fakeHost) LiveConnection(string) (hostapi.Connection, error) {
	return hostapi.Connection{ID: "c1", Type: h.engine}, nil
}

func (h *fakeHost) Query(_ context.Context, _, _ string, sql string) (hostapi.ResultSet, error) {
	h.queries = append(h.queries, sql)
	if err, ok := h.fail[sql]; ok {
		return hostapi.ResultSet{}, err
	}
	return h.answers[sql], nil
}

var _ hostapi.Host = (*fakeHost)(nil)

func twoColumns(pairs ...string) hostapi.ResultSet {
	res := hostapi.ResultSet{Columns: []string{"name", "value"}}
	for i := 0; i+1 < len(pairs); i += 2 {
		res.Rows = append(res.Rows, []any{pairs[i], pairs[i+1]})
	}
	return res
}

func oneColumn(v any) hostapi.ResultSet {
	return hostapi.ResultSet{Columns: []string{"v"}, Rows: [][]any{{v}}}
}

// Only the connection's own engine is probed: a MySQL board must not send
// pg_stat queries to a MySQL server.
func TestCollectRunsOnlyTheEnginesProbes(t *testing.T) {
	h := &fakeHost{engine: "mysql", answers: map[string]hostapi.ResultSet{
		"SHOW GLOBAL STATUS LIKE 'Threads_connected'": twoColumns("Threads_connected", "7"),
		"SELECT VERSION()": oneColumn("8.4.0"),
	}}
	c := New(h)
	metrics, err := c.Collect(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range h.queries {
		upper := strings.ToUpper(q)
		if strings.Contains(upper, "PG_") || strings.Contains(upper, "SYS.DM_") || strings.Contains(upper, "V$") {
			t.Errorf("a MySQL board ran a foreign query: %s", q)
		}
	}
	if len(h.queries) != 7 {
		t.Errorf("%d queries for MySQL, want 7", len(h.queries))
	}
	found := map[string]string{}
	for _, m := range metrics {
		found[m.Group+"/"+m.Name] = m.Value
	}
	if found["服务器/Threads_connected"] != "7" || found["版本/版本"] != "8.4.0" {
		t.Errorf("board = %v", found)
	}
}

// A protocol-compatible spelling folds onto the base engine.
func TestEngineAliases(t *testing.T) {
	for engine, want := range map[string]int{"mariadb": 7, "MySQL": 7, "postgres": 6, "postgresql": 6, "sqlite": 4, "oracle": 3, "sqlserver": 5} {
		h := &fakeHost{engine: engine}
		if _, err := New(h).Collect(context.Background(), "c1"); err != nil {
			t.Fatal(err)
		}
		if len(h.queries) != want {
			t.Errorf("%s: %d queries, want %d", engine, len(h.queries), want)
		}
	}
}

// A failing probe is one row with the reason, not a failed board: on a server
// where the user lacks a privilege, that is exactly what they need to see.
func TestOneFailingProbeDoesNotFailTheBoard(t *testing.T) {
	missing := "SELECT COUNT(*) FROM information_schema.PROCESSLIST"
	h := &fakeHost{
		engine: "mysql",
		answers: map[string]hostapi.ResultSet{
			"SELECT VERSION()": oneColumn([]byte("8.4.0")),
		},
		fail: map[string]error{missing: errors.New("SELECT command denied to user 'ro'\nsecond line")},
	}
	metrics, err := New(h).Collect(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	var denied, version *Metric
	for i := range metrics {
		if metrics[i].Name == "活跃连接数" {
			denied = &metrics[i]
		}
		if metrics[i].Name == "版本" {
			version = &metrics[i]
		}
	}
	if denied == nil || !strings.Contains(denied.Value, "command denied") || strings.Contains(denied.Value, "second line") {
		t.Errorf("the failed probe = %+v, want its first error line", denied)
	}
	if version == nil || version.Value != "8.4.0" {
		t.Errorf("[]byte answers must arrive as text, got %+v", version)
	}
}

// An engine with no probes says so in one row instead of an empty board.
func TestUnknownEngineSaysSo(t *testing.T) {
	h := &fakeHost{engine: "redis"}
	metrics, err := New(h).Collect(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(metrics) != 1 || metrics[0].Name != "不支持" || len(h.queries) != 0 {
		t.Errorf("board for redis = %+v after %d queries", metrics, len(h.queries))
	}
}

func TestCollectNeedsALiveConnection(t *testing.T) {
	h := &fakeHost{engine: "mysql"}
	h.fail = nil
	// A closed connection: LiveConnection answers the base's error.
	closed := struct{ hostapi.Base }{}
	if _, err := New(closed).Collect(context.Background(), "c1"); err == nil {
		t.Error("a connection that is not open must be an error, not an empty board")
	}
}

// The sql-action entry: the action is dispatched with a connId and returns the
// board as a grid.
func TestRunAction(t *testing.T) {
	h := &fakeHost{engine: "sqlite", answers: map[string]hostapi.ResultSet{
		"SELECT sqlite_version()": oneColumn("3.45.0"),
		"PRAGMA page_size":        oneColumn(int64(4096)),
		"PRAGMA page_count":       oneColumn(nil),
		"PRAGMA freelist_count":   oneColumn(int64(12)),
	}}
	c := New(h)
	if len(c.Actions()) != 1 || c.Actions()[0].ID != ActionCollect {
		t.Fatalf("actions = %+v", c.Actions())
	}
	chunk, err := c.Run(context.Background(), ActionCollect, map[string]any{"connId": "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk.Columns) != 3 || len(chunk.Rows) != 4 {
		t.Fatalf("chunk = %d columns, %d rows; want 3 and 4", len(chunk.Columns), len(chunk.Rows))
	}
	// NULL is an empty cell, and integers render as plain digits.
	if chunk.Rows[1][2] != "4096" || chunk.Rows[2][2] != "" {
		t.Errorf("rows = %v", chunk.Rows)
	}
	if _, err := c.Run(context.Background(), ActionCollect, map[string]any{}); err == nil {
		t.Error("no connection must be refused")
	}
	if _, err := c.Run(context.Background(), "bogus", map[string]any{"connId": "c1"}); err == nil {
		t.Error("an unknown action must be refused")
	}
}

// The extension is attached as a sql-action, so it must satisfy the runtime's
// interface — checked here rather than only by the manifest's type string.
var _ extension.SQLAction = (*Collector)(nil)
