package main

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Live smoke test for the server metrics board (P3 T3.6: real engines). It is
// skipped unless the matching TABULA_LIVE_* variable is set; the URLs are the
// ones connections_live_test.go documents, i.e. the dbcore driver matrix rig:
//
//	TABULA_LIVE_PG=postgres://postgres:dbcore@127.0.0.1:55432/dbcore
//	TABULA_LIVE_MYSQL=mysql://root:dbcore@127.0.0.1:53306/dbcore
//	TABULA_LIVE_MSSQL=sqlserver://sa:Dbcore%232026@127.0.0.1:51433?database=master
//	TABULA_LIVE_ORACLE=oracle://system:dbcore@127.0.0.1:51521/FREEPDB1
//
// What this proves that the unit tests cannot: the probe statements are valid
// on the real engine and the account can run them. A query that was never
// sent to a real server is a guess, whichever engine it was written for.
func TestLiveServerMetrics(t *testing.T) {
	cases := []struct{ env, typ string }{
		{"TABULA_LIVE_PG", "postgresql"},
		{"TABULA_LIVE_MYSQL", "mysql"},
		{"TABULA_LIVE_MSSQL", "sqlserver"},
		{"TABULA_LIVE_ORACLE", "oracle"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.typ, func(t *testing.T) {
			raw := liveURL(t, c.env)
			app := newLiveApp(t, raw, c.typ)
			metrics, err := app.ServerMetrics("c1")
			if err != nil {
				t.Fatalf("ServerMetrics: %v", err)
			}
			if len(metrics) == 0 {
				t.Fatal("an empty board")
			}
			var failed []string
			for _, m := range metrics {
				// A probe that failed shows its error as the value. Some are
				// privileges an ordinary account lacks; they are listed, not
				// hidden, so the test output says exactly what works.
				if strings.Contains(strings.ToLower(m.Value), "denied") || strings.Contains(strings.ToLower(m.Value), "does not exist") ||
					strings.Contains(m.Value, "ORA-") || strings.Contains(m.Value, "permission") {
					failed = append(failed, m.Group+"/"+m.Name+": "+m.Value)
				}
				t.Logf("%-8s %-22s %s", m.Group, m.Name, m.Value)
			}
			// The version probe needs no privilege anywhere; it must succeed on
			// every engine, or the connection itself is wrong.
			if !hasVersion(metrics) {
				t.Errorf("no version figure on the board; failed probes: %v", failed)
			}
		})
	}
}

// SQLite needs no server, so it runs always: the file engine's board is part
// of the five-engine smoke.
func TestServerMetricsSQLite(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	metrics, err := app.ServerMetrics("c1")
	if err != nil {
		t.Fatal(err)
	}
	board := map[string]string{}
	for _, m := range metrics {
		board[m.Name] = m.Value
		t.Logf("%-8s %-16s %s", m.Group, m.Name, m.Value)
	}
	if board["SQLite 版本"] == "" || board["页大小(字节)"] == "" || board["总页数"] == "" || board["空闲页数"] == "" {
		t.Errorf("SQLite board is incomplete: %v", board)
	}
	if board["页大小(字节)"] != "4096" {
		t.Logf("page size is %s (engine default)", board["页大小(字节)"])
	}
}

// With the extension disabled the route says so instead of answering an empty
// board, which would read as "the server has no figures".
func TestServerMetricsDisabledAnswersDisabled(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	t.Cleanup(func() { _ = app.EnableExtension("com.bengz.ext.server-metrics") })
	if err := app.DisableExtension("com.bengz.ext.server-metrics"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ServerMetrics("c1"); err == nil {
		t.Error("a disabled extension must answer disabled")
	}
}

// liveURL returns the live-test URL for an engine, or skips the test.
func liveURL(t *testing.T, env string) string {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s not set", env)
	}
	return raw
}

// newLiveApp builds an App with one open connection to a real engine, given
// the same URL form connections_live_test.go documents, and the built-in
// extensions registered.
func newLiveApp(t *testing.T, raw, typ string) *App {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	t.Setenv("TABLEPRO_HOME", t.TempDir())
	app := &App{connections: map[string]*Connection{}}
	registerBuiltins(t, app)
	app.savedConnections = []ConnectionConfig{{
		ID: "c1", Name: "live", Type: typ, Host: u.Hostname(), Username: u.User.Username(), SSLMode: "false",
	}}
	app.savedConnections[0].Password, _ = u.User.Password()
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("bad port %q: %v", p, err)
		}
		app.savedConnections[0].Port = n
	}
	if typ == "sqlserver" {
		app.savedConnections[0].Database = u.Query().Get("database")
	} else {
		app.savedConnections[0].Database = u.Path[1:]
	}
	if err := app.Connect("c1"); err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = app.Disconnect("c1") })
	return app
}

func hasVersion(metrics []ServerMetric) bool {
	for _, m := range metrics {
		if m.Group == "版本" && m.Value != "" {
			return true
		}
	}
	return false
}
