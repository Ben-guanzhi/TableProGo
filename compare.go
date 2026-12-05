package main

import (
	"context"
)

// Schema comparison and synchronization are served by the built-in structure
// compare extension (entrypoint schema-compare). The types below are the wire
// contract with the client and stay in the host; the plan itself — what would
// change, and the statements that do it — is computed and held by the
// extension, which the host reaches through comparePort.

// CompareTarget names one side of a comparison: a connection plus the database
// and schema within it.
type CompareTarget struct {
	ConnID   string `json:"connId"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
}

// CompareRequest names both sides and how strictly to compare them.
type CompareRequest struct {
	Source  CompareTarget  `json:"source"`
	Target  CompareTarget  `json:"target"`
	Options CompareOptions `json:"options"`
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

// comparePort is what the host requires of the structure compare extension.
// The adapter in extensions_register.go converts between these wire types and
// the extension's own.
type comparePort interface {
	Compare(ctx context.Context, source, target CompareTarget, opts CompareOptions) (CompareResult, error)
	Apply(ctx context.Context, req ApplySyncRequest) (ApplySyncResult, error)
}

// CompareSchemas reads both sides and returns the changes that would make the
// target look like the source, with the statements that carry them out.
func (a *App) CompareSchemas(source, target CompareTarget, opts CompareOptions) (CompareResult, error) {
	impl, release, err := a.feature(entrySchemaCompare)
	if err != nil {
		return CompareResult{}, err
	}
	defer release()
	return impl.(comparePort).Compare(context.Background(), source, target, opts)
}

// ApplySync executes the selected statements of a stored plan against the
// target. It stops at the first failure and reports how many statements landed.
func (a *App) ApplySync(req ApplySyncRequest) (ApplySyncResult, error) {
	impl, release, err := a.feature(entrySchemaCompare)
	if err != nil {
		return ApplySyncResult{}, err
	}
	defer release()
	return impl.(comparePort).Apply(context.Background(), req)
}

// entrySchemaCompare is the entrypoint id of the structure compare extension.
const entrySchemaCompare = "schema-compare"
