package tabscheme

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

func TestParseReadsBothActions(t *testing.T) {
	link, err := Parse("tabula://open?conn=c1&db=shop&table=orders")
	if err != nil {
		t.Fatal(err)
	}
	if link.Action != "open" || link.Conn != "c1" || link.Database != "shop" || link.Table != "orders" || link.Limit != DefaultLimit {
		t.Errorf("open link = %+v", link)
	}
	// The host and the action are case-insensitive; a trailing slash and the
	// "database" spelling are both accepted. Parameter names are not: they are
	// the contract a link author reads.
	link, err = Parse("TABULA:///Query?conn=c1&database=shop&sql=SELECT+1&limit=5")
	if err != nil {
		t.Fatal(err)
	}
	if link.Action != "query" || link.Database != "shop" || link.SQL != "SELECT 1" || link.Limit != 5 {
		t.Errorf("query link = %+v", link)
	}
	// A limit above the cap is clamped, not refused.
	link, err = Parse("tabula://query?conn=c1&sql=SELECT+1&limit=999999")
	if err != nil || link.Limit != MaxLimit {
		t.Errorf("limit = %d, %v", link.Limit, err)
	}
}

func TestParseRefusesWhatItCannotDo(t *testing.T) {
	cases := map[string]string{
		"其他协议":        "https://example.com/open?conn=c1",
		"缺动作":         "tabula://",
		"未知动作":        "tabula://delete?conn=c1",
		"open 缺 conn": "tabula://open?db=shop",
		"query 缺 sql": "tabula://query?conn=c1",
		"导入是写操作":      "tabula://import?conn=c1&table=t&url=http://x/y.csv",
		"坏 limit":     "tabula://query?conn=c1&sql=SELECT+1&limit=abc",
	}
	for name, raw := range cases {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: %q 被接受了", name, raw)
		}
	}
}

// fakeHost keeps one saved connection and answers reads from a script.
type fakeHost struct {
	hostapi.Base
	live   bool
	opens  int
	answer hostapi.ResultSet
	query  string
}

func (h *fakeHost) LiveConnection(string) (hostapi.Connection, error) {
	if !h.live {
		return hostapi.Connection{}, errors.New("not connected")
	}
	return hostapi.Connection{ID: "c1", Name: "prod", Type: "postgresql"}, nil
}
func (h *fakeHost) OpenConnection(string) error { h.opens++; h.live = true; return nil }
func (h *fakeHost) Query(_ context.Context, _, _ string, sql string) (hostapi.ResultSet, error) {
	h.query = sql
	return h.answer, nil
}

func run(t *testing.T, r *Runner, action string, args map[string]any) (cols []string, rows [][]any) {
	t.Helper()
	chunk, err := r.Run(context.Background(), action, args)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return chunk.Columns, chunk.Rows
}

func TestParseActionAnswersTheLinkParts(t *testing.T) {
	cols, rows := run(t, New(&fakeHost{}), "parse", map[string]any{"url": "tabula://query?conn=c1&sql=SELECT%201"})
	if len(rows) != 1 || rows[0][0] != "query" || rows[0][1] != "c1" || rows[0][4] != "SELECT 1" {
		t.Errorf("parse = %v %v", cols, rows)
	}
	// A link that does not parse is an error, not an empty answer.
	if _, err := New(&fakeHost{}).Run(context.Background(), "parse", map[string]any{"url": "tabula://import?conn=c1"}); err == nil {
		t.Error("the import action parsed")
	}
}

func TestOpenConnectsAndQueryReads(t *testing.T) {
	h := &fakeHost{answer: hostapi.ResultSet{Columns: []string{"n"}, Rows: [][]any{{int64(1)}, {int64(2)}, {int64(3)}}}}
	cols, rows := run(t, New(h), "open", map[string]any{"connId": "c1", "database": "shop", "table": "orders"})
	if h.opens != 1 || len(rows) != 1 || rows[0][1] != "prod" || rows[0][2] != "postgresql" {
		t.Errorf("open = %v %v, opens %d", cols, rows, h.opens)
	}

	cols, rows = run(t, New(h), "query", map[string]any{"connId": "c1", "sql": "SELECT n FROM t", "limit": float64(2)})
	if h.query != "SELECT n FROM t" || len(cols) != 1 || len(rows) != 2 {
		t.Errorf("query = %v %v, ran %q", cols, rows, h.query)
	}
	// An already-open connection is not opened again.
	if _, err := New(h).Run(context.Background(), "query", map[string]any{"connId": "c1", "sql": "SELECT 2"}); err != nil || h.opens != 1 {
		t.Errorf("second query: %v, opens = %d", err, h.opens)
	}
}

func TestBadInputIsRefused(t *testing.T) {
	r := New(&fakeHost{})
	if _, err := r.Run(context.Background(), "query", map[string]any{"connId": "c1"}); err == nil {
		t.Error("a query without sql must be refused")
	}
	if _, err := r.Run(context.Background(), "open", map[string]any{}); err == nil {
		t.Error("an open without connId must be refused")
	}
	if _, err := r.Run(context.Background(), "bogus", nil); err == nil || !strings.Contains(err.Error(), "unknown action") {
		t.Errorf("an unknown action = %v", err)
	}
}
