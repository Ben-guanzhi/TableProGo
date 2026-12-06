package triggers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	dbcoresqlite "github.com/Ben-guanzhi/dbcore/sqlite"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// host is a hostapi.Host over one in-memory SQLite driver.
type host struct {
	hostapi.Unimplemented
	drv   hostapi.Driver
	kind  string
	logs  []string
	begin int
}

var _ hostapi.Host = (*host)(nil)

func (h *host) Connection(string) (hostapi.Connection, error) {
	return hostapi.Connection{ID: "c1", Name: "one", Type: h.kindOf()}, nil
}
func (h *host) LiveConnection(id string) (hostapi.Connection, error) { return h.Connection(id) }
func (h *host) Driver(string, string) (hostapi.Driver, error)        { return h.drv, nil }
func (h *host) Session(context.Context, string, string, hostapi.Recipe) (hostapi.ResultSet, error) {
	return hostapi.ResultSet{}, errors.New("no session")
}
func (h *host) BeginRun(string) (context.Context, func()) {
	h.begin++
	return context.Background(), func() {}
}
func (h *host) Columns(string, string, string, string) ([]hostapi.Column, error) {
	return nil, errors.New("no catalog")
}
func (h *host) IsMySQLLike(string) bool                       { return false }
func (h *host) GuardWrite(string) (bool, string)              { return false, "" }
func (h *host) ExportMaxRows() int                            { return 0 }
func (h *host) RecordStatement(string, string, string, int64) {}
func (h *host) Retain(any, int64) func()                      { return func() {} }
func (h *host) Logf(format string, args ...any) {
	h.logs = append(h.logs, fmt.Sprintf(format, args...))
}
func (h *host) kindOf() string {
	if h.kind == "" {
		return "sqlite"
	}
	return h.kind
}

func newHost(t *testing.T) *host {
	t.Helper()
	drv, err := dbcoresqlite.Open(":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = drv.Close() })
	return &host{drv: drv}
}

func TestTableTriggersAndDefinition(t *testing.T) {
	h := newHost(t)
	for _, q := range []string{
		"CREATE TABLE parts (id INTEGER PRIMARY KEY)",
		"CREATE TABLE log (id INTEGER)",
		"CREATE TRIGGER parts_log AFTER INSERT ON parts BEGIN INSERT INTO log (id) VALUES (1); END",
	} {
		if _, err := h.drv.Execute(context.Background(), q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	r := New(h)

	list := r.TableTriggers("c1", "", "", "parts")
	if len(list) != 1 || list[0].Name != "parts_log" || list[0].Enabled != "enabled" {
		t.Fatalf("triggers = %+v, want parts_log", list)
	}
	// A table without triggers is an empty list, not an error.
	if got := r.TableTriggers("c1", "", "", "log"); len(got) != 0 {
		t.Fatalf("triggers of log = %+v, want none", got)
	}
	def, err := r.Definition("c1", "", "", "parts_log")
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	if !strings.Contains(def, "AFTER INSERT") || !strings.Contains(def, "parts_log") {
		t.Fatalf("definition = %q", def)
	}
	if h.begin == 0 {
		t.Error("no run was registered with the host: the reads could not be cancelled")
	}
}

func TestDefinitionOfMissingTriggerIsAnError(t *testing.T) {
	r := New(newHost(t))
	if _, err := r.Definition("c1", "", "", "nope"); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("got %v, want a not-found error", err)
	}
}

// Redis has no triggers; the refusal is explicit rather than a failed query.
func TestRedisIsRefusedBeforeAnyQuery(t *testing.T) {
	h := newHost(t)
	h.kind = "redis"
	if _, err := New(h).Definition("c1", "", "", "t"); err == nil || !strings.Contains(err.Error(), "Redis") {
		t.Fatalf("got %v, want a Redis refusal", err)
	}
	if h.begin != 0 {
		t.Errorf("a statement was run against Redis (%d runs)", h.begin)
	}
}

// A failing read never reaches the caller of the list: it is logged and the
// list is empty, so the structure page stays up.
func TestFailedListReadIsLoggedNotReturned(t *testing.T) {
	h := newHost(t)
	// Unknown engine: the kernel has no trigger query for it.
	h.kind = "not-an-engine"
	if got := New(h).TableTriggers("c1", "", "", "parts"); len(got) != 0 {
		t.Fatalf("triggers = %+v, want an empty list", got)
	}
	if len(h.logs) == 0 {
		t.Error("the failed read was not logged")
	}
}
