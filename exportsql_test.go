package main

import (
	"database/sql"
	"strings"
	"testing"
)

// The App-level half of the export tests: the extension itself (renderer,
// guardrails, benchmarks) is tested in extensions/export. What stays here is
// the path through the host — catalog lookup, the replay of a produced script,
// and the cap as the user set it.

// The whole path, catalog included: the script a table produces has to reload
// that table somewhere else and give the same rows back.
func TestInsertScriptRebuildsTheRowsItRead(t *testing.T) {
	conn := sqliteDB(t, "conn_0", "scratch")
	ddl := `CREATE TABLE "odd name" ("a b" integer primary key, note text, score real)`
	if _, err := conn.DB.Exec(ddl); err != nil {
		t.Fatalf("create table: %v", err)
	}
	for _, statement := range []string{
		`INSERT INTO "odd name" VALUES (1, 'It''s here', 1.5)`,
		`INSERT INTO "odd name" VALUES (2, NULL, 0)`,
	} {
		if _, err := conn.DB.Exec(statement); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	rows := [][]interface{}{
		{float64(1), "It's here", float64(1.5)},
		{float64(2), nil, float64(0)},
	}
	app := searchApp(conn)
	registerBuiltins(t, app)

	script, err := app.InsertScript(conn.ID, "", "", "odd name",
		[]string{"a b", "note", "score"}, rows)
	if err != nil {
		t.Fatalf("script: %v", err)
	}
	if !strings.HasPrefix(script, `INSERT INTO "odd name" ("a b", "note", "score") VALUES (1, 'It''s here', 1.5);`) {
		t.Fatalf("unexpected script: %s", script)
	}

	// Replay it into an empty copy of the table, semicolons and all.
	replay := sqliteDB(t, "conn_1", "replay")
	if _, err := replay.DB.Exec(ddl); err != nil {
		t.Fatalf("create replay table: %v", err)
	}
	for _, statement := range strings.Split(script, "\n") {
		if _, err := replay.DB.Exec(statement); err != nil {
			t.Fatalf("replay %q: %v", statement, err)
		}
	}
	var count int
	if err := replay.DB.QueryRow(`SELECT COUNT(*) FROM "odd name"`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 2 {
		t.Errorf("want 2 rows after replay, got %d", count)
	}
	var note sql.NullString
	if err := replay.DB.QueryRow(`SELECT note FROM "odd name" WHERE "a b" = 1`).Scan(&note); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if note.String != "It's here" {
		t.Errorf("note = %q, want %q", note.String, "It's here")
	}

	// A result with no table behind it is the case the menu warns about.
	if _, err := app.InsertScript(conn.ID, "", "", "", []string{"a b"}, rows); err == nil ||
		!strings.Contains(err.Error(), "没有来源表") {
		t.Errorf("want a refusal without a table, got: %v", err)
	}
	if _, err := app.InsertScript(conn.ID, "", "", "odd name", []string{"a b"}, nil); err == nil ||
		!strings.Contains(err.Error(), "没有可导出的行") {
		t.Errorf("want a refusal for an empty result, got: %v", err)
	}
}

func TestInsertScriptRefusesMoreRowsThanOneExportHolds(t *testing.T) {
	conn := sqliteDB(t, "conn_0", "scratch")
	if _, err := conn.DB.Exec(`CREATE TABLE parts (id integer primary key)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	oversized := make([][]interface{}, insertExportMaxRows+1)
	for i := range oversized {
		oversized[i] = []interface{}{i}
	}
	app := searchApp(conn)
	registerBuiltins(t, app)

	if _, err := app.InsertScript(conn.ID, "", "", "parts", []string{"id"}, oversized); err == nil ||
		!strings.Contains(err.Error(), "一次最多导出") {
		t.Fatalf("want a refusal above the cap, got: %v", err)
	}
}
