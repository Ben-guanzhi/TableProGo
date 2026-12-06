package main

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/builtin"
)

// Built-in extensions (ADR-001 / P2). Two things are checked here: the
// dependency boundary of the host, and that switching an extension off takes
// its feature away without taking anything else with it.

const extensionsModule = "github.com/Ben-guanzhi/TableProGo/extensions"

// registerBuiltins wires the built-in extensions into an App built by a test
// literal (which, like an App with nothing registered, has no extensions).
func registerBuiltins(t *testing.T, app *App) {
	t.Helper()
	reg, err := builtin.NewRegistry(context.Background(), &extension.MemoryStore{}, extensionHost{app: app}, nil, app.adaptBuiltin)
	if err != nil {
		t.Fatalf("register builtins: %v", err)
	}
	app.setExtensions(&extensionRuntime{manager: reg.Manager(), points: reg.Points()})
	// The policy checkers and the log fan-out are wired in the same step in
	// the real startup (registerBuiltins).
	app.registerPolicyCheckers()
}

// Only the composition root may import an extension package (ADR-001 R8).
func TestOnlyCompositionRootImportsExtensions(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "extensions_register.go" {
			continue
		}
		pf, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range pf.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == extensionsModule || strings.HasPrefix(p, extensionsModule+"/") {
				// hostapi is the capability interface, not an extension; the host
				// adapter in the composition root is its only implementation.
				t.Errorf("%s imports %s: the host must reach extensions through App.feature", f, p)
			}
		}
	}
}

// internal/ packages must not depend on the extensions module either.
func TestInternalPackagesDoNotImportExtensions(t *testing.T) {
	err := filepath.Walk("internal", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		pf, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range pf.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == extensionsModule || strings.HasPrefix(p, extensionsModule+"/") {
				t.Errorf("%s imports %s", filepath.ToSlash(path), p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// With no extension registered every feature route answers errExtensionDisabled
// — and nothing else in the App breaks.
func TestFeaturesAnswerDisabledWhenNothingIsRegistered(t *testing.T) {
	app := &App{}
	_, err := app.GetCreateTableTemplate("sqlite", "")
	if !errors.Is(err, errExtensionDisabled) {
		t.Errorf("ddl template: got %v, want errExtensionDisabled", err)
	}
	if _, err := app.GetTriggerDefinition("c1", "", "", "t"); !errors.Is(err, errExtensionDisabled) {
		t.Errorf("trigger definition: got %v, want errExtensionDisabled", err)
	}
	if _, err := app.InsertScript("c1", "", "", "t", []string{"a"}, [][]interface{}{{1}}); !errors.Is(err, errExtensionDisabled) {
		t.Errorf("insert script: got %v, want errExtensionDisabled", err)
	}
	if _, _, err := app.feature(entrySQLFormat); !errors.Is(err, errExtensionDisabled) {
		t.Errorf("sql format: got %v, want errExtensionDisabled", err)
	}
}

// Each built-in extension, switched off on its own, removes exactly its own
// entrypoint: the others stay attached, and the feature behind it answers
// errExtensionDisabled.
func TestEachBuiltinCanBeDisabledOnItsOwn(t *testing.T) {
	for _, def := range builtin.All {
		app := &App{}
		disabled := map[string]bool{def.ID: true}
		reg, err := builtin.NewRegistry(context.Background(), &extension.MemoryStore{}, extensionHost{app: app}, disabled, app.adaptBuiltin)
		if err != nil {
			t.Fatalf("%s: %v", def.ID, err)
		}
		for _, other := range builtin.All {
			_, attached := reg.Points().Entry(other.EntrypointID)
			if want := other.ID != def.ID; attached != want {
				t.Errorf("%s disabled: entrypoint %s attached = %v, want %v", def.ID, other.EntrypointID, attached, want)
			}
		}
		if err := reg.Manager().Enable(context.Background(), def.ID); err != nil {
			t.Fatalf("%s: re-enable: %v", def.ID, err)
		}
		if _, attached := reg.Points().Entry(def.EntrypointID); !attached {
			t.Errorf("%s: entrypoint not attached after re-enable", def.ID)
		}
	}
}

// Disabling at runtime takes the entrypoint away and enabling puts it back.
func TestDisableAndEnableAtRuntime(t *testing.T) {
	app := &App{}
	registerBuiltins(t, app)
	ctx := context.Background()
	if err := app.ext.manager.Disable(ctx, "com.bengz.ext.export"); err != nil {
		t.Fatal(err)
	}
	if err := app.WorkbookTo(io.Discard, nil, nil); !errors.Is(err, errExtensionDisabled) {
		t.Fatalf("export after disable: got %v, want errExtensionDisabled", err)
	}
	if err := app.ext.manager.Enable(ctx, "com.bengz.ext.export"); err != nil {
		t.Fatal(err)
	}
	if err := app.WorkbookTo(io.Discard, nil, nil); err == nil || errors.Is(err, errExtensionDisabled) {
		t.Fatalf("export after re-enable: got %v, want a normal refusal", err)
	}
}

// Uninstalling a built-in leaves no entrypoint and no permission behind.
func TestUninstallBuiltinLeavesNoResidue(t *testing.T) {
	app := &App{}
	registerBuiltins(t, app)
	ctx := context.Background()
	const id = "com.bengz.ext.triggers"
	if _, err := app.ext.manager.Uninstall(ctx, id, false); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if n := app.ext.points.Detach(id); n != 0 {
		t.Errorf("%d entrypoints left after uninstall", n)
	}
	if err := app.ext.manager.Permission(id, "net:db"); !errors.Is(err, extension.ErrNotPermitted) {
		t.Errorf("permission after uninstall: got %v, want ErrNotPermitted", err)
	}
}

// The environment override is read at registration: "all" disables every
// built-in, a list disables the named ones.
func TestDisabledExtensionsEnv(t *testing.T) {
	t.Setenv(disabledExtensionsEnv, "all")
	all, ok := disabledBuiltinsFromEnv()
	if !ok || len(all) != len(builtin.All) {
		t.Fatalf("all = %v, %v", all, ok)
	}
	t.Setenv(disabledExtensionsEnv, "com.bengz.ext.export, com.bengz.ext.triggers")
	some, _ := disabledBuiltinsFromEnv()
	if len(some) != 2 || !some["com.bengz.ext.triggers"] {
		t.Fatalf("list form = %v", some)
	}
	t.Setenv(disabledExtensionsEnv, "")
	if none, ok := disabledBuiltinsFromEnv(); ok || len(none) != 0 {
		t.Fatalf("empty = %v, %v", none, ok)
	}
}

// The management API lists what is registered and drives the lifecycle: what
// the HTTP routes return must match the state the runtime is in.
func TestExtensionManagementAPI(t *testing.T) {
	app := &App{}
	registerBuiltins(t, app)

	before := app.ListExtensions()
	if len(before) != len(builtin.All) {
		t.Fatalf("listed %d extensions, want %d", len(before), len(builtin.All))
	}
	var export ExtensionInfo
	for _, e := range before {
		if e.ID == "com.bengz.ext.export" {
			export = e
		}
	}
	if export.State != "enabled" || export.Name != "Export" || len(export.Entrypoints) != 1 || export.Entrypoints[0] != "exporter" {
		t.Fatalf("export listed as %+v", export)
	}
	if len(export.Permissions) != 1 || export.Permissions[0] != "net:db" {
		t.Errorf("permissions shown = %v, want [net:db]", export.Permissions)
	}

	if err := app.DisableExtension("com.bengz.ext.export"); err != nil {
		t.Fatal(err)
	}
	if err := app.DisableExtension("com.bengz.ext.export"); !errors.Is(err, extension.ErrInvalidTransition) {
		t.Fatalf("double disable: got %v, want ErrInvalidTransition", err)
	}
	if err := app.EnableExtension("com.bengz.ext.export"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.UninstallExtension("com.bengz.ext.export"); err != nil {
		t.Fatal(err)
	}
	for _, e := range app.ListExtensions() {
		if e.ID == "com.bengz.ext.export" {
			t.Fatalf("uninstalled extension is still listed: %+v", e)
		}
	}
	if err := app.EnableExtension("com.bengz.ext.export"); !errors.Is(err, extension.ErrNotFound) {
		t.Fatalf("enable after uninstall: got %v, want ErrNotFound", err)
	}
}

// The same operations over HTTP.
func TestExtensionManagementRoutes(t *testing.T) {
	app := &App{}
	registerBuiltins(t, app)
	mux := app.routes()
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/extensions", nil))
	var listed []ExtensionInfo
	if err := json.NewDecoder(w.Body).Decode(&listed); err != nil || w.Code != 200 {
		t.Fatalf("GET /api/extensions = %d, %v", w.Code, err)
	}
	if len(listed) != len(builtin.All) {
		t.Fatalf("route listed %d extensions, want %d", len(listed), len(builtin.All))
	}

	if w := post("/api/extensions/disable", `{"id":"com.bengz.ext.export"}`); w.Code != 200 {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
	if w := post("/api/extensions/disable", `{"id":"com.bengz.ext.export"}`); w.Code != 409 {
		t.Fatalf("double disable = %d %s, want 409", w.Code, w.Body)
	}
	if w := post("/api/extensions/enable", `{"id":"com.bengz.ext.export"}`); w.Code != 200 {
		t.Fatalf("enable = %d %s", w.Code, w.Body)
	}
	// Lifecycle errors share one status: the state the client assumed no longer holds.
	if w := post("/api/extensions/enable", `{"id":"com.bengz.ext.nope"}`); w.Code != 409 {
		t.Fatalf("enable unknown = %d %s, want 409", w.Code, w.Body)
	}
	if w := post("/api/extensions/uninstall", `{"id":"com.bengz.ext.export"}`); w.Code != 200 {
		t.Fatalf("uninstall = %d %s", w.Code, w.Body)
	}
}

// End to end over HTTP, the way the management screen works: an operation on
// /api/extensions must show in the list and decide whether the feature's own
// route answers — and nothing else may change.
func TestExtensionManagementEndToEnd(t *testing.T) {
	app, _ := newTestAppWithSQLite(t, safeModeOff)
	registerBuiltins(t, app)
	seedParts(t, app.connections["c1"])
	for _, q := range []string{
		"CREATE TABLE parts_log_table (id integer)",
		"CREATE TRIGGER parts_log AFTER INSERT ON parts BEGIN INSERT INTO parts_log_table (id) VALUES (1); END",
	} {
		if r := app.ExecuteQuery("c1", q, ""); r.Error != "" {
			t.Fatalf("setup %q: %s", q, r.Error)
		}
	}
	mux := app.routes()
	call := func(method, path, body string) (int, string) {
		var req *http.Request
		if method == http.MethodGet {
			req = httptest.NewRequest(method, path, nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	stateOf := func(id string) string {
		code, body := call(http.MethodGet, "/api/extensions", "")
		var listed []ExtensionInfo
		if code != 200 || json.Unmarshal([]byte(body), &listed) != nil {
			t.Fatalf("list = %d %s", code, body)
		}
		for _, e := range listed {
			if e.ID == id {
				return e.State
			}
		}
		return "absent"
	}
	definition := func() (int, string) {
		return call(http.MethodPost, "/api/trigger-definition", `{"connId":"c1","database":"","schema":"","table":"parts_log"}`)
	}

	const triggers = "com.bengz.ext.triggers"
	if got := stateOf(triggers); got != "enabled" {
		t.Fatalf("initial state = %q, want enabled", got)
	}
	if code, body := definition(); code != 200 || !strings.Contains(body, "AFTER INSERT") {
		t.Fatalf("trigger definition before disable = %d %s", code, body)
	}

	if code, body := call(http.MethodPost, "/api/extensions/disable", `{"id":"`+triggers+`"}`); code != 200 {
		t.Fatalf("disable = %d %s", code, body)
	}
	if got := stateOf(triggers); got != "disabled" {
		t.Fatalf("state after disable = %q, want disabled", got)
	}
	if code, body := definition(); code != 400 || !strings.Contains(body, "内置扩展已禁用") {
		t.Fatalf("trigger definition after disable = %d %s, want a disabled answer", code, body)
	}
	// The structure page itself stays up, with an empty trigger list.
	if code, body := call(http.MethodPost, "/api/structure", `{"connId":"c1","database":"","schema":"","table":"parts"}`); code != 200 {
		t.Fatalf("structure after disable = %d %s", code, body)
	}
	// Disabling twice is refused by the state machine.
	if code, _ := call(http.MethodPost, "/api/extensions/disable", `{"id":"`+triggers+`"}`); code != 409 {
		t.Fatalf("double disable = %d, want 409", code)
	}

	if code, body := call(http.MethodPost, "/api/extensions/enable", `{"id":"`+triggers+`"}`); code != 200 {
		t.Fatalf("enable = %d %s", code, body)
	}
	if code, body := definition(); code != 200 || !strings.Contains(body, "AFTER INSERT") {
		t.Fatalf("trigger definition after re-enable = %d %s", code, body)
	}

	if code, body := call(http.MethodPost, "/api/extensions/uninstall", `{"id":"`+triggers+`"}`); code != 200 {
		t.Fatalf("uninstall = %d %s", code, body)
	}
	if got := stateOf(triggers); got != "absent" {
		t.Fatalf("state after uninstall = %q, want absent", got)
	}
	if code, _ := definition(); code != 400 {
		t.Fatalf("trigger definition after uninstall = %d, want 400", code)
	}
	if code, _ := call(http.MethodPost, "/api/extensions/enable", `{"id":"`+triggers+`"}`); code != 409 {
		t.Fatalf("enable after uninstall = %d, want 409", code)
	}
	// The other extensions were never touched.
	if got := stateOf("com.bengz.ext.export"); got != "enabled" {
		t.Fatalf("export state = %q, want untouched (enabled)", got)
	}
}
