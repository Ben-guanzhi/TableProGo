package schemacompare

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	dbcoresqlite "github.com/Ben-guanzhi/dbcore/sqlite"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fakeHost is a hostapi.Host over open in-memory SQLite drivers, one per
// connection. It records what the extension asks for.
type fakeHost struct {
	hostapi.Unimplemented
	drivers map[string]hostapi.Driver
	types   map[string]string // connection id -> engine type (default sqlite)

	mu        sync.Mutex
	retained  int
	untracked int
	recorded  []string
	guard     func(sql string) (bool, string)
}

var _ hostapi.Host = (*fakeHost)(nil)

func (h *fakeHost) conn(connID string) (hostapi.Connection, error) {
	if _, ok := h.drivers[connID]; !ok {
		return hostapi.Connection{}, errors.New("not connected: " + connID)
	}
	kind := h.types[connID]
	if kind == "" {
		kind = "sqlite"
	}
	return hostapi.Connection{ID: connID, Name: connID, Type: kind}, nil
}

func (h *fakeHost) Connection(connID string) (hostapi.Connection, error) { return h.conn(connID) }
func (h *fakeHost) LiveConnection(connID string) (hostapi.Connection, error) {
	return h.conn(connID)
}
func (h *fakeHost) Driver(connID, _ string) (hostapi.Driver, error) {
	drv, ok := h.drivers[connID]
	if !ok {
		return nil, errors.New("not connected: " + connID)
	}
	return drv, nil
}
func (h *fakeHost) Session(context.Context, string, string, hostapi.Recipe) (hostapi.ResultSet, error) {
	return hostapi.ResultSet{}, errors.New("fake host: no session")
}
func (h *fakeHost) BeginRun(string) (context.Context, func()) {
	return context.Background(), func() {}
}
func (h *fakeHost) Columns(_, _, _, _ string) ([]hostapi.Column, error) {
	return nil, errors.New("fake host: no catalog")
}
func (h *fakeHost) IsMySQLLike(string) bool { return false }
func (h *fakeHost) GuardWrite(sql string) (bool, string) {
	if h.guard != nil {
		return h.guard(sql)
	}
	return false, ""
}
func (h *fakeHost) ExportMaxRows() int { return 0 }
func (h *fakeHost) RecordStatement(_, _, sql string, _ int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recorded = append(h.recorded, sql)
}
func (h *fakeHost) Retain(_ any, _ int64) func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.retained++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.untracked++
	}
}
func (h *fakeHost) Logf(string, ...any) {}

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	h := &fakeHost{drivers: map[string]hostapi.Driver{}, types: map[string]string{}}
	for _, id := range []string{"src", "dst"} {
		drv, err := dbcoresqlite.Open(":memory:")
		if err != nil {
			t.Fatalf("open %s: %v", id, err)
		}
		t.Cleanup(func() { _ = drv.Close() })
		h.drivers[id] = drv
	}
	exec(t, h, "src", "CREATE TABLE book (id INTEGER PRIMARY KEY, title TEXT)",
		"CREATE INDEX idx_book_title ON book (title)")
	exec(t, h, "dst", "CREATE TABLE book (id INTEGER PRIMARY KEY)")
	return h
}

func exec(t *testing.T, h *fakeHost, connID string, statements ...string) {
	t.Helper()
	for _, q := range statements {
		if _, err := h.drivers[connID].Execute(context.Background(), q); err != nil {
			t.Fatalf("%s %q: %v", connID, q, err)
		}
	}
}

func count(t *testing.T, h *fakeHost, connID, table string) int {
	t.Helper()
	res, err := h.drivers[connID].Execute(context.Background(), "SELECT COUNT(*) FROM "+table)
	if err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return int(res.Rows[0][0].I)
}

// Compare finds what the target lacks; apply, once confirmed, puts it there.
func TestCompareThenApplyCreatesTheMissingIndex(t *testing.T) {
	h := newFakeHost(t)
	c := New(h)
	ctx := context.Background()

	result, err := c.Compare(ctx, CompareTarget{ConnID: "src"}, CompareTarget{ConnID: "dst"}, CompareOptions{})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if result.PlanID == "" || len(result.Statements) == 0 {
		t.Fatalf("empty plan: %+v", result)
	}
	if result.SourceLabel != "src" || result.TargetLabel != "dst" {
		t.Errorf("labels = %q / %q", result.SourceLabel, result.TargetLabel)
	}

	var ids []string
	for _, e := range result.Entries {
		if e.Selected { // additive changes start ticked
			ids = append(ids, e.ID)
		}
	}
	if _, err := c.Apply(ctx, ApplySyncRequest{PlanID: result.PlanID, EntryIDs: ids}); err == nil ||
		!strings.Contains(err.Error(), "确认") {
		t.Fatalf("apply without confirmation: got %v, want a refusal", err)
	}

	applied, err := c.Apply(ctx, ApplySyncRequest{PlanID: result.PlanID, EntryIDs: ids, Confirm: true})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if applied.Total == 0 || applied.Applied != applied.Total || len(applied.Failures) != 0 {
		t.Fatalf("applied = %+v", applied)
	}
	if got := count(t, h, "dst", "sqlite_master WHERE type = 'index' AND name = 'idx_book_title'"); got != 1 {
		t.Errorf("index missing from the target after apply (rows = %d)", got)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.recorded) != 1 {
		t.Errorf("history entries = %d, want 1", len(h.recorded))
	}
}

// A stale plan id finds nothing and nothing runs.
func TestApplyRefusesUnknownPlan(t *testing.T) {
	h := newFakeHost(t)
	if _, err := New(h).Apply(context.Background(), ApplySyncRequest{PlanID: "plan-999", Confirm: true}); err == nil {
		t.Fatal("an unknown plan id was accepted")
	}
}

// Safe Mode is the host's say: a blocked statement stops the sync before it
// reaches the engine and names the host's reason.
func TestApplyStopsWhenTheHostBlocksAWrite(t *testing.T) {
	h := newFakeHost(t)
	h.guard = func(string) (bool, string) { return true, "Safe Mode: blockNoWhere" }
	c := New(h)
	ctx := context.Background()
	result, err := c.Compare(ctx, CompareTarget{ConnID: "src"}, CompareTarget{ConnID: "dst"}, CompareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range result.Entries {
		ids = append(ids, e.ID)
	}
	applied, err := c.Apply(ctx, ApplySyncRequest{PlanID: result.PlanID, EntryIDs: ids, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if applied.Applied != 0 || len(applied.Failures) == 0 || applied.Failures[0].Error != "Safe Mode: blockNoWhere" {
		t.Fatalf("applied = %+v, want nothing run and the host's reason", applied)
	}
	if got := count(t, h, "dst", "sqlite_master WHERE type = 'index' AND name = 'idx_book_title'"); got != 0 {
		t.Errorf("a blocked sync still created the index (rows = %d)", got)
	}
}

// A blank host reason falls back to the Safe Mode wording.
func TestGuardReasonFallback(t *testing.T) {
	h := newFakeHost(t)
	h.guard = func(string) (bool, string) { return true, "" }
	c := New(h)
	ctx := context.Background()
	result, err := c.Compare(ctx, CompareTarget{ConnID: "src"}, CompareTarget{ConnID: "dst"}, CompareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	p := c.plans[result.PlanID]
	c.mu.Unlock()
	applied, err := c.Apply(ctx, ApplySyncRequest{PlanID: result.PlanID, EntryIDs: []string{p.statements[0].EntryID}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if applied.Failures[0].Error != "Safe Mode 已阻止该语句" {
		t.Fatalf("fallback reason = %q", applied.Failures[0].Error)
	}
}

// Redis connections have no schema to compare.
func TestCompareRefusesRedis(t *testing.T) {
	h := newFakeHost(t)
	h.types["dst"] = "redis"
	_, err := New(h).Compare(context.Background(), CompareTarget{ConnID: "src"}, CompareTarget{ConnID: "dst"}, CompareOptions{})
	if err == nil || !strings.Contains(err.Error(), "Redis") {
		t.Fatalf("got %v, want a Redis refusal", err)
	}
}

// The plan cache is capped; the evicted plan is handed back to the host's
// reclaimer, and every stored plan was registered with it first.
func TestPlanCacheEvictsOldestAndUntracksIt(t *testing.T) {
	h := newFakeHost(t)
	c := New(h)
	for i := 0; i < maxPlans+3; i++ {
		c.storePlan(CompareTarget{ConnID: "dst"}, "sync", "main", nil)
	}
	if got := c.Plans(); got != maxPlans {
		t.Fatalf("plans held = %d, want %d", got, maxPlans)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.retained != maxPlans+3 {
		t.Errorf("Retain called %d times, want %d", h.retained, maxPlans+3)
	}
	if h.untracked != 3 {
		t.Errorf("untrack called %d times, want 3 evictions", h.untracked)
	}
}
