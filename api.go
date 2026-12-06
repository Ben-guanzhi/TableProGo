package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"tablepro-go/internal/llm"

	"github.com/Ben-guanzhi/TableProGo/tableproxlsx"
	"github.com/Ben-guanzhi/dbcore"
)

// statusOK is the shared success payload of the mutating endpoints.
var statusOK = map[string]string{"status": "ok"}

// apiBodyLimit caps one JSON request body. The endpoints are loopback-only, but
// they are still reachable by any local process holding the API token, and a
// decode of an unbounded body is a free way to exhaust the process's memory
// (the MCP endpoint caps itself tighter; bulk imports upload by file path, not
// body, so nothing here needs more).
const apiBodyLimit = 32 << 20

// post registers one POST endpoint of the JSON API: decode the request body
// into Req, run call, and map the result onto the shared convention — 405 for
// a non-POST request, errStatus (or 400) for a body that does not decode or a
// call that fails, otherwise the encoded response. Every handler used to
// hand-write this same skeleton.
func post[Req any](a *App, mux *http.ServeMux, path string, errStatus int, call func(*App, Req) (any, error)) {
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var body Req
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyLimit)).Decode(&body); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		resp, err := call(a, body)
		if err != nil {
			writeError(w, errStatus, err.Error())
			return
		}
		writeJSON(w, resp)
	})
}

// serveExecuteStream answers /api/execute-stream with NDJSON, flushing each
// event so the grid paints before the server finishes reading. Hand-written
// because post() buffers a single JSON body.
func (a *App) serveExecuteStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var body queryRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyLimit)).Decode(&body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	emit := func(ev StreamEvent) error {
		if err := enc.Encode(ev); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	// A client that disconnects cancels the statement: the request context is
	// the parent of the run context, and the emit error stops the loop.
	streamErr := a.StreamQuery(r.Context(), body.ConnID, body.TabID, body.Query, body.Database, emit)
	if streamErr != nil {
		_ = emit(StreamEvent{Type: "error", Error: streamErr.Error()})
	}
}

// serveSearchData answers /api/search-data with NDJSON progress events: one
// per table scanned (hits included) plus a terminal done. A client that
// disconnects cancels the walk — r.Context() is the parent of the run context,
// exactly as /api/execute-stream does for statements.
func (a *App) serveSearchData(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var body struct {
		ConnID   string `json:"connId"`
		Database string `json:"database"`
		Keyword  string `json:"keyword"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyLimit)).Decode(&body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	emit := func(ev SearchDataEvent) error {
		if err := enc.Encode(ev); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	if err := a.SearchTableData(r.Context(), body.ConnID, body.Database, body.Keyword, emit); err != nil {
		_ = emit(SearchDataEvent{Type: "done", Error: err.Error()})
	}
}

// Request shapes of the POST route table, kept in one place so the JSON
// contract stays reviewable at a glance.

type idRequest struct {
	ID string `json:"id"`
}

// emptyRequest is the body of a POST that needs no parameters (has-passcode,
// clear-passcode, disconnect-all): decoding {} into it always succeeds, and a
// client sending a body anyway stays harmless.
type emptyRequest struct{}

// passcodeRequest carries a local passcode for set/verify (P2-9). It crosses
// the token-guarded localhost API exactly like a connection password does, and
// is never logged.
type passcodeRequest struct {
	Passcode string `json:"passcode"`
}

type connIDRequest struct {
	ConnID string `json:"connId"`
	TabID  string `json:"tabId"`
}

type connDatabaseRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
}

// sessionKillRequest 是终止会话的请求体：PID 由内核 ValidProcessID 校验。
type sessionKillRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	PID      string `json:"pid"`
}

type tableRefRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	// Type is the tab's object kind ("table" | "view"); the structure page uses
	// it to decide whether to read a view definition or table-only extras.
	Type string `json:"type"`
}

// routineRefRequest addresses one stored function or procedure by name.
type routineRefRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Name     string `json:"name"`
}

type sqlNameRequest struct {
	tableRefRequest
	Scope string `json:"scope"`
}

type createTableTemplateRequest struct {
	DBType string `json:"dbType"`
	Schema string `json:"schema"`
}

type queryRequest struct {
	ConnID   string `json:"connId"`
	Query    string `json:"query"`
	Database string `json:"database"`
	// TabID scopes the run so /api/cancel-query can stop THIS tab's
	// statement without touching a neighbouring tab's (wave 34 semantics).
	TabID string `json:"tabId"`
}

// llmAskRequest is one question for the assistant.
type llmAskRequest struct {
	Question string `json:"question"`
}

// sessionTitleRequest is the window-title follow body: the active tab's
// connection and database (privacy mode sends masked names from the frontend).
type sessionTitleRequest struct {
	Conn string `json:"conn"`
	DB   string `json:"db"`
}

// llmRefineRequest is the repair loop's body: user's correction for one proposal.

type llmRefineRequest struct {
	ID       string `json:"id"`
	Feedback string `json:"feedback"`
}

// llmExplainRequest asks for the clause-step breakdown of one SQL statement.
type llmExplainRequest struct {
	SQL string `json:"sql"`
}

// llmProposalRequest addresses one proposed statement.
type llmProposalRequest struct {
	ID string `json:"id"`
}

// llmConfigRequest carries the provider settings; Save says whether to persist them.
type llmConfigRequest struct {
	Config llm.Config `json:"config"`
	Save   bool       `json:"save"`
}

// txRequest addresses one tab's transaction.
type txRequest struct {
	ConnID   string `json:"connId"`
	TabID    string `json:"tabId"`
	Database string `json:"database"`
	// Isolation is the transaction-level override (TXN-03); empty keeps the
	// connection's configured level.
	Isolation string `json:"isolation"`
}

// tabQueryRequest is queryRequest plus the tab, so the statement joins that tab's
// open transaction.
type tabQueryRequest struct {
	ConnID   string `json:"connId"`
	TabID    string `json:"tabId"`
	Query    string `json:"query"`
	Database string `json:"database"`
}

type previewRequest struct {
	ConnID string `json:"connId"`
	// TabID scopes the page read so /api/cancel-query can stop THIS tab's
	// preview without touching a neighbouring tab's query.
	TabID    string        `json:"tabId"`
	Database string        `json:"database"`
	Schema   string        `json:"schema"`
	Table    string        `json:"table"`
	Limit    int           `json:"limit"`
	Offset   int           `json:"offset"`
	Filters  []TableFilter `json:"filters"`
	// After and Before are the key of a page already shown: the next page is
	// sought forward from After, the previous one backwards from Before. Both
	// are ignored when the object has no key to seek by.
	After  []string `json:"after"`
	Before []string `json:"before"`
}

type fkValuesRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	Column   string `json:"column"`
	Limit    int    `json:"limit"`
}

type exportInsertRequest struct {
	ConnID   string          `json:"connId"`
	Database string          `json:"database"`
	Schema   string          `json:"schema"`
	Table    string          `json:"table"`
	Columns  []string        `json:"columns"`
	Rows     [][]interface{} `json:"rows"`
}

type exportXlsxRequest struct {
	Columns []tableproxlsx.Column `json:"columns"`
	Rows    [][]interface{}       `json:"rows"`
}

type tableActionRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	Action   string `json:"action"`
	NewName  string `json:"newName"`
}

type kvValueRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Key      string `json:"key"`
}

// kvValuePageRequest addresses one continuation window of a key's value: the
// cursor is the opaque `next` the previous window returned (P3-3 paging).
type kvValuePageRequest struct {
	kvValueRequest
	Cursor string `json:"cursor"`
}

type kvKeysRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Cursor   string `json:"cursor"`
	Count    int    `json:"count"`
}

type kvKeyTTLRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Key      string `json:"key"`
	Seconds  int64  `json:"seconds"`
}

type kvKeyRenameRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Key      string `json:"key"`
	NewName  string `json:"newName"`
}

type kvElementRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Key      string `json:"key"`
	Identity string `json:"identity"`
	ID       string `json:"id"`
	Column   string `json:"column"`
	Value    string `json:"value"`
}

type kvFieldRequest struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type kvRowRequest struct {
	ConnID   string           `json:"connId"`
	Database string           `json:"database"`
	Key      string           `json:"key"`
	Kind     string           `json:"kind"`
	Member   string           `json:"member"`
	ID       string           `json:"id"`
	Fields   []kvFieldRequest `json:"fields"`
}

type historyRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Table    string `json:"table"`
	Limit    int    `json:"limit"`
}

type historyFilterRequest struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Table    string `json:"table"`
}

type searchRequest struct {
	Pattern string `json:"pattern"`
	Limit   int    `json:"limit"`
}

// routes builds the JSON API's route table. Split out of the server start so tests
// can mount it on an httptest recorder instead of a real listener.
func (a *App) routes() *http.ServeMux {
	mux := http.NewServeMux()

	// test-connection opens, pings and closes a throwaway connection without
	// touching saved state, and logs the attempt: hand-written on purpose.
	mux.HandleFunc("/api/test-connection", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var config ConnectionConfig
		if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		log.Printf("API test-connection: type=%s host=%s:%d db=%s user=%s encrypt=%s",
			config.Type, config.Host, config.Port, config.Database, config.Username, config.SSLMode)
		if err := a.TestConnection(config); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	})

	// connections and settings are the only GET+POST endpoints; the rest of
	// the surface is POST-only and lives in the route table below.
	mux.HandleFunc("/api/connections", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			conns := a.GetConnections()
			writeJSON(w, conns)
		case http.MethodPost:
			var config ConnectionConfig
			if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
				writeError(w, 400, err.Error())
				return
			}
			if err := a.AddConnection(config); err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, map[string]string{"status": "ok"})
		default:
			w.WriteHeader(405)
		}
	})

	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, a.GetSettings())
		case http.MethodPost:
			var settings AppSettings
			if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
				writeError(w, 400, err.Error())
				return
			}
			if err := a.SaveSettings(settings); err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, map[string]string{"status": "ok"})
		default:
			w.WriteHeader(405)
		}
	})

	post(a, mux, "/api/connections/update", 500, func(a *App, config ConnectionConfig) (any, error) {
		if err := a.UpdateConnection(config); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	// Local passcode (P2-9): the UI caches only "has one"; hashing, storage and
	// verification live here (passcode.go), never in localStorage.
	post(a, mux, "/api/passcode/has", 500, func(a *App, _ emptyRequest) (any, error) {
		return map[string]bool{"has": a.HasPasscode()}, nil
	})
	post(a, mux, "/api/passcode/set", 400, func(a *App, body passcodeRequest) (any, error) {
		if err := a.SetPasscode(body.Passcode); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/passcode/verify", 200, func(a *App, body passcodeRequest) (any, error) {
		return map[string]bool{"ok": a.VerifyPasscode(body.Passcode)}, nil
	})
	post(a, mux, "/api/passcode/clear", 500, func(a *App, _ emptyRequest) (any, error) {
		if err := a.ClearPasscode(); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	// System idle seconds for the frontend's lock watcher (-1 = the platform
	// does not report it, so the watcher falls back to in-page activity).
	post(a, mux, "/api/system-idle", 500, func(a *App, _ emptyRequest) (any, error) {
		seconds, err := systemIdleSeconds()
		if err != nil || seconds < 0 {
			seconds = -1
		}
		return map[string]int{"seconds": seconds}, nil
	})
	// The lock disconnects everything behind it: no live session may outlive
	// the lock screen.
	post(a, mux, "/api/disconnect-all", 500, func(a *App, _ emptyRequest) (any, error) {
		a.DisconnectAll()
		return statusOK, nil
	})
	post(a, mux, "/api/connections/delete", 500, func(a *App, body idRequest) (any, error) {
		if err := a.DeleteConnection(body.ID); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/connect", 400, func(a *App, body idRequest) (any, error) {
		if err := a.Connect(body.ID); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/disconnect", 500, func(a *App, body idRequest) (any, error) {
		if err := a.Disconnect(body.ID); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/databases", 400, func(a *App, body connIDRequest) (any, error) {
		return a.GetDatabases(body.ConnID)
	})
	post(a, mux, "/api/sessions", 400, func(a *App, body connDatabaseRequest) (any, error) {
		return a.ListServerSessions(body.ConnID, body.Database)
	})
	post(a, mux, "/api/server-vars", 400, func(a *App, body connDatabaseRequest) (any, error) {
		return a.ListServerVariables(body.ConnID, body.Database)
	})
	post(a, mux, "/api/export-dictionary", 500, func(a *App, body dictionaryRequest) (any, error) {
		return a.exportDictionary(body)
	})
	mux.HandleFunc("/api/result-to-table", a.handleSaveResultToTable)
	mux.HandleFunc("/api/generate-data", a.handleGenerateData)
	mux.HandleFunc("/api/user-list", a.handleUserList)
	mux.HandleFunc("/api/user-ddl", a.handleUserDDL)
	post(a, mux, "/api/sessions/kill", 400, func(a *App, body sessionKillRequest) (any, error) {
		return statusOK, a.KillServerSession(body.ConnID, body.Database, body.PID)
	})
	post(a, mux, "/api/tables", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.GetTables(body.ConnID, body.Database, body.Schema)
	})
	post(a, mux, "/api/schemas", 400, func(a *App, body connDatabaseRequest) (any, error) {
		return a.GetSchemas(body.ConnID, body.Database)
	})
	post(a, mux, "/api/columns", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.GetColumns(body.ConnID, body.Database, body.Schema, body.Table)
	})
	post(a, mux, "/api/query-columns", 400, func(a *App, body queryRequest) (any, error) {
		return a.QueryColumns(body.ConnID, body.Query, body.Database)
	})
	post(a, mux, "/api/structure", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.GetTableStructure(body.ConnID, body.Database, body.Schema, body.Table, body.Type)
	})
	// The relationship diagram of one schema: every base table with its columns
	// and foreign keys, read-only, so the frontend can lay it out as an SVG.
	post(a, mux, "/api/er", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.GetERDiagram(body.ConnID, body.Database, body.Schema)
	})
	// One ERD foreign-key edit endpoint: a `preview` request only renders, an
	// apply runs the statements under the Safe Mode guard (a pause comes back
	// structured, and /api/er/fk-confirmed re-sends after the confirmation).
	post(a, mux, "/api/er/fk", 400, func(a *App, body ERFKEditRequest) (any, error) {
		if body.Preview {
			return a.PreviewERFKEdit(body)
		}
		res, err := a.ApplyERFKEdit(body)
		if err != nil {
			if reason, paused := isNeedsConfirmation(err); paused {
				return map[string]any{
					"needsConfirmation": true,
					"reason":            reason,
					"statements":        res.Statements,
					"warnings":          res.Warnings,
					"rollback":          res.Rollback,
				}, nil
			}
			return nil, err
		}
		return res, nil
	})
	post(a, mux, "/api/er/fk-confirmed", 400, func(a *App, body ERFKEditRequest) (any, error) {
		return a.ApplyERFKEditConfirmed(body)
	})
	// Schema comparison and synchronization. The comparison rules live in
	// dbcore/schemadiff; the apply route takes a plan id and entry ids rather
	// than SQL, so a client can only run statements this process computed.
	post(a, mux, "/api/compare", 400, func(a *App, body CompareRequest) (any, error) {
		return a.CompareSchemas(body.Source, body.Target, body.Options)
	})
	post(a, mux, "/api/compare/apply", 400, func(a *App, body ApplySyncRequest) (any, error) {
		return a.ApplySync(body)
	})
	// W10: the plugins panel. Listing is read-only and reports the same three
	// trust states the startup gate acts on; trusting is a write the user makes
	// explicitly, and it is what turns "unknown" into "trusted" for the next run.
	mux.HandleFunc("/api/plugins", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			panel, err := a.ListPlugins()
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			writeJSON(w, panel)
		default:
			w.WriteHeader(405)
		}
	})
	// W17: the console-action surface. A plugin-backed connection declares the actions
	// it offers (a vector search, a message consume, a config publish) and the host runs
	// them by id with the caller's args. The host stays domain-blind on purpose, so a
	// new engine is a plugin, not a change here.
	mux.HandleFunc("/api/plugin/actions", a.handlePluginActions)
	mux.HandleFunc("/api/plugin/action/run", a.handlePluginRunAction)
	// W-T2: the workbench HTTP face. State is the tabs/channels/policy snapshot
	// the terminal panel renders; channel drives one PTY; broadcast is the
	// withhold/confirm pair (AD-3: the emission runs only on the confirmed
	// route, and the flag cannot bypass the prompt).
	mux.HandleFunc("/api/workbench/state", a.handleWorkbenchState)
	mux.HandleFunc("/api/workbench/channel", a.handleWorkbenchChannel)
	mux.HandleFunc("/api/workbench/broadcast", a.handleWorkbenchBroadcast)
	mux.HandleFunc("/api/workbench/broadcast-confirmed", a.handleWorkbenchBroadcastConfirmed)
	// W-T3: recording (asciinema v3 casts) + the shortcut library. Run rides the
	// broadcast gate — the confirm is the -confirmed shape, never a flag.
	mux.HandleFunc("/api/workbench/record", a.handleWorkbenchRecord)
	mux.HandleFunc("/api/workbench/shortcuts", a.handleWorkbenchShortcut)
	// W-F1: files over the plugin's files.session. Upload is the two-step
	// acquisition (stage → commit) with both inverses tracked host-side.
	mux.HandleFunc("/api/workbench/files", a.handleWorkbenchFiles)
	mux.HandleFunc("/api/workbench/monitor", a.handleWorkbenchMonitor)
	// W-C1: containers ride the ssh tunnel (tunnel.proxy) — a SECOND plugin
	// over the same store; the endpoint is absent unless both are loaded.
	mux.HandleFunc("/api/workbench/containers", a.handleWorkbenchContainers)
	// W-Q1: MQTT (publish gated behind Safe Mode, subscribe a tracked acquisition)
	// + W-N1's host-local notes.
	mux.HandleFunc("/api/workbench/mqtt", a.handleWorkbenchMQTT)
	mux.HandleFunc("/api/workbench/notes", a.handleWorkbenchNotes)
	// W-D1: remote desktops (RDP emission with .rdp file compensation, VNC channel relay).
	mux.HandleFunc("/api/workbench/desktop", a.handleWorkbenchDesktop)
	// W-A1/A2: the assistant (host-privileged context, forced SQL preview, and the
	// mcp.tools permission table it consults).
	mux.HandleFunc("/api/workbench/ai", a.handleWorkbenchAI)
	mux.HandleFunc("/api/workbench/mcptools", a.handleWorkbenchMCPTools)
	// W-S1: the extension catalog (digest-verified install) and team sync
	// (manifest + scrubbed archive only, LWW with conflict copies).
	mux.HandleFunc("/api/workbench/extensions", a.handleWorkbenchExtensions)
	mux.HandleFunc("/api/workbench/sync", a.handleWorkbenchSync)
	post(a, mux, "/api/plugins/trust", 400, func(a *App, body struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}) (any, error) {
		return a.TrustPlugin(body.Path, body.Type)
	})
	post(a, mux, "/api/plugins/untrust", 400, func(a *App, body struct {
		Path string `json:"path"`
	}) (any, error) {
		if err := a.UntrustPlugin(body.Path); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	})
	post(a, mux, "/api/plugins/ensure-registry", 400, func(a *App, _ struct{}) (any, error) {
		if err := a.ensureDefaultPluginRegistry(); err != nil {
			return nil, err
		}
		return map[string]string{"path": pluginRegistryPath()}, nil
	})
	// W12: importing connections from another client. Preview by default — the
	// same preview-then-apply discipline as transfer and sync — and Apply only
	// appends, never overwrites an existing name.
	post(a, mux, "/api/connections/import", 400, func(a *App, body ConnImportRequest) (any, error) {
		return a.ImportConnections(body)
	})
	// P3 (T3.4): migrating from db-dev. Status only reads the old profile's
	// directory listing; the migration itself previews unless Apply is set.
	post(a, mux, "/api/connections/tabula-migration/status", 400, func(a *App, _ struct{}) (any, error) {
		return a.TabulaMigrationStatus(), nil
	})
	post(a, mux, "/api/connections/tabula-migration", 400, func(a *App, body TabulaMigrationRequest) (any, error) {
		return a.MigrateFromTabula(body)
	})
	// W13: write the agent skill file so a shell agent discovers how to drive this
	// binary. A generated artifact, overwritten on purpose: a stale copy would
	// describe flags that no longer exist.
	post(a, mux, "/api/agent-skill", 400, func(a *App, _ struct{}) (any, error) {
		path, err := WriteAgentSkill()
		if err != nil {
			return nil, err
		}
		return map[string]string{"path": path}, nil
	})
	// W15 (private distribution): which build is this, and — only when the owner has
	// configured a version URL — is there a newer one. Nothing is sent to the
	// network unless a URL exists, and the request is a bare GET.
	post(a, mux, "/api/build-info", 400, func(a *App, _ struct{}) (any, error) {
		return CurrentBuild(), nil
	})
	post(a, mux, "/api/update-check", 400, func(a *App, body struct {
		URL string `json:"url"`
	}) (any, error) {
		return CheckForUpdate(body.URL), nil
	})
	// W11b: SQL notebooks. The expansion is server-side (sqltext.ExpandNotebook), so
	// the statement that runs is decided here rather than in the editor.
	post(a, mux, "/api/notebooks", 400, func(a *App, _ struct{}) (any, error) {
		list, err := a.LoadNotebooks()
		if err != nil {
			return nil, err
		}
		return map[string]any{"notebooks": list}, nil
	})
	post(a, mux, "/api/notebooks/save", 400, func(a *App, body Notebook) (any, error) {
		list, err := a.SaveNotebook(body)
		if err != nil {
			return nil, err
		}
		return map[string]any{"notebooks": list}, nil
	})
	post(a, mux, "/api/notebooks/delete", 400, func(a *App, body struct {
		ID string `json:"id"`
	}) (any, error) {
		list, err := a.DeleteNotebook(body.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"notebooks": list}, nil
	})
	post(a, mux, "/api/notebooks/run", 400, func(a *App, body NotebookRunRequest) (any, error) {
		return a.RunNotebookCell(body), nil
	})
	// W9: Oracle object health. The list is read-only; the recompile is a
	// data-dictionary write and takes the same guard every other write takes.
	post(a, mux, "/api/oracle/invalid-objects", 400, func(a *App, body struct {
		ConnID   string `json:"connId"`
		Database string `json:"database"`
		Schema   string `json:"schema"`
	}) (any, error) {
		return a.ListInvalidObjects(body.ConnID, body.Database, body.Schema), nil
	})
	post(a, mux, "/api/oracle/recompile", 400, func(a *App, body OracleRecompileRequest) (any, error) {
		return a.RecompileObject(body), nil
	})
	post(a, mux, "/api/oracle/dependencies", 400, func(a *App, body struct {
		ConnID   string `json:"connId"`
		Database string `json:"database"`
		Schema   string `json:"schema"`
		Object   string `json:"object"`
	}) (any, error) {
		deps, err := a.ListObjectDependencies(body.ConnID, body.Database, body.Schema, body.Object)
		if err != nil {
			return nil, err
		}
		return map[string]any{"dependencies": deps}, nil
	})
	// shows; Apply re-derives the plan from the request (never trusting one),
	// requires Confirm, and stops at the first table that fails.
	post(a, mux, "/api/transfer/preview", 400, func(a *App, body TransferRequest) (any, error) {
		return a.PreviewTransfer(body)
	})
	post(a, mux, "/api/transfer/apply", 400, func(a *App, body TransferRequest) (any, error) {
		return a.ApplyTransfer(body)
	})
	// W6: row-level sync. Preview merges the two tables and stores the plan;
	// Apply runs the ticked changes by id, in one transaction, and requires
	// confirm — a plan the user never saw cannot drive a delete.
	post(a, mux, "/api/rowsync/preview", 400, func(a *App, body RowSyncRequest) (any, error) {
		return a.RowSyncPreview(body)
	})
	post(a, mux, "/api/rowsync/apply", 400, func(a *App, body RowSyncApplyRequest) (any, error) {
		return a.RowSyncApply(body)
	})
	post(a, mux, "/api/preview", 400, func(a *App, body previewRequest) (any, error) {
		return a.previewPage(body.ConnID, body.TabID, body.Database, body.Schema, body.Table,
			body.Limit, body.Offset, body.Filters, body.After, body.Before), nil
	})
	post(a, mux, "/api/fk-values", 400, func(a *App, body fkValuesRequest) (any, error) {
		return a.ForeignKeyValues(body.ConnID, body.Database, body.Schema, body.Table, body.Column, body.Limit)
	})
	post(a, mux, "/api/foreign-keys", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.ForeignKeys(body.ConnID, body.Database, body.Schema, body.Table)
	})
	post(a, mux, "/api/export-insert", 400, func(a *App, body exportInsertRequest) (any, error) {
		script, err := a.InsertScript(body.ConnID, body.Database, body.Schema, body.Table, body.Columns, body.Rows)
		if err != nil {
			return nil, err
		}
		return map[string]string{"sql": script}, nil
	})
	// XLSX export streams the workbook as the response body (P1-13): no base64,
	// no full-size buffer on the server. It renders into a temp file first so a
	// refusal (row cap, no columns) still answers with a clean JSON error
	// instead of a truncated attachment.
	mux.HandleFunc("/api/export-xlsx", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var body exportXlsxRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		tmp, err := os.CreateTemp("", "tablepro-export-*.xlsx")
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		defer func() { _ = os.Remove(tmp.Name()) }()
		defer func() { _ = tmp.Close() }()
		if err := a.WorkbookTo(tmp, body.Columns, body.Rows); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		w.Header().Set("Content-Type", xlsxMimeType)
		w.Header().Set("Content-Disposition", `attachment; filename="export.xlsx"`)
		if _, err := io.Copy(w, tmp); err != nil {
			// The client went away mid-download; nothing left to tell it.
			log.Printf("stream xlsx: %v", err)
		}
	})
	// The deep-link queue a window drains on mount: a link that arrived before
	// the page existed (a cold start with tabula:// as the argument) would
	// otherwise be missed, since the event sink is only wired once the window
	// is up.
	mux.HandleFunc("/api/deeplink/pending", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		writeJSON(w, map[string]any{"links": a.links.takePending()})
	})
	mux.HandleFunc("/api/favorites", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, a.ListFavorites())
		case http.MethodPost:
			var body struct {
				ConnID   string `json:"connId"`
				Database string `json:"database"`
				Name     string `json:"name"`
				SQL      string `json:"sql"`
				Folder   string `json:"folder"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeError(w, 400, err.Error())
				return
			}
			entry, err := a.AddFavorite(body.ConnID, body.Database, body.Name, body.SQL, body.Folder)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, entry)
		default:
			w.WriteHeader(405)
		}
	})
	post(a, mux, "/api/favorites/delete", 400, func(a *App, body struct {
		ID string `json:"id"`
	}) (any, error) {
		return nil, a.DeleteFavorite(body.ID)
	})
	// W1-b: a folder is renamed across every entry it holds, or dissolved with
	// its entries moved back to the ungrouped list. Both return the moved
	// count so the toast can say what changed.
	post(a, mux, "/api/favorites/folder/rename", 400, func(a *App, body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}) (any, error) {
		moved, err := a.RenameFavoriteFolder(body.From, body.To)
		if err != nil {
			return nil, err
		}
		return map[string]int{"moved": moved}, nil
	})
	post(a, mux, "/api/favorites/folder/unfile", 400, func(a *App, body struct {
		Folder string `json:"folder"`
	}) (any, error) {
		moved, err := a.UnfileFavoriteFolder(body.Folder)
		if err != nil {
			return nil, err
		}
		return map[string]int{"moved": moved}, nil
	})

	// W4-a: what the user's own ~/.ssh/config says about a host, so the dialog
	// can prefill instead of asking for values already written down once. A
	// missing config is an empty answer, not an error.
	post(a, mux, "/api/ssh-config/resolve", 400, func(a *App, body struct {
		Host string `json:"host"`
	}) (any, error) {
		return a.ResolveSSHConfig(body.Host)
	})
	post(a, mux, "/api/ssh-config/load", 400, func(a *App, _ struct{}) (any, error) {
		return a.LoadSSHConfig()
	})
	// W4-d: a pasted connection URL, parsed into the dialog's own shape.
	post(a, mux, "/api/parse-uri", 400, func(a *App, body struct {
		URI string `json:"uri"`
	}) (any, error) {
		cfg, err := ParseConnectionURI(body.URI)
		if err != nil {
			return nil, err
		}
		return map[string]any{"config": cfg, "masked": MaskConnectionURI(body.URI)}, nil
	})

	post(a, mux, "/api/structure-preview", 400, func(a *App, body StructureEditRequest) (any, error) {
		return a.PreviewStructureEdit(body)
	})
	// A Safe Mode pause is structured (like /api/table-action): the UI
	// confirms and re-sends through the -confirmed route.
	post(a, mux, "/api/structure-edit", 400, func(a *App, body StructureEditRequest) (any, error) {
		res, err := a.ApplyStructureEdit(body)
		if err != nil {
			if reason, paused := isNeedsConfirmation(err); paused {
				// Warnings must travel with the pause: the dialog renders
				// preview.warnings.length on receipt, and a missing key is a
				// TypeError that unmounts the whole tree — dead end for the
				// confirm loop.
				return map[string]any{
					"needsConfirmation": true,
					"reason":            reason,
					"statements":        res.Statements,
					"warnings":          res.Warnings,
				}, nil
			}
			return nil, err
		}
		return res, nil
	})
	post(a, mux, "/api/structure-edit-confirmed", 400, func(a *App, body StructureEditRequest) (any, error) {
		return a.ApplyStructureEditConfirmed(body)
	})
	post(a, mux, "/api/structure-edit/rollback", 400, func(a *App, body StructureRollbackRequest) (any, error) {
		res, err := a.ApplyStructureRollback(body)
		if err != nil {
			if reason, paused := isNeedsConfirmation(err); paused {
				return map[string]any{
					"needsConfirmation": true,
					"reason":            reason,
					"statements":        res.Statements,
					"warnings":          res.Warnings,
					"applied":           res.Applied,
				}, nil
			}
			return nil, err
		}
		return res, nil
	})
	post(a, mux, "/api/structure-edit/rollback-confirmed", 400, func(a *App, body StructureRollbackRequest) (any, error) {
		return a.ApplyStructureRollbackConfirmed(body)
	})
	post(a, mux, "/api/trigger-definition", 400, func(a *App, body tableRefRequest) (any, error) {
		def, err := a.GetTriggerDefinition(body.ConnID, body.Database, body.Schema, body.Table)
		if err != nil {
			return nil, err
		}
		return map[string]string{"definition": def}, nil
	})
	post(a, mux, "/api/routines", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.GetRoutines(body.ConnID, body.Database, body.Schema)
	})
	post(a, mux, "/api/routine-definition", 400, func(a *App, body routineRefRequest) (any, error) {
		def, err := a.GetRoutineDefinition(body.ConnID, body.Database, body.Schema, body.Name)
		if err != nil {
			return nil, err
		}
		return map[string]string{"definition": def}, nil
	})
	post(a, mux, "/api/enums", 400, func(a *App, body tableRefRequest) (any, error) {
		return a.GetEnumTypes(body.ConnID, body.Database, body.Schema)
	})

	post(a, mux, "/api/backup", 400, func(a *App, body BackupRequest) (any, error) {
		return a.Backup(body)
	})

	mux.HandleFunc("/api/format-sql", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var body struct {
			SQL string `json:"sql"`
			// Preset selects the layout (W2-c): "default" | "compact" |
			// "expanded"; empty means default, so existing callers keep the
			// historical formatting.
			Preset string `json:"preset"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		// The formatter is the built-in SQL format extension: a scanner with no
		// connection involved, reached through the extension registry. An
		// unknown preset falls back to the default rather than failing the
		// call; a disabled extension answers with a clean error.
		impl, release, err := a.feature(entrySQLFormat)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		defer release()
		writeJSON(w, map[string]string{
			"sql": impl.(sqlFormatPort).Format(body.Preset, body.SQL),
		})
	})

	mux.HandleFunc("/api/security-notice", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		writeJSON(w, map[string]string{"notice": a.SecurityNotice()})
	})
	post(a, mux, "/api/table-action", 400, func(a *App, body tableActionRequest) (any, error) {
		statement, err := a.TableAction(body.ConnID, body.Database, body.Schema, body.Table, body.Action, body.NewName)
		if err != nil {
			// A Safe Mode pause is not a failure: hand the statement and the
			// reason back so the UI can confirm and resend.
			if reason, paused := isNeedsConfirmation(err); paused {
				return map[string]any{"needsConfirmation": true, "reason": reason, "statement": statement}, nil
			}
			return nil, err
		}
		return map[string]string{"status": "ok", "statement": statement}, nil
	})
	// Safe Mode: the UI confirms, then re-sends through this route, mirroring
	// /api/execute-confirmed — skipping the prompt cannot be a request flag.
	post(a, mux, "/api/table-action-confirmed", 400, func(a *App, body tableActionRequest) (any, error) {
		statement, err := a.TableActionConfirmed(body.ConnID, body.Database, body.Schema, body.Table, body.Action, body.NewName)
		if err != nil {
			return nil, err
		}
		return map[string]string{"status": "ok", "statement": statement}, nil
	})
	post(a, mux, "/api/execute", 400, func(a *App, body queryRequest) (any, error) {
		return a.ExecuteQuery(body.ConnID, body.Query, body.Database), nil
	})
	// Safe Mode: the UI confirms, then re-sends through this route. Keeping it
	// separate means a client cannot bypass the prompt by setting a flag.
	post(a, mux, "/api/execute-confirmed", 400, func(a *App, body queryRequest) (any, error) {
		return a.ExecuteQueryConfirmed(body.ConnID, body.Query, body.Database), nil
	})
	// The plan reader: the statement is never executed (see explain.go), so it
	// has no Safe Mode gate and no confirmed variant.
	post(a, mux, "/api/explain", 400, func(a *App, body queryRequest) (any, error) {
		return a.ExplainQuery(body.ConnID, body.Query, body.Database), nil
	})
	// W11: the same plan as a tree, for the visual view. Read-only for the same
	// reason: a plan never runs the statement.
	post(a, mux, "/api/explain-plan", 400, func(a *App, body queryRequest) (any, error) {
		return a.ExplainPlanTree(body.ConnID, body.Query, body.Database)
	})
	// The AI assistant: a chat whose model reaches the database through the MCP
	// tools (llm.go). The provider settings live in their own file.
	// The assistant's write path: the model proposes, the user disposes. These
	// three routes are the whole of it — nothing else runs a proposed statement.
	post(a, mux, "/api/llm/proposals", 400, func(a *App, body connIDRequest) (any, error) {
		return map[string]any{"proposals": a.PendingProposals()}, nil
	})
	post(a, mux, "/api/llm/proposal/accept", 400, func(a *App, body llmProposalRequest) (any, error) {
		result, err := a.AcceptProposal(body.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"result": result}, nil
	})
	post(a, mux, "/api/llm/proposal/reject", 400, func(a *App, body llmProposalRequest) (any, error) {
		return map[string]bool{"rejected": a.RejectProposal(body.ID) == nil}, nil
	})
	// 窗口标题跟随会话（波 94 界面对标，Navicat/TablePlus 惯例）：前端在活动
	// 标签的连接/库变化时调用；隐私模式下前端传遮蔽后的名字。
	post(a, mux, "/api/session/title", 400, func(a *App, body sessionTitleRequest) (any, error) {
		return map[string]string{"title": a.SetSessionTitle(body.Conn, body.DB)}, nil
	})
	// SQLucid 修复环（Q-02）：用户改"意图说明"，模型重写等待中的 proposal。
	// 不执行新语句——重写后的 proposal 回到等待列表，接受仍走上面的 accept。
	// 手写而非 post()：refine 的模型调用需要请求上下文（用户关掉面板时中止计费）。
	mux.HandleFunc("/api/llm/proposal/refine", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var body llmRefineRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyLimit)).Decode(&body); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		proposal, err := a.refineProposal(r.Context(), body.ID, body.Feedback)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]any{"proposal": proposal})
	})
	// SQLucid 视觉对应（Q-01）：proposal 卡的分句解释——每步原文 + 引用的列名
	// 清单，前端 hover 解释步时高亮结果网格里同名的列。
	post(a, mux, "/api/llm/proposal/explain", 400, func(a *App, body llmExplainRequest) (any, error) {
		return map[string]any{"steps": splitSQLSteps(body.SQL)}, nil
	})
	// Hand-written instead of post() so the question's cancel reaches the
	// upstream model call: the generic wrapper has no request context to hand
	// down, and a cancelled question must stop paying for its answer.
	mux.HandleFunc("/api/llm/ask", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(405)
			return
		}
		var body llmAskRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, apiBodyLimit)).Decode(&body); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		text, err := a.AskLLM(r.Context(), body.Question)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]string{"answer": text})
	})
	post(a, mux, "/api/llm/history", 400, func(a *App, body connIDRequest) (any, error) {
		return map[string]any{"history": LLMHistory()}, nil
	})
	post(a, mux, "/api/llm/clear", 400, func(a *App, body connIDRequest) (any, error) {
		ClearLLMHistory()
		return map[string]bool{"cleared": true}, nil
	})
	post(a, mux, "/api/llm/config", 400, func(a *App, body llmConfigRequest) (any, error) {
		if body.Save {
			if err := SaveLLMConfig(body.Config); err != nil {
				return nil, err
			}
		}
		return map[string]any{"config": LoadLLMConfig(), "providers": LLMPresets()}, nil
	})

	// MCP over the loopback API: the same JSON-RPC handling the stdio child process
	// uses, so a running app can be inspected without a restart.
	mux.HandleFunc("/api/mcp", a.serveMCP)

	// Interactive transactions (txn.go): per-tab, so two editor tabs on one
	// connection keep separate transactions.
	post(a, mux, "/api/begin-tx", 400, func(a *App, body txRequest) (any, error) {
		// Status + structured detail in one round trip: the frontend's Begin
		// then status read used to be two awaits in one try block, and a
		// failed second left the transaction open server-side with no badge
		// (see BeginTransactionDetail).
		status, detail, err := a.BeginTransactionDetail(body.ConnID, body.TabID, body.Database, body.Isolation)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": status, "detail": detail}, nil
	})
	post(a, mux, "/api/commit-tx", 400, func(a *App, body txRequest) (any, error) {
		status, err := a.CommitTransaction(body.ConnID, body.TabID)
		return map[string]string{"status": status}, err
	})
	post(a, mux, "/api/rollback-tx", 400, func(a *App, body txRequest) (any, error) {
		status, err := a.RollbackTransaction(body.ConnID, body.TabID)
		return map[string]string{"status": status}, err
	})
	post(a, mux, "/api/tx-status", 400, func(a *App, body txRequest) (any, error) {
		// The poll the frontend already runs doubles as an opportunistic
		// sweep: a window that was asleep still converges its deadlines
		// within one poll of being overdue (the 10s ticker catches the
		// no-window case). Sweep's lock discipline makes the double arrival
		// safe — exactly one of the two sweeps acts.
		a.sweepExpiredTransactions()
		return a.TransactionStatusDetail(body.TabID), nil
	})
	// Tab close: roll back any transaction the tab still holds and drop its
	// session state — without this a server-side transaction hung until
	// disconnect, holding locks and its dedicated connection.
	post(a, mux, "/api/tx-forget", 400, func(a *App, body txRequest) (any, error) {
		a.ForgetTxSession(body.TabID)
		return map[string]string{"status": "ok"}, nil
	})
	post(a, mux, "/api/execute-in-tab", 400, func(a *App, body tabQueryRequest) (any, error) {
		return a.ExecuteQueryInTab(body.ConnID, body.TabID, body.Query, body.Database), nil
	})
	post(a, mux, "/api/execute-in-tab-confirmed", 400, func(a *App, body tabQueryRequest) (any, error) {
		return a.ExecuteQueryConfirmedInTab(body.ConnID, body.TabID, body.Query, body.Database), nil
	})
	post(a, mux, "/api/cancel-query", 400, func(a *App, body connIDRequest) (any, error) {
		return map[string]int{"cancelled": a.CancelQuery(body.ConnID, body.TabID)}, nil
	})
	post(a, mux, "/api/import", 400, func(a *App, body ImportRequest) (any, error) {
		return a.ImportFile(body)
	})
	post(a, mux, "/api/import/preview", 400, func(a *App, body ImportRequest) (any, error) {
		return a.PreviewImport(body)
	})

	// Streaming results: NDJSON, one event per line, flushed per batch so the
	// grid paints before the server finishes reading. Hand-written because the
	// generic post() helper buffers a single JSON body.
	mux.HandleFunc("/api/execute-stream", a.serveExecuteStream)
	mux.HandleFunc("/api/search-data", a.serveSearchData)
	post(a, mux, "/api/kv-value", 400, func(a *App, body kvValueRequest) (any, error) {
		return a.GetKVValue(body.ConnID, body.Database, body.Key)
	})
	// The continuation window of a large collection key (P3-3 paging): the
	// frontend echoes the `next` cursor a truncated read returned.
	post(a, mux, "/api/kv-value-page", 400, func(a *App, body kvValuePageRequest) (any, error) {
		return a.GetKVValuePage(body.ConnID, body.Database, body.Key, body.Cursor)
	})
	post(a, mux, "/api/kv-keys", 400, func(a *App, body kvKeysRequest) (any, error) {
		return a.GetKVKeyPage(body.ConnID, body.Database, body.Cursor, body.Count)
	})
	post(a, mux, "/api/kv-key-info", 400, func(a *App, body kvValueRequest) (any, error) {
		return a.GetKVKeyInfo(body.ConnID, body.Database, body.Key)
	})
	post(a, mux, "/api/kv-key-ttl", 400, func(a *App, body kvKeyTTLRequest) (any, error) {
		if err := a.SetKVKeyTTL(body.ConnID, body.Database, body.Key, body.Seconds); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/kv-key-rename", 400, func(a *App, body kvKeyRenameRequest) (any, error) {
		if err := a.RenameKVKey(body.ConnID, body.Database, body.Key, body.NewName); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/kv-key-delete", 400, func(a *App, body kvValueRequest) (any, error) {
		if err := a.DeleteKVKey(body.ConnID, body.Database, body.Key); err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/kv-element", 400, func(a *App, body kvElementRequest) (any, error) {
		err := a.SetKVElement(body.ConnID, body.Database, dbcore.RedisElement{
			Key:      body.Key,
			Identity: body.Identity,
			ID:       body.ID,
			Column:   body.Column,
			Value:    body.Value,
		})
		if err != nil {
			return nil, err
		}
		return statusOK, nil
	})
	post(a, mux, "/api/kv-row-add", 400, func(a *App, body kvRowRequest) (any, error) {
		fields := make([]dbcore.RedisField, 0, len(body.Fields))
		for _, f := range body.Fields {
			fields = append(fields, dbcore.RedisField{Name: f.Name, Value: f.Value})
		}
		id, err := a.AddKVRow(body.ConnID, body.Database, dbcore.RedisRow{
			Key:    body.Key,
			Kind:   dbcore.RedisKeyType(body.Kind),
			Member: body.Member,
			ID:     body.ID,
			Fields: fields,
		})
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": id}, nil
	})
	post(a, mux, "/api/history", 400, func(a *App, body historyRequest) (any, error) {
		return a.History(body.ConnID, body.Database, body.Table, body.Limit), nil
	})
	post(a, mux, "/api/clear-history", 400, func(a *App, body historyFilterRequest) (any, error) {
		return map[string]int{"removed": a.ClearHistory(body.ConnID, body.Database, body.Table)}, nil
	})
	post(a, mux, "/api/search-objects", 400, func(a *App, body searchRequest) (any, error) {
		return a.SearchObjects(body.Pattern, body.Limit)
	})
	post(a, mux, "/api/query-source", 400, func(a *App, body queryRequest) (any, error) {
		return a.QuerySource(body.ConnID, body.Query, body.Database), nil
	})
	post(a, mux, "/api/sql-name", 400, func(a *App, body sqlNameRequest) (any, error) {
		name, err := a.SqlName(body.ConnID, body.Database, body.Schema, body.Table, body.Scope)
		if err != nil {
			return nil, err
		}
		return map[string]string{"name": name}, nil
	})
	post(a, mux, "/api/create-table-template", 400, func(a *App, body createTableTemplateRequest) (any, error) {
		template, err := a.GetCreateTableTemplate(body.DBType, body.Schema)
		if err != nil {
			return nil, err
		}
		return map[string]string{"template": template}, nil
	})
	post(a, mux, "/api/build-changes", 400, func(a *App, set ChangeSet) (any, error) {
		statements, err := a.PreviewChanges(set)
		if err != nil {
			return nil, err
		}
		return map[string][]string{"statements": statements}, nil
	})
	post(a, mux, "/api/apply-changes", 400, func(a *App, set ChangeSet) (any, error) {
		applied, err := a.ApplyChanges(set)
		if err != nil {
			return nil, err
		}
		return map[string]int64{"appliedRows": applied}, nil
	})
	a.registerExtensionRoutes(mux)

	return mux
}

func (a *App) startHTTPServerOnListener(listener net.Listener) {
	srv := &http.Server{
		Handler:      concurrencyGate(a, corsMiddleware(authMiddleware(a.apiToken, a.routes()))),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // streaming endpoints hold the connection for the whole stream
		IdleTimeout:  120 * time.Second,
	}
	a.httpSrv = srv
	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server error: %v", err)
		}
	}()
}

// closeHTTPServer stops the API server: it stops accepting requests and closes
// the listener so the port is released before the process exits. It is part of
// Shutdown — a server left running keeps a bound socket and a live request
// handler alive after the connections are gone (TP-08).
func (a *App) closeHTTPServer() {
	a.httpSrvMu.Lock()
	srv := a.httpSrv
	a.httpSrv = nil
	a.httpSrvMu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("HTTP server shutdown: %v", err)
	}
}

// httpMaxConcurrentRequests bounds the number of in-flight HTTP requests.
// Without it, a burst of UI requests (many tabs, quick-open keystrokes, cancel
// spam) maps 1:1 to DB goroutines and pool checkouts, which can exhaust the
// server's connection limit.
const httpMaxConcurrentRequests = 32

// httpShutdownTimeout bounds how long Shutdown waits for in-flight requests to
// drain before closing the listener. Streaming endpoints hold a connection for
// the whole stream, so the wait is short: past it the socket is closed and the
// stream fails rather than delaying the exit.
const httpShutdownTimeout = 3 * time.Second

// concurrencyGate wraps the handler chain with a semaphore that admits at most
// httpMaxConcurrentRequests requests at once. Requests beyond the limit wait
// for a slot; if none arrives within 30s, the request is rejected.
//
// newAppWithPaths creates the gate at startup, so the normal path never enters
// the fallback below; a literal-built App (test helpers) may skip it, and the
// fallback keeps those usable. The gate lives on the App so every server this
// process builds shares one admission budget.
func concurrencyGate(a *App, next http.Handler) http.Handler {
	// The gate is normally built by newAppWithPaths; a literal-built App (test
	// helpers) may have skipped it. sync.Once makes the fallback single-flight:
	// two servers built concurrently used to install two different channels and
	// each admitted its own 32 requests (NF-3).
	a.httpGateOnce.Do(func() {
		if a.httpGate == nil {
			a.httpGate = make(chan struct{}, httpMaxConcurrentRequests)
		}
	})
	gate := a.httpGate
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
			next.ServeHTTP(w, r)
		case <-time.After(30 * time.Second):
			writeError(w, http.StatusServiceUnavailable, "server busy: too many concurrent requests")
		}
	})
}

// apiTokenHeader carries the per-process token from the webview to the API.
const apiTokenHeader = "X-API-Token"

// authMiddleware refuses any API call that does not present this process's
// token. The server binds 127.0.0.1:0, so the port is unpredictable — but any
// page the user happens to run on another localhost port could still POST to
// /api/execute, and CORS alone only keeps the *response* away from it. corsMiddleware
// stays outside, so the browser's OPTIONS preflight (which cannot carry the
// header) is still answered.
func authMiddleware(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(apiTokenHeader)), []byte(token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type injectHandler struct {
	inner  http.Handler
	inject string
}

func (h *injectHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		h.inner.ServeHTTP(w, r)
		return
	}
	rec := &responseRecorder{ResponseWriter: w, statusCode: 200}
	h.inner.ServeHTTP(rec, r)
	if rec.statusCode != 200 {
		w.WriteHeader(rec.statusCode)
		rec.body.WriteTo(w)
		return
	}
	body := bytes.Replace(rec.body.Bytes(), []byte("<head>"), []byte("<head>"+h.inject), 1)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

type responseRecorder struct {
	http.ResponseWriter
	statusCode int
	body       bytes.Buffer
}

func (r *responseRecorder) WriteHeader(code int) {
	r.statusCode = code
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	return r.body.Write(b)
}

// localOriginRe matches the origins the frontend legitimately loads from:
// the packaged webview (same server, same origin — which needs no CORS header
// at all) and the vite dev server. Every other web origin is refused the CORS
// grant, so a page the user browses cannot read responses from this API — with
// the old `*` it could have run SQL against saved connections. Note that any
// localhost port still matches here, which is deliberate: authMiddleware's
// per-process token is what actually gates those origins.
var localOriginRe = regexp.MustCompile(`(?i)^https?://(127\.0\.0\.1|localhost|\[::1\])(:\d+)?$`)

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); localOriginRe.MatchString(origin) {
			// Echo the specific origin, never `*`: a wildcard grant would
			// re-open the API to every web page.
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			// X-API-Token is not CORS-safelisted, so the browser preflights it;
			// without it here the first authenticated call would fail.
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-API-Token")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
