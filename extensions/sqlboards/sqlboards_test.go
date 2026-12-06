package sqlboards

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/extension"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fakeHost keeps the boards on disk and answers queries from a script.
type fakeHost struct {
	hostapi.Base
	dir     string
	answers map[string]hostapi.ResultSet
	fail    map[string]string
	queries []string
}

func (h *fakeHost) DataPath(extensionID, name string) string {
	return filepath.Join(h.dir, extensionID, name)
}
func (h *fakeHost) WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
func (h *fakeHost) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
func (h *fakeHost) Query(_ context.Context, _, _ string, sql string) (hostapi.ResultSet, error) {
	h.queries = append(h.queries, sql)
	if msg, ok := h.fail[sql]; ok {
		return hostapi.ResultSet{}, errString(msg)
	}
	return h.answers[sql], nil
}

type errString string

func (e errString) Error() string { return string(e) }

func newBoards(t *testing.T) (*Boards, *fakeHost) {
	t.Helper()
	h := &fakeHost{dir: t.TempDir(), answers: map[string]hostapi.ResultSet{}, fail: map[string]string{}}
	return New(h), h
}

func run(t *testing.T, b *Boards, action string, args map[string]any) extension.Chunk {
	t.Helper()
	chunk, err := b.Run(context.Background(), action, args)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return chunk
}

func TestSaveListAndDeleteABoard(t *testing.T) {
	b, _ := newBoards(t)
	if len(run(t, b, "list", nil).Rows) != 0 {
		t.Error("a new installation has boards")
	}
	chunk := run(t, b, "save", map[string]any{"board": map[string]any{
		"name": "daily", "cards": []any{map[string]any{"title": "orders", "sql": "SELECT status, COUNT(*) FROM orders GROUP BY status"}},
	}})
	var saved Board
	if err := json.Unmarshal([]byte(chunk.Rows[0][0].(string)), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ID == "" || len(saved.Cards) != 1 || saved.Cards[0].ID == "" {
		t.Fatalf("saved = %+v: board and cards need ids", saved)
	}

	// Saving with the id replaces; without it adds.
	saved.Name = "weekly"
	run(t, b, "save", map[string]any{"board": saved})
	if got := len(run(t, b, "list", nil).Rows); got != 1 {
		t.Errorf("%d boards after re-saving with an id, want 1", got)
	}
	run(t, b, "save", map[string]any{"board": `{"name":"other","cards":[]}`})
	if got := len(run(t, b, "list", nil).Rows); got != 2 {
		t.Errorf("%d boards after saving a second, want 2", got)
	}

	run(t, b, "delete", map[string]any{"id": saved.ID})
	if got := len(run(t, b, "list", nil).Rows); got != 1 {
		t.Errorf("%d boards after delete, want 1", got)
	}
}

func TestRunReadsEachCardAsPoints(t *testing.T) {
	b, h := newBoards(t)
	h.answers["SELECT status, COUNT(*) FROM orders GROUP BY status"] = hostapi.ResultSet{
		Columns: []string{"status", "cnt"}, Rows: [][]any{{"new", int64(3)}, {"paid", int64(5)}},
	}
	h.answers["SELECT total FROM till"] = hostapi.ResultSet{Columns: []string{"total"}, Rows: [][]any{{"12.50"}, {"7.50"}, {nil}}}
	h.fail["SELECT * FROM missing"] = "relation \"missing\" does not exist"

	board := Board{Name: "shop", Cards: []Card{
		{Title: "orders", SQL: "SELECT status, COUNT(*) FROM orders GROUP BY status", Type: "bar"},
		{Title: "takings", SQL: "SELECT total FROM till", Agg: "sum"},
		{Title: "broken", SQL: "SELECT * FROM missing"},
		{Title: "no statement"},
	}}
	chunk := run(t, b, "run", map[string]any{"id": saveBoard(t, b, board), "connId": "c1"})
	if len(chunk.Rows) != 4 {
		t.Fatalf("%d rows, want one per card", len(chunk.Rows))
	}
	points := decode(t, chunk.Rows[0][4])
	if len(points) != 2 || points[0] != (Point{Label: "new", Value: 3}) || points[1].Value != 5 {
		t.Errorf("orders points = %+v", points)
	}
	// A text figure quoted by the driver is a number; NULL is skipped.
	if got := decode(t, chunk.Rows[1][4]); len(got) != 1 || got[0].Value != 20 {
		t.Errorf("takings = %+v, want the sum 20", got)
	}
	if chunk.Rows[2][2] != false || !strings.Contains(chunk.Rows[2][3].(string), "does not exist") {
		t.Errorf("the failing card = %v, want ok=false with its reason", chunk.Rows[2])
	}
	if chunk.Rows[3][2] != false {
		t.Errorf("a card without a statement = %v, want ok=false", chunk.Rows[3])
	}
	// Every statement went through the host's read-only query exactly once.
	if len(h.queries) != 3 {
		t.Errorf("%d queries run, want 3", len(h.queries))
	}
}

func TestAggregationsAndColumnChoice(t *testing.T) {
	res := hostapi.ResultSet{Columns: []string{"region", "amount", "amount2"}, Rows: [][]any{
		{"a", int64(1), int64(10)}, {"b", int64(2), int64(20)}, {"c", int64(3), int64(30)},
	}}
	for agg, want := range map[string]float64{"sum": 6, "avg": 2, "count": 3, "max": 3, "min": 1} {
		got, err := readPoints(res, Card{Agg: agg})
		if err != nil || len(got) != 1 || got[0].Value != want {
			t.Errorf("%s = %+v (%v), want %v", agg, got, err, want)
		}
	}
	// Named columns pick their own; a wrong name is an error, not a silent default.
	got, err := readPoints(res, Card{LabelCol: "region", ValueCol: "amount2"})
	if err != nil || got[2].Value != 30 {
		t.Errorf("named columns = %+v, %v", got, err)
	}
	if _, err := readPoints(res, Card{ValueCol: "nope"}); err == nil {
		t.Error("an unknown column must be an error")
	}
	if _, err := readPoints(hostapi.ResultSet{}, Card{}); err == nil {
		t.Error("an answer with no columns must be an error")
	}
	if got := fold(nil, "sum"); got != 0 {
		t.Errorf("sum of nothing = %v", got)
	}
}

func TestBadInputIsRefused(t *testing.T) {
	b, _ := newBoards(t)
	if _, err := b.Run(context.Background(), "save", map[string]any{"board": `{"cards":[]}`}); err == nil {
		t.Error("a board without a name must be refused")
	}
	if _, err := b.Run(context.Background(), "save", map[string]any{"board": "{not json"}); err == nil {
		t.Error("unparsable JSON must be refused")
	}
	if _, err := b.Run(context.Background(), "run", map[string]any{"id": "nope"}); err == nil {
		t.Error("an unknown board must be refused")
	}
	if _, err := b.Run(context.Background(), "bogus", nil); err == nil {
		t.Error("an unknown action must be refused")
	}
}

func saveBoard(t *testing.T, b *Boards, board Board) string {
	t.Helper()
	chunk := run(t, b, "save", map[string]any{"board": board})
	var saved Board
	if err := json.Unmarshal([]byte(chunk.Rows[0][0].(string)), &saved); err != nil {
		t.Fatal(err)
	}
	return saved.ID
}

func decode(t *testing.T, v any) []Point {
	t.Helper()
	var points []Point
	if err := json.Unmarshal([]byte(v.(string)), &points); err != nil {
		t.Fatalf("points %v: %v", v, err)
	}
	return points
}
