package connimport

import (
	"os"
	"path/filepath"
	"testing"
)

const tabulaConnections = `[
  {"Name":"shop","Driver":"mysql","Host":"10.0.0.1","Port":3306,"User":"root","Database":"shop",
   "Password":"plain","SSL":true,"SSLMode":"verify-full","SSLRootCA":"ca.pem","SSLClientCert":"c.pem","SSLClientKey":"k.pem",
   "Color":"red","Env":"prod",
   "SSHHost":"jump","SSHUser":"ops","SSHKeyFile":"id_ed25519","SSHPort":2222,"SSHKeyPassphrase":"pp"},
  {"Name":"pg","Driver":"postgres","Host":"db","Port":5432,"User":"u","Database":"app",
   "SSHHost":"jump","SSHUser":"ops","SSHPassword":"fromFile"},
  {"Name":"local","Driver":"sqlite3","File":"C:/data/x.db"},
  {"Name":"","Driver":"mysql","Host":"h"},
  {"Name":"weird","Driver":"clickhouse","Host":"ch"}
]`

func TestParseTabulaReadsEveryField(t *testing.T) {
	rows, missing, err := parseTabula([]byte(tabulaConnections), map[string]string{
		"pg":                    "fromFallback",
		"pg/ssh-password":       "fromFallback",
		"pg/ssh-key-passphrase": "fromFallback",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want 4 (the nameless one is dropped)", len(rows))
	}
	shop := rows[0]
	if shop.Engine != "mysql" || shop.Password != "plain" || shop.Color != "red" || shop.Environment != "prod" {
		t.Errorf("shop = %+v", shop)
	}
	if shop.SSL != "verify-full" || shop.TLS.RootCA != "ca.pem" || shop.TLS.ClientCert != "c.pem" || shop.TLS.ClientKey != "k.pem" {
		t.Errorf("shop TLS = %q %+v", shop.SSL, shop.TLS)
	}
	if !shop.SSH.Enabled || shop.SSH.Host != "jump" || shop.SSH.Port != 2222 || shop.SSH.KeyFile != "id_ed25519" || shop.SSH.Passphrase != "pp" {
		t.Errorf("shop SSH = %+v", shop.SSH)
	}

	pg := rows[1]
	if pg.Password != "fromFallback" {
		t.Errorf("pg password = %q, want the fallback file's", pg.Password)
	}
	// A plaintext value in the file wins over the fallback.
	if pg.SSH.Password != "fromFile" {
		t.Errorf("pg ssh password = %q, want the file's plaintext", pg.SSH.Password)
	}
	if pg.SSL != "false" || pg.SSH.Passphrase != "fromFallback" {
		t.Errorf("pg = ssl %q, passphrase %q", pg.SSL, pg.SSH.Passphrase)
	}

	local := rows[2]
	if local.Engine != "sqlite" || local.Host != "C:/data/x.db" || local.Database != "C:/data/x.db" {
		t.Errorf("sqlite row = %+v", local.Row)
	}
	if rows[3].Engine != "clickhouse" {
		t.Errorf("unknown engines keep their name, got %q", rows[3].Engine)
	}
	// weird has no password anywhere; local is SQLite and never counts.
	if missing != 1 {
		t.Errorf("missing = %d, want 2", missing)
	}
}

func TestTabulaSSLModeFolding(t *testing.T) {
	cases := []struct {
		on   bool
		mode string
		want string
	}{
		{false, "", "false"}, {true, "", "require"}, {false, "require", "require"},
		{true, "verify-ca", "verify-ca"}, {true, "disable", "false"}, {true, "VERIFY-FULL", "verify-full"},
	}
	for _, c := range cases {
		if got := tabulaSSL(c.on, c.mode); got != c.want {
			t.Errorf("tabulaSSL(%v, %q) = %q, want %q", c.on, c.mode, got, c.want)
		}
	}
}

func TestInspectTabulaReportsReadableAndLeftBehindFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("connections.json", tabulaConnections)
	write("secrets.json", `{"pg":"x"}`)
	write("settings.json", `{}`)
	write("license.json", `{}`)
	if err := os.Mkdir(filepath.Join(dir, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}

	rep := InspectTabula(dir)
	if !rep.Exists || rep.Connections != 4 {
		t.Fatalf("profile = exists %v, %d connections", rep.Exists, rep.Connections)
	}
	if len(rep.CanRead) != 2 {
		t.Errorf("CanRead = %v, want connections.json and secrets.json", rep.CanRead)
	}
	if len(rep.LeftBehind) != 3 {
		t.Errorf("LeftBehind = %v, want settings.json, license.json, plugins", rep.LeftBehind)
	}

	empty := InspectTabula(filepath.Join(dir, "nope"))
	if empty.Exists || empty.Connections != 0 {
		t.Errorf("a missing profile must read as absent, got %+v", empty)
	}
}

func TestParseTabulaFileReadsTheSiblingFallback(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte(tabulaConnections), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.json"), []byte(`{"local":"s3cret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, missing, err := ParseTabula(filepath.Join(dir, "connections.json"))
	if err != nil {
		t.Fatal(err)
	}
	// pg (keyring-only here) and weird are counted; shop has plaintext and local is SQLite.
	if rows[2].Password != "s3cret" || missing != 2 {
		t.Errorf("local password = %q, missing = %d; want s3cret and 2", rows[2].Password, missing)
	}
	if _, _, err := ParseTabula(filepath.Join(dir, "absent.json")); err == nil {
		t.Error("a missing file must be an error")
	}
	if _, _, err := parseTabula([]byte(`{"not":"a list"}`), nil); err == nil {
		t.Error("a non-list file must be an error")
	}
}
