package builtin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
	"github.com/Ben-guanzhi/TableProGo/extensions/writeaudit"
)

// registryHost is the slice of hostapi.Host the write audit extension needs.
type registryHost struct {
	hostapi.Base
	dir   string
	mu    sync.Mutex
	sinks map[hostapi.StatementSink]bool
}

func (h *registryHost) DataPath(extensionID, name string) string {
	return filepath.Join(h.dir, extensionID, name)
}
func (h *registryHost) Connection(string) (hostapi.Connection, error) {
	return hostapi.Connection{}, os.ErrNotExist
}
func (h *registryHost) ObserveStatements(s hostapi.StatementSink) func() {
	h.mu.Lock()
	h.sinks[s] = true
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.sinks, s)
			h.mu.Unlock()
		})
	}
}

func (h *registryHost) subscribed() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sinks)
}

// The audit extension's whole point is that it sees the host's statements. Its
// lifecycle hooks are what make that true only while it is enabled: enabling
// subscribes it, disabling unsubscribes it, so a disabled or uninstalled
// extension keeps no path back into the host (ADR-001 R10).
func TestWriteAuditSubscribesOnlyWhileEnabled(t *testing.T) {
	ctx := context.Background()
	host := &registryHost{dir: t.TempDir(), sinks: map[hostapi.StatementSink]bool{}}
	reg, err := NewRegistry(ctx, &extension.MemoryStore{}, host, map[string]bool{writeaudit.ID: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host.subscribed() != 0 {
		t.Fatalf("a disabled extension subscribed %d sinks, want 0", host.subscribed())
	}

	if err := reg.Manager().Enable(ctx, writeaudit.ID); err != nil {
		t.Fatal(err)
	}
	if host.subscribed() != 1 {
		t.Fatalf("%d sinks after enable, want 1", host.subscribed())
	}
	impl, _, ok := reg.Points().Lookup(writeaudit.EntrypointID)
	if !ok {
		t.Fatal("the entrypoint was not attached")
	}
	// Attached as the concrete type, like every built-in: the host asserts it.
	if _, ok := impl.(*writeaudit.Auditor); !ok {
		t.Fatalf("attached as %T, want *writeaudit.Auditor", impl)
	}

	if err := reg.Manager().Disable(ctx, writeaudit.ID); err != nil {
		t.Fatal(err)
	}
	if host.subscribed() != 0 {
		t.Fatalf("%d sinks after disable, want 0: the audit must stop seeing statements", host.subscribed())
	}
	if _, _, ok := reg.Points().Lookup(writeaudit.EntrypointID); ok {
		t.Error("the entrypoint survived disable")
	}

	// Enabling again resubscribes exactly once.
	if err := reg.Manager().Enable(ctx, writeaudit.ID); err != nil {
		t.Fatal(err)
	}
	if host.subscribed() != 1 {
		t.Fatalf("%d sinks after re-enable, want 1", host.subscribed())
	}
}

// The list action reads back what the sink recorded, in the grid shape the host
// renders. This is the path the management UI takes.
func TestWriteAuditListAction(t *testing.T) {
	ctx := context.Background()
	host := &registryHost{dir: t.TempDir(), sinks: map[hostapi.StatementSink]bool{}}
	reg, err := NewRegistry(ctx, &extension.MemoryStore{}, host, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	impl, release, err := lookupForCall(reg, writeaudit.EntrypointID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	a := impl.(*writeaudit.Auditor)

	a.OnStatement(hostapi.StatementEvent{ConnID: "c", Database: "shop", SQL: "UPDATE orders SET paid = 1", Duration: time.Millisecond})
	chunk, err := a.Run(ctx, writeaudit.ActionList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunk.Rows) != 1 || len(chunk.Columns) != 11 {
		t.Fatalf("list = %d rows, %d columns; want 1 and 11", len(chunk.Rows), len(chunk.Columns))
	}
	if chunk.Rows[0][3] != "destructive" || !strings.Contains(chunk.Rows[0][5].(string), "UPDATE") {
		t.Errorf("row = %v", chunk.Rows[0])
	}

	chunk, err = a.Run(ctx, writeaudit.ActionClear, nil)
	if err != nil || len(chunk.Rows) != 1 {
		t.Fatalf("clear = %v, %v", chunk, err)
	}
	if chunk, _ = a.Run(ctx, writeaudit.ActionList, nil); len(chunk.Rows) != 0 {
		t.Error("clear left entries behind")
	}
	if _, err := a.Run(ctx, "bogus", nil); err == nil {
		t.Error("an unknown action must be refused")
	}
}

// lookupForCall takes a reference on the component for the duration of a call,
// as the host's feature lookup does.
func lookupForCall(reg *Registry, entrypointID string) (any, func(), error) {
	impl, owner, ok := reg.Points().Lookup(entrypointID)
	if !ok {
		return nil, nil, os.ErrNotExist
	}
	release, err := reg.Manager().Acquire(owner)
	if err != nil {
		return nil, nil, err
	}
	return impl, release, nil
}
