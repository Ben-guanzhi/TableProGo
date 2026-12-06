package main

// Routes for the write audit (P3). Like every feature route they reach the
// extension through App.feature and a port interface; a disabled extension
// answers with the usual "内置扩展已禁用".

const entryWriteAudit = "write-audit"

// WriteAuditEntry is one audited statement, as the UI shows it.
type WriteAuditEntry struct {
	Time       string `json:"time"`
	Connection string `json:"connection,omitempty"`
	Database   string `json:"database,omitempty"`
	Kind       string `json:"kind"`
	Summary    string `json:"summary"`
	Head       string `json:"head"`
	Affected   int64  `json:"affected"`
	DurationMs int64  `json:"durationMs"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Source     string `json:"source,omitempty"`
}

// ListWriteAudit returns the most recent audited statements, newest first.
// limit is capped at 1000; 0 means 200.
func (a *App) ListWriteAudit(limit int) ([]WriteAuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	impl, release, err := a.feature(entryWriteAudit)
	if err != nil {
		return nil, err
	}
	defer release()
	rows := impl.(writeAuditPort).Recent(limit)
	out := make([]WriteAuditEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, WriteAuditEntry{
			Time: asString(r["ts"]), Connection: asString(r["connection"]), Database: asString(r["database"]),
			Kind: asString(r["kind"]), Summary: asString(r["summary"]), Head: asString(r["head"]),
			Affected: asInt64(r["affected"]), DurationMs: asInt64(r["durationMs"]),
			OK: r["ok"] == true, Error: asString(r["error"]), Source: asString(r["source"]),
		})
	}
	// Newest first: the list is read top-down and the latest write matters most.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// ClearWriteAudit empties the log.
func (a *App) ClearWriteAudit() error {
	impl, release, err := a.feature(entryWriteAudit)
	if err != nil {
		return err
	}
	defer release()
	return impl.(writeAuditPort).Clear()
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}
