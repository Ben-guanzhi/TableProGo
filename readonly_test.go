package main

import (
	"strings"
	"testing"
)

// On an engine without a server-side read-only transaction, turning the
// switch on refuses every read with the reason — it does not quietly run
// them unenforced. The user reads the message and turns the switch off.
func TestEnforcedReadOnlyRefusesOnSQLiteInsteadOfRunningUnenforced(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	if r := app.ExecuteQuery("c1", "SELECT * FROM t", ""); r.Error != "" || r.RowCount != 2 {
		t.Fatalf("with the switch off: %v", r)
	}
	app.settings.EnforceReadOnly = true
	r := app.ExecuteQuery("c1", "SELECT * FROM t", "")
	if r.Error == "" || !strings.Contains(r.Error, "无法强制只读执行") || r.RowCount != 0 {
		t.Errorf("with the switch on: error %q, %d rows; want a refusal and no rows", r.Error, r.RowCount)
	}
	// A write is not a read: it goes its own way and is not refused by this.
	if r := app.ExecuteQuery("c1", "INSERT INTO t(id, name) VALUES (9, 'i')", ""); r.Error != "" {
		t.Errorf("a write under the read-only switch: %v", r.Error)
	}
}

// Turning the extension off while the switch is on is reported, never worked
// around: otherwise disabling the extension would silently disable the guard.
func TestEnforcedReadOnlyWithTheExtensionDisabledIsAnError(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	app.settings.EnforceReadOnly = true
	if err := app.DisableExtension("com.bengz.ext.read-only"); err != nil {
		t.Fatal(err)
	}
	r := app.ExecuteQuery("c1", "SELECT 1", "")
	if r.Error == "" || !strings.Contains(r.Error, "已禁用") || r.RowCount != 0 {
		t.Errorf("error %q, %d rows; want the disabled message and no rows", r.Error, r.RowCount)
	}
}

// The real thing, on engines whose server has a read-only transaction: a
// statement that is a SELECT and still writes is refused by the server. The
// same statement runs with the switch off. Skipped without TABULA_LIVE_*.
func TestLiveEnforcedReadOnly(t *testing.T) {
	cases := []struct{ env, typ string }{
		{"TABULA_LIVE_PG", "postgresql"},
		{"TABULA_LIVE_MYSQL", "mysql"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.typ, func(t *testing.T) {
			app := newLiveApp(t, liveURL(t, c.env), c.typ)
			for _, q := range liveReadOnlySetup(c.typ) {
				if r := app.ExecuteQuery("c1", q, ""); r.Error != "" {
					t.Fatalf("setup %q: %s", q, r.Error)
				}
			}
			locking := "SELECT * FROM ro_probe FOR UPDATE"
			if r := app.ExecuteQuery("c1", locking, ""); r.Error != "" {
				t.Fatalf("with the switch off the locking read should run: %s", r.Error)
			}

			app.settings.EnforceReadOnly = true
			r := app.ExecuteQuery("c1", locking, "")
			if r.Error == "" {
				t.Errorf("a locking SELECT ran inside a read-only transaction: %d rows", r.RowCount)
			} else {
				t.Logf("the server refused it: %s", r.Error)
			}
			// A plain read still answers, and the row cap still applies.
			app.settings.ResultLimit = 1
			r = app.ExecuteQuery("c1", "SELECT * FROM ro_probe", "")
			if r.Error != "" || r.RowCount != 1 || !r.Truncated {
				t.Errorf("plain read under enforcement: error %q, %d rows, truncated %v", r.Error, r.RowCount, r.Truncated)
			}
		})
	}
}

// liveReadOnlySetup is idempotent under repeated execution: on MySQL a
// kernel defect (dbcore ExecuteMulti runs a statement with no result set a
// second time) executes every write twice, so the setup must survive it.
func liveReadOnlySetup(typ string) []string {
	upsert := "INSERT INTO ro_probe(id, v) VALUES (1, 'a'), (2, 'b') ON DUPLICATE KEY UPDATE v = VALUES(v)"
	if typ == "postgresql" {
		upsert = "INSERT INTO ro_probe(id, v) VALUES (1, 'a'), (2, 'b') ON CONFLICT (id) DO UPDATE SET v = EXCLUDED.v"
	}
	return []string{
		"DROP TABLE IF EXISTS ro_probe",
		"CREATE TABLE IF NOT EXISTS ro_probe(id INT PRIMARY KEY, v VARCHAR(20))",
		upsert,
	}
}
