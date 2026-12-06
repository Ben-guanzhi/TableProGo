package main

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Policy extensions end to end, through the host's real call sites: what the
// administrator tightened is what the host enforces, a token's level holds on
// an actual MCP request, and disabling the extension lifts the rule at once.

const (
	adminPolicyID = "com.bengz.ext.admin-policy"
	mcpAccessID   = "com.bengz.ext.mcp-access"
)

// withAdminFile writes an administrator settings file and points the policy at it.
func withAdminFile(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "admin.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TABLEPRO_ADMIN_CONFIG", path)
}

func TestAdminPolicyTightensTheSettingsInForce(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	app.settings.IdleLockMinutes = 30
	withAdminFile(t, `{"minSafeMode": "blockNoWhere", "minIdleLockMinutes": 60, "lockOnHide": true}`)
	registerBuiltins(t, app)

	s := app.GetSettings()
	if s.SafeMode != "blockNoWhere" {
		t.Errorf("safe mode in force = %q, want the administrator's floor", s.SafeMode)
	}
	if s.IdleLockMinutes != 60 || !s.LockOnHide {
		t.Errorf("idle lock = %d, lock on hide = %v; want 60 and true", s.IdleLockMinutes, s.LockOnHide)
	}
	// The user's own choice is still what is stored.
	if app.settings.SafeMode != "off" || app.settings.IdleLockMinutes != 30 || app.settings.LockOnHide {
		t.Errorf("the stored settings were overwritten: %+v", app.settings)
	}
	// The floor is enforced on a real write: an UPDATE without WHERE is blocked.
	if r := app.ExecuteQuery("c1", "UPDATE t SET name = 'x'", ""); r.Error == "" {
		t.Error("an unbounded UPDATE ran although the administrator set blockNoWhere")
	}

	if st := app.GetPolicyStatus(); !st.AdminPolicy || len(st.Locked) != 3 {
		t.Errorf("policy status = %+v, want three locked settings", st)
	}

	// Disabling the extension lifts the floor immediately.
	if err := app.DisableExtension(adminPolicyID); err != nil {
		t.Fatal(err)
	}
	if s := app.GetSettings(); s.SafeMode != "off" || s.IdleLockMinutes != 30 {
		t.Errorf("after disable = %+v, want the user's own values", s)
	}
}

func TestAdminPolicyDeniesAIFeatures(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, "off")
	withAdminFile(t, `{"disableAI": true}`)
	registerBuiltins(t, app)
	if _, err := app.AskLLM(t.Context(), "what tables are there?"); err == nil || !strings.Contains(err.Error(), "管理员") {
		t.Errorf("AskLLM = %v, want the administrator's denial", err)
	}
}

// mcpCall sends one JSON-RPC tools/call through the HTTP handler, with the
// optional token header, and returns the result text.
func gatedMCP(t *testing.T, app *App, token, tool, sql string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": map[string]any{"connection": "c1", "sql": sql}},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(string(body)))
	if token != "" {
		req.Header.Set(mcpTokenHeader, token)
	}
	rec := httptest.NewRecorder()
	app.serveMCP(rec, req)
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response %q: %v", rec.Body.String(), err)
	}
	if len(resp.Result.Content) == 0 {
		t.Fatalf("no content in %q", rec.Body.String())
	}
	if !resp.Result.IsError {
		return ""
	}
	return resp.Result.Content[0].Text
}

func newMCPApp(t *testing.T) *App {
	t.Helper()
	app, _ := newTestAppWithSQLite(t, "off")
	registerBuiltins(t, app)
	// The server is rebuilt when the write setting changes, so the setting is
	// set before the handshake.
	app.settings.MCPAllowWrites = true
	app.mcpConfirmer = func(_, _ string) bool { return true }
	init, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "initialize", "params": map[string]any{}})
	app.mcpHTTPServerFor().Handle(init)
	return app
}

func issueToken(t *testing.T, app *App, name, level string) string {
	t.Helper()
	chunk, err := app.RunExtensionAction(t.Context(), "mcp-access", "issue", map[string]any{"name": name, "level": level})
	if err != nil {
		t.Fatal(err)
	}
	return chunk.Rows[0][3].(string)
}

func TestMCPTokenLevelsHoldOnRealRequests(t *testing.T) {
	app := newMCPApp(t)
	ro := issueToken(t, app, "viewer", "readonly")
	rw := issueToken(t, app, "editor", "readwrite")
	full := issueToken(t, app, "admin", "full")

	// Without a token the host's own rules apply: the confirmer said yes.
	if msg := gatedMCP(t, app, "", "execute", "UPDATE t SET name = 'a' WHERE id = 1"); msg != "" {
		t.Fatalf("ungated execute was refused: %s", msg)
	}
	if msg := gatedMCP(t, app, ro, "execute", "UPDATE t SET name = 'a' WHERE id = 1"); !strings.Contains(msg, "写入需要") {
		t.Errorf("readonly token execute = %q, want the level's refusal", msg)
	}
	if msg := gatedMCP(t, app, rw, "execute", "DROP TABLE t"); !strings.Contains(msg, "结构变更") {
		t.Errorf("readwrite token DROP = %q, want a refusal: the table would be gone", msg)
	}
	if msg := gatedMCP(t, app, full, "execute", "ALTER TABLE t ADD note TEXT"); msg != "" {
		t.Errorf("full token ALTER = %q, want it to run", msg)
	}
	if msg := gatedMCP(t, app, "forged-token", "list_connections", ""); !strings.Contains(msg, "无效") {
		t.Errorf("an unknown token = %q, want a refusal", msg)
	}

	// Every gated call left a line in the audit log.
	chunk, err := app.RunExtensionAction(t.Context(), "mcp-access", "audit", map[string]any{"limit": 100})
	if err != nil {
		t.Fatal(err)
	}
	// The ungated call is not audited: with no token presented the extension
	// has no opinion, so it has nothing to record.
	if len(chunk.Rows) != 4 {
		t.Errorf("%d audit rows, want 4 (one per call that presented a token)", len(chunk.Rows))
	}

	// Revoking ends the token's access on the next request.
	tokens, _ := app.RunExtensionAction(t.Context(), "mcp-access", "tokens", nil)
	var id string
	for _, row := range tokens.Rows {
		if row[1] == "viewer" {
			id = row[0].(string)
		}
	}
	if _, err := app.RunExtensionAction(t.Context(), "mcp-access", "revoke", map[string]any{"id": id}); err != nil {
		t.Fatal(err)
	}
	if msg := gatedMCP(t, app, ro, "execute", "UPDATE t SET name = 'a' WHERE id = 1"); !strings.Contains(msg, "无效") {
		t.Errorf("a revoked token = %q, want a refusal", msg)
	}
}

func TestAdminPolicyCanSwitchMCPOff(t *testing.T) {
	app := newMCPApp(t)
	if msg := gatedMCP(t, app, "", "execute", "UPDATE t SET name = 'a' WHERE id = 1"); msg != "" {
		t.Fatalf("setup: execute refused: %s", msg)
	}
	withAdminFile(t, `{"disableMCP": true}`)
	if err := app.DisableExtension(adminPolicyID); err != nil {
		t.Fatal(err)
	}
	if err := app.EnableExtension(adminPolicyID); err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_connections","arguments":{}}}`
	rec := httptest.NewRecorder()
	app.serveMCP(rec, httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("MCP answered %d with the administrator's switch off, want 403", rec.Code)
	}
}

func TestTheApplicationLogReachesTheRedactingLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TABLEPRO_HOME", home)
	app := &App{connections: map[string]*Connection{}}
	registerBuiltins(t, app)
	log.Printf("connect postgres://app:s3cret@db/prod failed")

	data, err := os.ReadFile(filepath.Join(os.Getenv("TABLEPRO_HOME"), "extensions", "com.bengz.ext.redact-log", "app.log"))
	if err != nil {
		t.Fatalf("no log file: %v", err)
	}
	if strings.Contains(string(data), "s3cret") || !strings.Contains(string(data), "[redacted]") {
		t.Errorf("the log file holds the credential: %q", data)
	}
}
