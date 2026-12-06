package main

// The tabula:// deep link (db-dev's applyDeepLink): a URL that names a saved
// connection and asks for it to be opened or read.
//
// The link's grammar and its database work live in the tabscheme built-in
// extension; this file is the host's side of the same feature — the
// command-line form, the second-instance forwarding that lets a link handed to
// a running window take effect, and the small queue that covers a link which
// arrives before the window exists.
//
//	tabula://open?conn=<id>[&database=<db>][&table=<table>]
//	tabula://query?conn=<id>&sql=<语句>[&limit=<n>]

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/Ben-guanzhi/host-sdk/extension"
)

// deepLinkEvent is the name a running window subscribes to.
const deepLinkEvent = "tabula-url"

// deepLink is the host's own view of one parsed link, as it is printed by the
// command-line form and handed to the window.
type deepLink struct {
	Action   string `json:"action"`
	Conn     string `json:"conn"`
	Database string `json:"database,omitempty"`
	Table    string `json:"table,omitempty"`
	SQL      string `json:"sql,omitempty"`
	Limit    int    `json:"limit"`
}

// parseDeepLink asks the tabscheme extension to read a link. The host does not
// parse URLs itself: the grammar belongs to the extension, so a link means the
// same thing to the command line, the window and a test.
func (a *App) parseDeepLink(raw string) (deepLink, error) {
	chunk, err := a.RunExtensionAction(context.Background(), "tabscheme", "parse", map[string]any{"url": raw})
	if err != nil {
		return deepLink{}, err
	}
	if len(chunk.Rows) != 1 || len(chunk.Rows[0]) != 6 {
		return deepLink{}, fmt.Errorf("链接解析结果不完整")
	}
	row := chunk.Rows[0]
	return deepLink{
		Action:   asString(row[0]),
		Conn:     asString(row[1]),
		Database: asString(row[2]),
		Table:    asString(row[3]),
		SQL:      asString(row[4]),
		Limit:    int(asInt64(row[5])),
	}, nil
}

// applyDeepLink runs a link: open connects the saved connection, query runs
// one read through the host's read-only path. It returns the link and the
// action's own answer, which the command-line form prints.
func (a *App) applyDeepLink(raw string) (deepLink, extension.Chunk, error) {
	link, err := a.parseDeepLink(raw)
	if err != nil {
		return link, extension.Chunk{}, err
	}
	chunk, err := a.RunExtensionAction(context.Background(), "tabscheme", link.Action, map[string]any{
		"connId":   link.Conn,
		"database": link.Database,
		"table":    link.Table,
		"sql":      link.SQL,
		"limit":    link.Limit,
	})
	return link, chunk, err
}

// isTabulaURL reports whether one command-line argument is a deep link. The
// operating system hands the whole URL over as one argument, and it arrives
// case-insensitively from some tools.
func isTabulaURL(arg string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(arg)), "tabula://")
}

// deepLinkDelivery is how a link reaches an open window. Before the window
// exists (a cold start with the link as its argument) the link is queued; once
// the window is up, links are emitted as they arrive and the queue is only a
// fallback the window drains on mount.
//
// What travels is the parsed link, never the raw URL: the grammar lives in the
// tabscheme extension, so the window does not need a second parser.
type deepLinkDelivery struct {
	mu      sync.Mutex
	pending []deepLink
	emit    func(name string, data any)
}

// setEmitter installs the window's event sink. It is called once, when the
// GUI application object exists.
func (d *deepLinkDelivery) setEmitter(emit func(name string, data any)) {
	d.mu.Lock()
	d.emit = emit
	d.mu.Unlock()
}

// deliver routes one link: to the window when there is one, otherwise into the
// queue the window will drain.
func (d *deepLinkDelivery) deliver(link deepLink) {
	d.mu.Lock()
	emit := d.emit
	if emit == nil {
		d.pending = append(d.pending, link)
	}
	d.mu.Unlock()
	if emit != nil {
		emit(deepLinkEvent, link)
	}
}

// takePending returns the queued links and empties the queue.
func (d *deepLinkDelivery) takePending() []deepLink {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.pending
	d.pending = nil
	return out
}

// HandleDeepLink is the entry point for a link from outside: a second
// instance's argument or a cold start's argument. A link that does not parse is
// logged — the window cannot show a dialog for it, and the command-line form
// reports the same error on stderr.
func (a *App) HandleDeepLink(raw string) {
	link, err := a.parseDeepLink(raw)
	if err != nil {
		log.Printf("链接: %v", err)
		return
	}
	a.links.deliver(link)
}

// deepLinkReport is the command-line form's answer: the link as it was
// understood, and what it did.
type deepLinkReport struct {
	Link   deepLink    `json:"link"`
	Result interface{} `json:"result"`
}

// runDeepLink prints one link's effect as JSON and returns the exit code: 2
// for a link that does not parse, 1 for a link the database refused.
func runDeepLink(app *App, raw string) int {
	link, chunk, err := app.applyDeepLink(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "链接: %v\n", err)
		if link.Action == "" {
			return 2 // 用法错误：链接本身无法理解
		}
		return 1
	}
	report := deepLinkReport{Link: link}
	if link.Action == "open" {
		id, name, typ := "", "", ""
		if len(chunk.Rows) == 1 && len(chunk.Rows[0]) == 3 {
			id, name, typ = asString(chunk.Rows[0][0]), asString(chunk.Rows[0][1]), asString(chunk.Rows[0][2])
		}
		report.Result = map[string]any{"id": id, "name": name, "type": typ}
	} else {
		report.Result = map[string]any{"columns": chunk.Columns, "rows": chunk.Rows}
	}
	out, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "链接: %v\n", err)
		return 1
	}
	fmt.Println(string(out))
	return 0
}
