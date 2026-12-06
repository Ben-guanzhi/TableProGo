package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The write audit end to end, through the real statement path: a write the
// user runs is recorded, a read is not, and disabling the extension stops the
// recording without touching anything else.
func TestWriteAuditRecordsWritesThroughTheQueryPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TABLEPRO_HOME", home)
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)

	for _, q := range []string{
		"SELECT * FROM t",
		"INSERT INTO t(id, name) VALUES (3, 'c')",
		"DELETE FROM t WHERE id = 3",
	} {
		if r := app.ExecuteQuery("c1", q, ""); r.Error != "" {
			t.Fatalf("%q: %s", q, r.Error)
		}
	}

	entries, err := app.ListWriteAudit(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("audited %d statements, want 2 (the read is not a write): %+v", len(entries), entries)
	}
	// Newest first.
	if !strings.Contains(entries[0].Head, "DELETE") || entries[0].Affected != 1 || !entries[0].OK {
		t.Errorf("newest = %+v", entries[0])
	}
	if !strings.Contains(entries[1].Head, "INSERT") || entries[1].Kind != "write" {
		t.Errorf("oldest = %+v", entries[1])
	}
	if entries[1].Time == "" {
		t.Error("an entry without a time cannot be placed on a timeline")
	}

	// The log is a real file under this profile, where a user can find it.
	// newTestAppWithSQLite points TABLEPRO_HOME at its own temp dir.
	data, err := os.ReadFile(filepath.Join(os.Getenv("TABLEPRO_HOME"), "extensions", "com.bengz.ext.write-audit", "write-audit.jsonl"))
	if err != nil || !strings.Contains(string(data), "INSERT INTO t") {
		t.Errorf("audit file = %q, %v", data, err)
	}

	if err := app.ClearWriteAudit(); err != nil {
		t.Fatal(err)
	}
	if entries, _ = app.ListWriteAudit(0); len(entries) != 0 {
		t.Errorf("%d entries after clear", len(entries))
	}
}

// With the extension disabled the feature answers "disabled", the statements
// still run, and nothing is recorded. Re-enabling resumes.
func TestWriteAuditDisabledStopsRecordingButNotQueries(t *testing.T) {
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	t.Cleanup(func() {
		// Leave the process-wide observer list as the other tests expect it.
		_ = app.EnableExtension("com.bengz.ext.write-audit")
	})

	if err := app.DisableExtension("com.bengz.ext.write-audit"); err != nil {
		t.Fatal(err)
	}
	if r := app.ExecuteQuery("c1", "INSERT INTO t(id, name) VALUES (4, 'd')", ""); r.Error != "" {
		t.Fatalf("the query itself must still run: %s", r.Error)
	}
	if _, err := app.ListWriteAudit(0); err == nil {
		t.Error("a disabled extension must answer disabled, not an empty list")
	}

	if err := app.EnableExtension("com.bengz.ext.write-audit"); err != nil {
		t.Fatal(err)
	}
	if r := app.ExecuteQuery("c1", "UPDATE t SET name = 'e' WHERE id = 4", ""); r.Error != "" {
		t.Fatal(r.Error)
	}
	entries, err := app.ListWriteAudit(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Head, "UPDATE") {
		t.Errorf("after re-enable: %+v, want only the UPDATE", entries)
	}
}
