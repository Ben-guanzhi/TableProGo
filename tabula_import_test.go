package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTabulaProfile(t *testing.T, dir string) {
	t.Helper()
	mk := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk("connections.json", `[
	  {"Name":"shop","Driver":"mysql","Host":"10.0.0.1","Port":3306,"User":"root","Database":"shop","Password":"pw",
	   "SSL":true,"SSLMode":"verify-full","SSLRootCA":"ca.pem","SSLClientCert":"c.pem","SSLClientKey":"k.pem",
	   "Color":"red","Env":"prod","SSHHost":"jump","SSHUser":"ops","SSHPort":2222,"SSHKeyFile":"id_ed25519"},
	  {"Name":"local","Driver":"sqlite3","File":"C:/data/x.db"},
	  {"Name":"safe","Driver":"postgres","Host":"db","User":"u","Database":"app"},
	  {"Name":"broken","Driver":"mysql","Port":3306}
	]`)
	mk("favorites.json", `[
	  {"Title":"top","SQL":"SELECT 1","Folder":"daily","driver":"mysql","createdAt":"2026-01-02T03:04:05Z"},
	  {"Title":"dup","SQL":"SELECT 2","createdAt":"2026-01-02T03:04:05Z"}
	]`)
	mk("settings.json", `{}`)
}

func newMigrationApp(t *testing.T) *App {
	t.Helper()
	// userDataFilePath must never point at the developer's real profile.
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	return &App{
		connections:      map[string]*Connection{},
		savedConnections: []ConnectionConfig{{ID: "c1", Name: "safe", Type: "sqlite", Database: "keep.db"}},
		favorites:        []FavoriteEntry{{ID: "f1", Name: "dup", SQL: "SELECT 2"}},
	}
}

func byName(a *App, name string) (ConnectionConfig, bool) {
	for _, c := range a.savedConnections {
		if c.Name == name {
			return c, true
		}
	}
	return ConnectionConfig{}, false
}

func TestMigrateFromTabulaPreviewSavesNothing(t *testing.T) {
	dir := t.TempDir()
	writeTabulaProfile(t, dir)
	app := newMigrationApp(t)

	out, err := app.MigrateFromTabula(TabulaMigrationRequest{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rows) != 3 || len(out.Skipped) != 1 {
		t.Fatalf("rows = %d, skipped = %d; want 3 and 1 (broken has no host)", len(out.Rows), len(out.Skipped))
	}
	if out.Connections != 0 || out.Favorites != 0 {
		t.Errorf("preview must not save: connections %d, favorites %d", out.Connections, out.Favorites)
	}
	if len(app.savedConnections) != 1 || len(app.favorites) != 1 {
		t.Errorf("preview changed saved state: %d connections, %d favorites", len(app.savedConnections), len(app.favorites))
	}
}

func TestMigrateFromTabulaApplyCarriesTunnelAndCertificates(t *testing.T) {
	dir := t.TempDir()
	writeTabulaProfile(t, dir)
	app := newMigrationApp(t)

	out, err := app.MigrateFromTabula(TabulaMigrationRequest{Dir: dir, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.Connections != 3 || out.Favorites != 1 {
		t.Fatalf("imported %d connections, %d favorites; want 3 and 1 (dup is already there)", out.Connections, out.Favorites)
	}
	shop, ok := byName(app, "shop")
	if !ok {
		t.Fatal("shop was not saved")
	}
	if shop.Type != "mysql" || shop.Host != "10.0.0.1" || shop.Username != "root" || shop.Password != "pw" {
		t.Errorf("shop = %+v", shop)
	}
	if shop.SSLMode != "verify-full" || shop.RootCA != "ca.pem" || shop.ClientCert != "c.pem" || shop.ClientKey != "k.pem" {
		t.Errorf("shop TLS = %q %q %q %q", shop.SSLMode, shop.RootCA, shop.ClientCert, shop.ClientKey)
	}
	if !shop.SSH.Enabled || shop.SSH.Host != "jump" || shop.SSH.Port != 2222 || shop.SSH.KeyFile != "id_ed25519" {
		t.Errorf("shop SSH = %+v", shop.SSH)
	}
	if shop.Color != "red" || shop.Group != "prod" {
		t.Errorf("shop colour/group = %q/%q, want red/prod", shop.Color, shop.Group)
	}

	local, _ := byName(app, "local")
	if local.Type != "sqlite" || local.Database != "C:/data/x.db" || local.Host != "" {
		t.Errorf("local = %+v", local)
	}

	// Append-only: the existing "safe" stays and the imported one is renamed.
	old, ok := byName(app, "safe")
	if !ok || old.ID != "c1" || old.Database != "keep.db" {
		t.Errorf("the existing safe connection was replaced: %+v", old)
	}
	if _, ok := byName(app, "safe (2)"); !ok {
		t.Error("the imported safe should be renamed to \"safe (2)\"")
	}
	if got := app.ListFavorites(); len(got) != 2 {
		t.Errorf("favorites after import = %d, want 2", len(got))
	}

	// The old profile is never modified.
	if data, err := os.ReadFile(filepath.Join(dir, "connections.json")); err != nil || len(data) == 0 {
		t.Errorf("profile changed or unreadable: %v", err)
	}
}

func TestMigrateFromTabulaIsRepeatable(t *testing.T) {
	dir := t.TempDir()
	writeTabulaProfile(t, dir)
	app := newMigrationApp(t)
	for i := 0; i < 2; i++ {
		if _, err := app.MigrateFromTabula(TabulaMigrationRequest{Dir: dir, Apply: true}); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	// 1 original + 3 on the first run + 3 renamed on the second.
	if len(app.savedConnections) != 7 {
		t.Errorf("connections = %d, want 7", len(app.savedConnections))
	}
	if n := len(app.ListFavorites()); n != 2 {
		t.Errorf("favorites = %d after two runs, want 2", n)
	}
}

func TestMigrateFromTabulaReportsMissingProfile(t *testing.T) {
	app := newMigrationApp(t)
	if _, err := app.MigrateFromTabula(TabulaMigrationRequest{Dir: filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Error("a missing profile must be an error, not an empty success")
	}
}
