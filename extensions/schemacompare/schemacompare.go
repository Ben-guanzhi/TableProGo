// Package schemacompare is the built-in "structure compare" extension: the
// client's side of schema comparison and synchronization. The rules live in
// dbcore/schemadiff — what counts as a difference, in which order changes have
// to run, and how each statement is spelled. What lives here is everything that
// needs a live connection: reading both sides, keeping the plan between the two
// round-trips, and running the statements the user picked.
//
// The plan is the important design point. Applying a sync means executing DDL,
// so the client never sends SQL to be executed: it sends the plan id and the
// entry ids it selected, and the statements come back out of the plan this
// process computed. A stale or forged plan id finds nothing and nothing runs.
package schemacompare

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Ben-guanzhi/dbcore/schemadiff"
	tableprosql "github.com/Ben-guanzhi/dbcore/sqltext"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/schema-compare.json).
const (
	ID           = "com.bengz.ext.schema-compare"
	EntrypointID = "schema-compare"
)

// CompareTarget names one side of a comparison: a connection plus the database
// and schema within it.
type CompareTarget struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
}

// CompareOptions narrows what counts as a difference.
type CompareOptions struct {
	IgnoreDefaults    bool `json:"ignoreDefaults"`
	IgnoreNullability bool `json:"ignoreNullability"`
	IgnoreIndexes     bool `json:"ignoreIndexes"`
	IgnoreForeignKeys bool `json:"ignoreForeignKeys"`
}

// CompareEntry is one change for the UI to show and the user to tick.
type CompareEntry struct {
	ID          string `json:"id"`
	Op          string `json:"op"`
	Table       string `json:"table"`
	Object      string `json:"object"`
	From        string `json:"from"`
	To          string `json:"to"`
	Phase       int    `json:"phase"`
	Reason      string `json:"reason"`
	Destructive bool   `json:"destructive"`
	// Selected is the initial tick. Additive changes start ticked; destructive
	// ones start unticked so running a sync takes a deliberate act.
	Selected bool `json:"selected"`
}

// CompareStatement is one line of the rendered plan.
type CompareStatement struct {
	EntryID string `json:"entryId"`
	SQL     string `json:"sql"`
}

// CompareResult is what the compare tab renders.
type CompareResult struct {
	PlanID      string             `json:"planId"`
	SourceLabel string             `json:"sourceLabel"`
	TargetLabel string             `json:"targetLabel"`
	Kind        string             `json:"kind"`
	Schema      string             `json:"schema"`
	Entries     []CompareEntry     `json:"entries"`
	Statements  []CompareStatement `json:"statements"`
	Warnings    []string           `json:"warnings"`
}

// ApplySyncRequest asks for a stored plan's selected entries to be executed.
type ApplySyncRequest struct {
	PlanID   string   `json:"planId"`
	EntryIDs []string `json:"entryIds"`
	// Confirm is the user's explicit yes. It is part of the request rather than
	// a UI-only step so the route cannot be driven without it.
	Confirm bool `json:"confirm"`
}

// ApplyFailure is one statement that did not run.
type ApplyFailure struct {
	EntryID string `json:"entryId"`
	SQL     string `json:"sql"`
	Error   string `json:"error"`
}

// ApplySyncResult reports how far the run got. A sync is not atomic: MySQL
// commits DDL implicitly, so pretending otherwise would be worse than telling
// the user which statement stopped it.
type ApplySyncResult struct {
	Applied  int            `json:"applied"`
	Total    int            `json:"total"`
	Failures []ApplyFailure `json:"failures"`
}

// plan is a computed plan held between the compare and the apply call.
type plan struct {
	target     CompareTarget
	kind       string
	schema     string
	statements []schemadiff.Statement
	createdAt  time.Time
	// untrack ends the host's memory accounting for this plan.
	untrack func()
}

// maxPlans caps how many plans one process keeps. A plan is a few hundred
// bytes, but an app left open for a day must not accumulate them.
const maxPlans = 16

// Comparer is the extension object. It keeps the plans between the compare and
// the apply call, so one instance serves the whole host.
type Comparer struct {
	host hostapi.Host

	mu    sync.Mutex
	plans map[string]*plan
	// seq is a monotonic counter for plan ids. Not time-based: back-to-back
	// stores on Windows can share a nanosecond, and the later plan would
	// overwrite the earlier one.
	seq int64
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Comparer {
	return &Comparer{host: host, plans: make(map[string]*plan)}
}

// Compare reads both sides and returns the changes that would make the target
// look like the source, with the statements that carry them out.
func (c *Comparer) Compare(ctx context.Context, source, target CompareTarget, opts CompareOptions) (CompareResult, error) {
	runCtx, done := c.host.BeginRun(source.ConnID)
	defer done()

	sourceConn, err := c.host.LiveConnection(source.ConnID)
	if err != nil {
		return CompareResult{}, err
	}
	targetConn, err := c.host.LiveConnection(target.ConnID)
	if err != nil {
		return CompareResult{}, err
	}
	for _, conn := range []hostapi.Connection{sourceConn, targetConn} {
		if conn.Type == "redis" {
			return CompareResult{}, fmt.Errorf("结构对比不支持 Redis 连接")
		}
	}

	sourceDrv, err := c.host.Driver(source.ConnID, source.Database)
	if err != nil {
		return CompareResult{}, err
	}
	targetDrv, err := c.host.Driver(target.ConnID, target.Database)
	if err != nil {
		return CompareResult{}, err
	}

	sourceSchema := compareSchema(c.host, sourceConn, source.Database, source.Schema)
	targetSchema := compareSchema(c.host, targetConn, target.Database, target.Schema)

	sourceSnap, err := schemadiff.Collect(runCtx, sourceDrv, sourceSchema)
	if err != nil {
		return CompareResult{}, err
	}
	targetSnap, err := schemadiff.Collect(runCtx, targetDrv, targetSchema)
	if err != nil {
		return CompareResult{}, err
	}

	entries := schemadiff.Diff(sourceSnap, targetSnap, schemadiff.Options{
		IgnoreDefaults:    opts.IgnoreDefaults,
		IgnoreNullability: opts.IgnoreNullability,
		IgnoreIndexes:     opts.IgnoreIndexes,
		IgnoreForeignKeys: opts.IgnoreForeignKeys,
	})
	script := schemadiff.Script(sourceSnap, targetSnap, entries)

	result := CompareResult{
		PlanID:      c.storePlan(target, targetSnap.Kind, targetSchema, script.Statements),
		SourceLabel: compareLabel(sourceConn, source.Database, sourceSchema),
		TargetLabel: compareLabel(targetConn, target.Database, targetSchema),
		Kind:        targetSnap.Kind,
		Schema:      targetSchema,
		Entries:     make([]CompareEntry, 0, len(entries)),
		Statements:  make([]CompareStatement, 0, len(script.Statements)),
		Warnings:    script.Warnings,
	}
	for _, e := range entries {
		result.Entries = append(result.Entries, CompareEntry{
			ID:          e.ID,
			Op:          string(e.Op),
			Table:       e.Table,
			Object:      e.Object,
			From:        e.From,
			To:          e.To,
			Phase:       e.Phase,
			Reason:      e.Reason,
			Destructive: e.Destructive,
			Selected:    !e.Destructive,
		})
	}
	for _, s := range script.Statements {
		result.Statements = append(result.Statements, CompareStatement{EntryID: s.EntryID, SQL: s.SQL})
	}
	return result, nil
}

// Apply executes the selected statements of a stored plan against the target.
// It stops at the first failure and reports how many statements landed.
func (c *Comparer) Apply(ctx context.Context, req ApplySyncRequest) (ApplySyncResult, error) {
	if !req.Confirm {
		return ApplySyncResult{}, fmt.Errorf("同步需要显式确认")
	}
	plan, ok := c.loadPlan(req.PlanID)
	if !ok {
		return ApplySyncResult{}, fmt.Errorf("对比计划已失效，请重新对比后再执行")
	}
	selected := make(map[string]bool, len(req.EntryIDs))
	for _, id := range req.EntryIDs {
		selected[id] = true
	}

	statements := make([]schemadiff.Statement, 0, len(plan.statements))
	for _, s := range plan.statements {
		if selected[s.EntryID] {
			statements = append(statements, s)
		}
	}
	result := ApplySyncResult{Total: len(statements), Failures: []ApplyFailure{}}
	if len(statements) == 0 {
		return result, nil
	}

	drv, err := c.host.Driver(plan.target.ConnID, plan.target.Database)
	if err != nil {
		return ApplySyncResult{}, err
	}

	runCtx, done := c.host.BeginRun(plan.target.ConnID)
	defer done()
	var executed []string
	for _, s := range statements {
		if blocked, reason := c.host.GuardWrite(s.SQL); blocked {
			result.Failures = append(result.Failures, ApplyFailure{
				EntryID: s.EntryID, SQL: s.SQL,
				Error: nonEmpty(reason, "Safe Mode 已阻止该语句"),
			})
			break
		}
		if _, err := drv.Execute(runCtx, s.SQL); err != nil {
			result.Failures = append(result.Failures, ApplyFailure{
				EntryID: s.EntryID, SQL: s.SQL, Error: err.Error(),
			})
			break
		}
		executed = append(executed, s.SQL)
		result.Applied++
	}
	// A sync that changed anything lands in the history too: DDL against the
	// target is exactly what an audit wants to find later.
	if len(executed) > 0 {
		c.host.RecordStatement(plan.target.ConnID, plan.target.Database,
			strings.Join(executed, ";\n"), int64(result.Applied))
	}
	return result, nil
}

// storePlan files a plan under a fresh id so the apply step can refer to it
// without the client carrying SQL.
func (c *Comparer) storePlan(target CompareTarget, kind, schema string, statements []schemadiff.Statement) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.plans == nil {
		c.plans = map[string]*plan{}
	}
	if len(c.plans) >= maxPlans {
		oldest := ""
		var oldestAt time.Time
		for id, p := range c.plans {
			if oldest == "" || p.createdAt.Before(oldestAt) {
				oldest, oldestAt = id, p.createdAt
			}
		}
		oldestPlan := c.plans[oldest]
		delete(c.plans, oldest)
		// The evicted plan's memory becomes unreachable; hand it to the host's
		// reclaimer so idle GC can collect it.
		if oldestPlan.untrack != nil {
			oldestPlan.untrack()
		}
	}
	c.seq++
	id := fmt.Sprintf("plan-%d", c.seq)
	p := &plan{
		target: target, kind: kind, schema: schema, statements: statements, createdAt: time.Now(),
	}
	c.plans[id] = p
	p.untrack = c.host.Retain(p, planBytes(p))
	return id
}

// planBytes estimates the plan's memory footprint: statements dominate (each
// is a SQL string of a few hundred bytes), plus the plan's metadata.
func planBytes(p *plan) int64 {
	est := int64(len(p.statements) * 512)
	if est < 0 {
		est = 0
	}
	return est
}

func (c *Comparer) loadPlan(id string) (*plan, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.plans[id]
	return p, ok
}

// Plans returns how many plans are held; it is the residue check for tests.
func (c *Comparer) Plans() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.plans)
}

// compareSchema resolves the catalog namespace the way the rest of the navigator
// does: MySQL's schema is its database, and every engine has a default.
func compareSchema(host hostapi.Host, conn hostapi.Connection, database, schema string) string {
	resolved := tableprosql.DefaultTableSchema(conn.Type, schema)
	if resolved == "" && host.IsMySQLLike(conn.Type) {
		return database
	}
	return resolved
}

func compareLabel(conn hostapi.Connection, database, schema string) string {
	label := conn.Name
	if label == "" {
		label = conn.ID
	}
	if database != "" {
		label += "/" + database
	}
	if schema != "" && schema != database {
		label += "." + schema
	}
	return label
}

func nonEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
