package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fakeHost has one saved connection that is closed until opened.
type fakeHost struct {
	hostapi.Base
	live     bool
	opens    int
	queries  []string
	engine   string
	answer   hostapi.ResultSet
	openFail bool
}

func (h *fakeHost) Connections() ([]hostapi.Connection, error) {
	return []hostapi.Connection{{ID: "a", Name: "prod", Type: "postgresql"}, {ID: "b", Name: "local", Type: "sqlite"}}, nil
}
func (h *fakeHost) LiveConnection(string) (hostapi.Connection, error) {
	if !h.live {
		return hostapi.Connection{}, errors.New("not connected")
	}
	return hostapi.Connection{ID: "a", Type: h.engine}, nil
}
func (h *fakeHost) OpenConnection(string) error {
	h.opens++
	if h.openFail {
		return errors.New("password rejected")
	}
	h.live = true
	return nil
}
func (h *fakeHost) Query(_ context.Context, _, database string, sql string) (hostapi.ResultSet, error) {
	h.queries = append(h.queries, database+"|"+sql)
	return h.answer, nil
}

func TestListShowsTheSavedConnections(t *testing.T) {
	chunk, err := New(&fakeHost{}).Run(context.Background(), "list", nil)
	if err != nil || len(chunk.Rows) != 2 || chunk.Rows[0][1] != "prod" {
		t.Errorf("list = %+v, %v", chunk, err)
	}
}

func TestQueryOpensTheConnectionOnceAndCapsTheRows(t *testing.T) {
	h := &fakeHost{answer: hostapi.ResultSet{Columns: []string{"n"}, Rows: [][]any{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}}}}
	chunk, err := New(h).Run(context.Background(), "query", map[string]any{"connId": "a", "sql": "SELECT n FROM t", "limit": float64(2)})
	if err != nil {
		t.Fatal(err)
	}
	if h.opens != 1 {
		t.Errorf("opened %d times, want once", h.opens)
	}
	if len(h.queries) != 1 || h.queries[0] != "|SELECT n FROM t" {
		t.Errorf("queries = %v", h.queries)
	}
	if len(chunk.Rows) != 2 || len(chunk.Columns) != 1 {
		t.Errorf("chunk = %d columns, %d rows; want 1 and 2", len(chunk.Columns), len(chunk.Rows))
	}

	// A second query on the now-open connection does not open it again.
	if _, err := New(h).Run(context.Background(), "query", map[string]any{"connId": "a", "sql": "SELECT 2"}); err != nil || h.opens != 1 {
		t.Errorf("second query: %v, opens = %d", err, h.opens)
	}
}

func TestTheDefaultAndMaximumLimits(t *testing.T) {
	if limitOf(nil) != DefaultLimit || limitOf(map[string]any{"limit": float64(0)}) != DefaultLimit {
		t.Error("no limit means the default")
	}
	if limitOf(map[string]any{"limit": float64(999999)}) != MaxLimit || limitOf(map[string]any{"limit": 50}) != 50 {
		t.Error("the cap is bounded")
	}
}

// A table name typed on a command line is an identifier, quoted for the
// connection's engine: it cannot carry SQL of its own.
func TestDumpQuotesTheTableForTheEngine(t *testing.T) {
	cases := map[string]string{
		"postgresql": `SELECT * FROM "public"."orders"`,
		"mysql":      "SELECT * FROM `orders`",
		"sqlserver":  "SELECT * FROM [dbo].[orders]",
	}
	for engine, want := range cases {
		h := &fakeHost{engine: engine}
		if _, err := New(h).Run(context.Background(), "dump", map[string]any{"connId": "a", "table": "orders"}); err != nil {
			t.Errorf("%s: %v", engine, err)
			continue
		}
		if got := strings.TrimPrefix(h.queries[len(h.queries)-1], "|"); got != want {
			t.Errorf("%s: query = %q, want %q", engine, got, want)
		}
	}
	// A name that tries to be SQL stays one identifier.
	h := &fakeHost{engine: "postgresql"}
	New(h).Run(context.Background(), "dump", map[string]any{"connId": "a", "table": "t; DROP TABLE x"})
	if got := h.queries[0]; got != `|SELECT * FROM "public"."t; DROP TABLE x"` {
		t.Errorf("an injected table name = %q", got)
	}
}

func TestAFailedOpenAndBadInputAreRefused(t *testing.T) {
	h := &fakeHost{openFail: true}
	_, err := New(h).Run(context.Background(), "query", map[string]any{"connId": "a", "sql": "SELECT 1"})
	if err == nil || !strings.Contains(err.Error(), "打开连接") {
		t.Errorf("a failed open = %v, want it named", err)
	}
	r := New(&fakeHost{})
	if _, err := r.Run(context.Background(), "query", map[string]any{"connId": "a"}); err == nil {
		t.Error("a query without sql must be refused")
	}
	if _, err := r.Run(context.Background(), "dump", map[string]any{"connId": "a"}); err == nil {
		t.Error("a dump without a table must be refused")
	}
	if _, err := r.Run(context.Background(), "bogus", nil); err == nil {
		t.Error("an unknown action must be refused")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
