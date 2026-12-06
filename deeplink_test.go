package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// The command line finds a link either as --url or as the bare argument an
// operating system hands over, and ignores everything else.
func TestDeepLinkFlagFindsTheLink(t *testing.T) {
	if raw, ok := (cliOptions{cliURL: "tabula://open?conn=c1"}).deepLink(); !ok || raw != "tabula://open?conn=c1" {
		t.Errorf("--url = %q, %v", raw, ok)
	}
	raw, ok := (cliOptions{args: []string{"foo", "TABULA://query?conn=c1&sql=SELECT+1"}}).deepLink()
	if !ok || raw != "TABULA://query?conn=c1&sql=SELECT+1" {
		t.Errorf("bare argument = %q, %v", raw, ok)
	}
	if _, ok := (cliOptions{args: []string{"foo"}}).deepLink(); ok {
		t.Error("a non-link argument was taken for a link")
	}
}

// A link is executed against a real connection: open connects, query reads,
// and a statement that is not a read is refused.
func TestApplyDeepLinkOnSQLite(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)

	link, chunk, err := app.applyDeepLink("tabula://query?conn=c1&sql=SELECT%20id%20FROM%20t%20ORDER%20BY%20id")
	if err != nil {
		t.Fatal(err)
	}
	if link.Action != "query" || len(chunk.Rows) != 2 || chunk.Rows[1][0] != int64(2) {
		t.Errorf("query link = %+v, %v %v", link, chunk.Columns, chunk.Rows)
	}

	link, chunk, err = app.applyDeepLink("tabula://open?conn=c1&database=main&table=t")
	if err != nil {
		t.Fatal(err)
	}
	if link.Action != "open" || len(chunk.Rows) != 1 || chunk.Rows[0][1] != "safe" {
		t.Errorf("open link = %+v, %v", link, chunk.Rows)
	}

	// A write through a link is refused by the same read-only path the CLI uses.
	if _, _, err := app.applyDeepLink("tabula://query?conn=c1&sql=DELETE%20FROM%20t"); err == nil {
		t.Error("a link ran a write")
	}
	// A link that does not parse is an error, and the host's report carries no
	// action so the caller knows it was a usage problem.
	if _, _, err := app.applyDeepLink("tabula://import?conn=c1&table=t&url=http://x/y.csv"); err == nil ||
		!strings.Contains(err.Error(), "import") {
		t.Errorf("the import action = %v", err)
	}
	if r := app.ExecuteQuery("c1", "SELECT COUNT(*) FROM t", ""); r.Error != "" || r.Rows[0][0] != int64(2) {
		t.Errorf("a link changed the table: %v %v", r.Error, r.Rows)
	}
}

// The command-line form prints one JSON report; a link the database refused is
// exit 1, a link that does not parse is exit 2.
func TestRunDeepLinkReport(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)

	codes := map[string]int{}
	for _, raw := range []string{
		"tabula://query?conn=c1&sql=SELECT%201%20AS%20n",
		"tabula://open?conn=c1",
		"tabula://query?conn=c1&sql=DELETE%20FROM%20t",
		"tabula://open?conn=missing",
		"https://example.com/",
	} {
		codes[raw] = runDeepLink(app, raw)
	}
	if codes["tabula://query?conn=c1&sql=SELECT%201%20AS%20n"] != 0 || codes["tabula://open?conn=c1"] != 0 {
		t.Errorf("good links = %v", codes)
	}
	if codes["tabula://query?conn=c1&sql=DELETE%20FROM%20t"] != 1 {
		t.Errorf("a refused statement = %d, want 1", codes["tabula://query?conn=c1&sql=DELETE%20FROM%20t"])
	}
	if codes["tabula://open?conn=missing"] != 1 || codes["https://example.com/"] != 2 {
		t.Errorf("bad targets = %v", codes)
	}
}

// Before the window exists a link is queued; once it does, links are emitted.
// The window drains the queue on mount, which is what makes a cold start work.
func TestDeepLinkDeliveryQueueAndEmit(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)

	// A link that does not parse is logged and dropped, never queued.
	app.HandleDeepLink("https://example.com/")
	if got := app.links.takePending(); len(got) != 0 {
		t.Fatalf("an unparsable link was queued: %v", got)
	}
	app.HandleDeepLink("tabula://open?conn=c1")
	app.HandleDeepLink("tabula://query?conn=c1&sql=SELECT+1")
	got := app.links.takePending()
	if len(got) != 2 || got[0].Action != "open" || got[1].SQL != "SELECT 1" {
		t.Fatalf("queued %d links: %+v", len(got), got)
	}
	if pending := app.links.takePending(); len(pending) != 0 {
		t.Fatalf("the queue was not emptied: %v", pending)
	}

	var emitted []deepLink
	app.links.setEmitter(func(name string, data any) {
		if name != deepLinkEvent {
			t.Errorf("event name = %q", name)
		}
		emitted = append(emitted, data.(deepLink))
	})
	app.HandleDeepLink("tabula://open?conn=c2")
	if len(emitted) != 1 || emitted[0].Conn != "c2" {
		t.Errorf("emitted %+v", emitted)
	}
	if pending := app.links.takePending(); len(pending) != 0 {
		t.Errorf("an emitted link was also queued: %v", pending)
	}
}

// The pending endpoint hands the queue to the page and empties it, so a link
// that arrived before the page loaded is not lost and not repeated.
func TestDeepLinkPendingRoute(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	app.HandleDeepLink("tabula://open?conn=c1")
	mux := app.routes()

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/deeplink/pending", nil))
	if w.Code != 200 {
		t.Fatalf("pending = %d", w.Code)
	}
	var resp struct {
		Links []deepLink `json:"links"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil || len(resp.Links) != 1 {
		t.Fatalf("pending = %v, %v", resp, err)
	}
	if resp.Links[0].Conn != "c1" || resp.Links[0].Action != "open" {
		t.Errorf("pending link = %+v", resp.Links[0])
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/deeplink/pending", nil))
	_ = json.NewDecoder(w.Body).Decode(&resp)
	if len(resp.Links) != 0 {
		t.Errorf("the queue was not drained: %v", resp.Links)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/deeplink/pending", nil))
	if w.Code != 405 {
		t.Errorf("POST = %d, want 405", w.Code)
	}
}
