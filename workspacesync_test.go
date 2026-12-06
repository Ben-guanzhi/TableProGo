package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Workspace sync through the real host: one profile writes its connections
// into a shared folder, another profile reads them back with the same
// passphrase. What must hold: the secrets travel, the file does not expose
// them, and an existing name is never overwritten.
func TestWorkspaceSyncBetweenTwoProfiles(t *testing.T) {
	folder := t.TempDir()
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	writer := &App{connections: map[string]*Connection{}, savedConnections: []ConnectionConfig{
		{ID: "w1", Name: "prod", Type: "postgresql", Host: "db", Username: "u", Password: "s3cret"},
		{ID: "w2", Name: "shop", Type: "mysql", Host: "shop", Port: 3306},
	}}
	registerBuiltins(t, writer)
	if _, err := writer.RunExtensionAction(t.Context(), "workspace-sync", "export", map[string]any{
		"folder": folder, "passphrase": "open sesame",
	}); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(folder, "connections.tpsync"))
	if err != nil {
		t.Fatal(err)
	}
	if len(blob) == 0 || strings.Contains(string(blob), "s3cret") || strings.Contains(string(blob), "prod") {
		t.Errorf("the shared file exposes the profile: %q", blob)
	}
	// Windows reports no Unix mode bits, so owner-only is checked elsewhere.
	info, _ := os.Stat(filepath.Join(folder, "connections.tpsync"))
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("the shared file is readable by others: %v", info.Mode())
	}

	// The other profile already has a "prod"; the imported one gets a new name.
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	reader := &App{connections: map[string]*Connection{}, savedConnections: []ConnectionConfig{
		{ID: "r1", Name: "prod", Type: "sqlite", Database: "keep.db"},
	}}
	registerBuiltins(t, reader)
	chunk, err := reader.RunExtensionAction(t.Context(), "workspace-sync", "import", map[string]any{
		"folder": folder, "passphrase": "open sesame",
	})
	if err != nil {
		t.Fatal(err)
	}
	if chunk.Rows[0][0] != 2 {
		t.Fatalf("imported %v, want 2", chunk.Rows[0])
	}
	var gotprod, gotshop, kept *ConnectionConfig
	for i := range reader.savedConnections {
		c := &reader.savedConnections[i]
		switch {
		case c.ID == "r1":
			kept = c
		case c.Type == "postgresql":
			gotprod = c
		case c.Type == "mysql":
			gotshop = c
		}
	}
	if kept == nil || kept.Database != "keep.db" {
		t.Error("the existing connection was replaced")
	}
	if gotprod == nil || gotprod.Name != "prod (2)" || gotprod.Password != "s3cret" || gotprod.ID == "w1" {
		t.Errorf("imported prod = %+v, want renamed, with its password, under a new id", gotprod)
	}
	if gotshop == nil || gotshop.Name != "shop" {
		t.Errorf("imported shop = %+v", gotshop)
	}

	// The wrong passphrase opens nothing.
	if _, err := reader.RunExtensionAction(t.Context(), "workspace-sync", "import", map[string]any{
		"folder": folder, "passphrase": "guess",
	}); err == nil {
		t.Error("a wrong passphrase imported the file")
	}
}

// An administrator who switched sync off stops the action at the host's own
// policy set, which the extension asks before it does anything.
func TestWorkspaceSyncObeyesTheAdministrator(t *testing.T) {
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	app := &App{connections: map[string]*Connection{}}
	// The administrator file is in place before the policy extension is built.
	withAdminFile(t, `{"disableCloud": true}`)
	registerBuiltins(t, app)
	folder := t.TempDir()
	if _, err := app.RunExtensionAction(t.Context(), "workspace-sync", "export", map[string]any{
		"folder": folder, "passphrase": "p",
	}); err == nil {
		t.Fatal("sync ran although the administrator switched it off")
	}
	if _, err := os.Stat(filepath.Join(folder, "connections.tpsync")); !os.IsNotExist(err) {
		t.Error("a file was written although sync is switched off")
	}
}
