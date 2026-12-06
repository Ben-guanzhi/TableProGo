package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func boardsAction(t *testing.T, app *App, action string, args map[string]any) (columns []string, rows [][]any) {
	t.Helper()
	chunk, err := app.RunExtensionAction(t.Context(), "sql-boards", action, args)
	if err != nil {
		t.Fatalf("%s: %v", action, err)
	}
	return chunk.Columns, chunk.Rows
}

// A board runs its cards against a real connection: the figures are the
// database's own, a card that is not a read is refused, and one failing card
// does not stop the others.
func TestSQLBoardsRunAgainstSQLite(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)

	_, rows := boardsAction(t, app, "save", map[string]any{"board": map[string]any{
		"name": "t 板",
		"cards": []any{
			map[string]any{"title": "行数", "sql": "SELECT COUNT(*) FROM t"},
			map[string]any{"title": "逐个", "sql": "SELECT name FROM t ORDER BY id"},
			map[string]any{"title": "写入", "sql": "DELETE FROM t"},
			map[string]any{"title": "坏语句", "sql": "SELECT * FROM no_such_table"},
		},
	}})
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(rows[0][0].(string)), &saved); err != nil || saved.ID == "" {
		t.Fatalf("saved board: %v %v", rows[0][0], err)
	}

	_, rows = boardsAction(t, app, "run", map[string]any{"id": saved.ID, "connId": "c1"})
	if len(rows) != 4 {
		t.Fatalf("%d rows, want one per card", len(rows))
	}
	// SQLite's COUNT(*) comes back as int64 through the read-only path.
	if rows[0][2] != true || !strings.Contains(rows[0][4].(string), `"value":2`) {
		t.Errorf("count card = %v", rows[0])
	}
	// "SELECT name" has text in the value column: no figures, but not an error.
	if rows[1][2] != true || !strings.Contains(rows[1][4].(string), `[]`) {
		t.Errorf("text card = %v", rows[1])
	}
	if rows[2][2] != false {
		t.Errorf("a DELETE ran from a board card: %v", rows[2])
	}
	if rows[3][2] != false || !strings.Contains(rows[3][3].(string), "no_such_table") {
		t.Errorf("the failing card = %v", rows[3])
	}
	// Nothing in the table changed.
	if r := app.ExecuteQuery("c1", "SELECT COUNT(*) FROM t", ""); r.Error != "" || r.Rows[0][0] != int64(2) {
		t.Errorf("the board changed the table: %v %v", r.Error, r.Rows)
	}

	// With the extension off, the board is unreachable.
	if err := app.DisableExtension("com.bengz.ext.sql-boards"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.RunExtensionAction(t.Context(), "sql-boards", "list", nil); err == nil {
		t.Error("a disabled extension still answered")
	}
}
