package readonly

import (
	"context"
	"errors"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

type fakeHost struct {
	hostapi.Base
	engine  string
	queries []string
	answer  hostapi.ResultSet
	err     error
}

func (h *fakeHost) LiveConnection(string) (hostapi.Connection, error) {
	return hostapi.Connection{ID: "c1", Type: h.engine}, nil
}
func (h *fakeHost) QueryReadOnly(_ context.Context, _, _, sql string) (hostapi.ResultSet, error) {
	h.queries = append(h.queries, sql)
	return h.answer, h.err
}

func TestARunGoesThroughTheEnforcedPath(t *testing.T) {
	h := &fakeHost{engine: "postgresql", answer: hostapi.ResultSet{Columns: []string{"n"}, Rows: [][]any{{int64(1)}}}}
	chunk, err := New(h).Run(context.Background(), "run", map[string]any{"connId": "c1", "sql": "SELECT 1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.queries) != 1 || h.queries[0] != "SELECT 1" || len(chunk.Columns) != 1 || len(chunk.Rows) != 1 {
		t.Errorf("queries = %v, chunk = %+v", h.queries, chunk)
	}
}

// The server's refusal comes back as the statement's error, untouched: the
// point of the extension is that the server, not this code, says no.
func TestTheServersRefusalIsReportedAsIs(t *testing.T) {
	h := &fakeHost{engine: "postgresql", err: errors.New("cannot execute SELECT FOR UPDATE in a read-only transaction")}
	_, err := New(h).Run(context.Background(), "run", map[string]any{"connId": "c1", "sql": "SELECT * FROM t FOR UPDATE"})
	if err == nil || err.Error() != "cannot execute SELECT FOR UPDATE in a read-only transaction" {
		t.Errorf("err = %v, want the server's message", err)
	}
}

// An engine without a read-only transaction refuses and says why, naming the
// engines that can: the user learns what to do instead of seeing a dead end.
func TestAnUnsupportedEngineRefusesAndExplains(t *testing.T) {
	h := &fakeHost{engine: "sqlite", err: hostapi.ErrNotEnforced}
	_, err := New(h).Run(context.Background(), "run", map[string]any{"connId": "c1", "sql": "SELECT 1"})
	if err == nil {
		t.Fatalf("sqlite: err = %v, want a refusal", err)
	}
	for _, want := range []string{"无法强制只读执行", "未执行", "MySQL", "PostgreSQL"} {
		if !contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
}

func TestSupportedReportsByEngine(t *testing.T) {
	for engine, want := range map[string]bool{"mysql": true, "PostgreSQL": true, "mariadb": true, "sqlite": false, "sqlserver": false, "oracle": false, "redis": false} {
		chunk, err := New(&fakeHost{engine: engine}).Run(context.Background(), "supported", map[string]any{"connId": "c1"})
		if err != nil || chunk.Rows[0][0] != want {
			t.Errorf("%s = %v (%v), want %v", engine, chunk.Rows, err, want)
		}
	}
	if _, err := New(&fakeHost{}).Run(context.Background(), "bogus", nil); err == nil {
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
