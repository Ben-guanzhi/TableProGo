package main

// Quick-open search. The per-connection catalog cache lives in
// host-sdk/catalogsnap (ADR-005); this file implements its Source (generation,
// database list, per-database search) and the live fallback for connections
// whose catalog is too large to keep.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Ben-guanzhi/dbcore"
	fuzzy "github.com/Ben-guanzhi/dbcore/fuzzy"
	tableprosql "github.com/Ben-guanzhi/dbcore/sqltext"
	"github.com/Ben-guanzhi/host-sdk/catalogsnap"
)

// ObjectMatch is one catalog hit for the quick-open box.
type ObjectMatch = catalogsnap.Match

// A keystroke triggers a search, so the walk stops well before it can become a
// full catalog dump.
const (
	searchDefaultLimit = 50
	searchMaxLimit     = 200
	searchDatabaseCap  = 32
	// Enough of the reasons to explain an empty result without turning one
	// keystroke into a wall of text when a whole server is unreachable.
	searchFailureCap = 3

	searchSnapshotPerDB   = 2000
	searchSnapshotCap     = 50_000
	searchLoadConcurrency = 8

	// A keystroke must not walk a million-key database: the KV branch scans a
	// bounded number of pages and reports what it saw.
	searchKVScanPages = 20
	searchKVScanCount = 1000

	// Ranking compares the hits against each other before the limit cuts, so a
	// prefix match from a later connection can outrank a buried substring from
	// an earlier one. The pool is the bounded overcollect that makes that
	// possible without ranking an unbounded catalog.
	searchRankPool = 200
)

// catalogSnapshotTTL is how long the quick-open snapshot stays valid without
// a generation bump. Without a TTL, the cache serves stale metadata if the
// server's schema changes independently of the client's DDL statements.
const catalogSnapshotTTL = 5 * time.Minute

// catalogLimits are the caps the snapshot honours.
func (a *App) catalogLimits() catalogsnap.Limits {
	return catalogsnap.Limits{
		PerDatabase: searchSnapshotPerDB,
		Total:       searchSnapshotCap,
		Databases:   searchDatabaseCap,
		Concurrency: searchLoadConcurrency,
		TTL:         catalogSnapshotTTL,
	}
}

// bumpCatalog marks this connection's catalog as possibly changed. Only that
// connection's quick-open snapshot is invalidated: the cache is per connection,
// so the generation it compares against must be too (TP-21).
func (a *App) bumpCatalog(connID string) {
	a.catalogGenMu.Lock()
	defer a.catalogGenMu.Unlock()
	if a.catalogGen == nil {
		a.catalogGen = map[string]uint64{}
	}
	a.catalogGen[connID]++
}

// generationFor reads one connection's catalog generation.
func (a *App) generationFor(connID string) uint64 {
	a.catalogGenMu.Lock()
	defer a.catalogGenMu.Unlock()
	return a.catalogGen[connID]
}

// generation implements catalogsnap.Source.
func (a *App) Generation(connID string) uint64 { return a.generationFor(connID) }

// Databases implements catalogsnap.Source.
func (a *App) Databases(connID string) ([]string, error) { return a.GetDatabases(connID) }

// Search implements catalogsnap.Source: one database's objects whose name
// matches fragment. The empty fragment asks for everything (likePattern("") is
// "%%" on every dialect), which the snapshot walk relies on.
func (a *App) Search(connID, database, fragment string, limit int) ([]catalogsnap.Match, error) {
	conn, err := a.connection(connID)
	if err != nil {
		return nil, err
	}
	return searchInDatabase(a, conn, database, fragment, limit)
}

// connSnapshot returns the connection's catalog snapshot, walking the catalog
// once per generation.
func (a *App) connSnapshot(conn *Connection) ([]catalogsnap.Match, bool) {
	return conn.catalog.Rows(a, conn.ID, a.catalogLimits())
}

// SearchObjects matches a name fragment against tables and views across every
// connected connection, which is what lets the quick-open box find a table that
// is not open anywhere yet.
//
// Within one catalog generation the answer comes from the cached object list,
// filtered in memory: matching is a case-insensitive substring test on the table
// name, the same reading the engines' LIKE applied before the cache. A
// connection whose catalog could not be cached answers from the server instead,
// one bounded LIKE per database, as before.
//
// A failure in one database is not reported as long as another one answered,
// because a partial list is more useful than an error. When nothing came back
// and something did fail, that failure is returned: "no matches" and "the
// catalog could not be read" look the same in the UI but are not the same thing.
// matchRank scores a case-folded hit for the quick-open box. The name a user
// is typing usually starts with what they typed (orders → orders_items) or
// falls on a word boundary (items → order_items); a hit buried mid-word is the
// weakest reading. Lower is better; ties keep the collection order (the
// stable sort), which is the connections' stable ID order.
//
// The match is a substring, not a subsequence. The SQL path filters with LIKE
// server-side, which cannot express subsequence; the in-memory paths must
// agree with it so a cached search and an uncached one return the same hits.
// Relaxing only the in-memory paths to subsequence would make the same query
// return different results depending on whether the catalog snapshot is
// cached — a bug, not a feature. (Kleinberg ring adjudication, K-F2 deferred
// item: declined; see TestSearchSubstringNotSubsequence.)
func matchRank(lower, query string) int {
	switch {
	case strings.HasPrefix(lower, query):
		return 0
	case wordBoundaryHit(lower, query):
		return 1
	default:
		return 2
	}
}

// wordBoundaryHit reports whether query occurs in lower right after a
// separator: snake_case, kebab-case, dotted and schema-qualified names all
// read as separate words, so a hit after `_`, `-`, `.`, a digit or a space is
// a word the user can see, not an accident of spelling.
func wordBoundaryHit(lower, query string) bool {
	off := 0
	for {
		i := strings.Index(lower[off:], query)
		if i < 0 {
			return false
		}
		at := off + i
		if at > 0 && !isNameByte(lower[at-1]) {
			return true
		}
		off = at + 1
	}
}

// isNameByte reports whether b can be part of a bare identifier word. Letters
// and digits continue a word; every separator breaks it. Non-ASCII bytes
// (中文表名) count as word characters: a hit after CJK text is mid-name.
func isNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
}

func (a *App) SearchObjects(pattern string, limit int) ([]ObjectMatch, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return []ObjectMatch{}, nil
	}
	if limit <= 0 || limit > searchMaxLimit {
		limit = searchDefaultLimit
	}

	a.connectionsMu.RLock()
	conns := make([]*Connection, 0, len(a.connections))
	for _, conn := range a.connections {
		// Every shape a connection can have counts: a pool, a key/value
		// driver, or a plugin-backed engine. Filtering on conn.DB alone made a
		// whole Redis connection invisible to the one search meant to span
		// everything (P1-20).
		if conn.isConnected() {
			conns = append(conns, conn)
		}
	}
	a.connectionsMu.RUnlock()
	// Sort by ID so results are stable between keystrokes instead of
	// reshuffling with the map's random iteration order.
	sort.Slice(conns, func(i, j int) bool { return conns[i].ID < conns[j].ID })

	// Collect into a bounded pool larger than the limit: ranking compares the
	// hits against each other, and that only helps if the cut happens after
	// it. A connection's snapshot is in memory anyway; the server-side paths
	// just fetch a few more rows.
	pool := limit
	if pool < searchRankPool {
		pool = searchRankPool
	}

	found := []ObjectMatch{}
	var failures []string
	record := func(scope string, err error) {
		if err == nil {
			return
		}
		if len(failures) < searchFailureCap {
			failures = append(failures, scope+": "+err.Error())
		}
	}
	lower := fuzzy.FoldString(pattern)
	for _, conn := range conns {
		if len(found) >= pool {
			break
		}
		// A key/value connection's "objects" are its keys.
		if conn.KV != nil {
			hits, err := searchKVKeys(a, conn, lower, pool-len(found))
			if err != nil {
				record(conn.Name, err)
				continue
			}
			found = append(found, hits...)
			continue
		}
		// A plugin-backed connection has no pool to read; its driver answers
		// the same catalog call the navigator uses.
		if pluginConnection(conn) {
			hits, err := searchPluginCatalog(a, conn, lower, pool-len(found))
			if err != nil {
				record(conn.Name, err)
				continue
			}
			found = append(found, hits...)
			continue
		}
		if rows, ok := a.connSnapshot(conn); ok {
			for _, match := range rows {
				if strings.Contains(match.Lower, lower) {
					found = append(found, match)
					if len(found) >= pool {
						break
					}
				}
			}
			continue
		}

		// No usable snapshot: the pre-cache path, reporting failures live.
		databases, err := a.GetDatabases(conn.ID)
		if err != nil {
			record(conn.Name, err)
			continue
		}
		sort.Strings(databases)
		if len(databases) > searchDatabaseCap {
			databases = databases[:searchDatabaseCap]
		}
		for _, database := range databases {
			if len(found) >= pool {
				break
			}
			hits, err := searchInDatabase(a, conn, database, pattern, pool-len(found))
			if err != nil {
				// One database being unreachable - offline, no rights - must not
				// hide the matches the others have.
				record(conn.Name+"."+database, err)
				continue
			}
			found = append(found, hits...)
		}
	}
	// Rank before cutting: the names the user is typing usually start with the
	// fragment or fall on a word boundary, and those must not lose their slot
	// to a buried substring that merely came from an earlier connection. The
	// key is bound to the element, not to an index: a precomputed rank array
	// goes stale the moment the sort moves anything.
	if len(found) > 1 {
		type ranked struct {
			match ObjectMatch
			rank  int
		}
		order := make([]ranked, 0, len(found))
		for _, m := range found {
			order = append(order, ranked{m, matchRank(m.Lower, lower)})
		}
		sort.SliceStable(order, func(i, j int) bool { return order[i].rank < order[j].rank })
		for i := range order {
			found[i] = order[i].match
		}
	}
	if len(found) > limit {
		found = found[:limit]
	}
	if len(found) == 0 && len(failures) > 0 {
		return found, fmt.Errorf("catalog search failed: %s", strings.Join(failures, "; "))
	}
	return found, nil
}

// searchInDatabase runs the kernel's object-search statement for one database.
// The per-engine SQL (placeholder style, ILIKE vs LIKE, TOP vs ROWNUM, and the
// inline-literal forms SQL Server/Oracle need) lives in
// sqltext.SearchObjectsQuery, so the quick-open box and the Fyne client share
// one dialect implementation instead of drifting apart.
func searchInDatabase(a *App, conn *Connection, database, fragment string, limit int) ([]ObjectMatch, error) {
	if limit <= 0 {
		return nil, nil
	}
	db := conn.DB
	if isPostgresLike(conn.Type) {
		// Cross-database search needs a session bound to that database.
		var err error
		if db, err = a.poolFor(conn, database); err != nil {
			return nil, err
		}
	}
	query, args, err := tableprosql.SearchObjectsQuery(conn.Type, database, fragment, limit)
	if err != nil {
		return nil, err
	}

	rows, err := db.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var found []ObjectMatch
	for rows.Next() {
		var match ObjectMatch
		var objectType string
		if err := rows.Scan(&match.Schema, &match.Table, &objectType); err != nil {
			return nil, err
		}
		match.ConnID = conn.ID
		match.Database = database
		match.Type = normalizeTableType(objectType)
		match.Lower = fuzzy.FoldString(match.Table)
		found = append(found, match)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return found, nil
}

// searchKVKeys matches a fragment against the keys of one key/value
// connection. The scan is bounded (searchKVScanPages): the fragment is what
// the user is narrowing, so a bounded walk answers it without ever turning a
// keystroke into a full keyspace inventory.
func searchKVKeys(a *App, conn *Connection, lower string, limit int) ([]ObjectMatch, error) {
	if limit <= 0 {
		return nil, nil
	}
	database := conn.Config.Database
	var found []ObjectMatch
	err := a.withKV(conn, database, func(ctx context.Context, drv dbcore.KVDriver) error {
		var cursor uint64
		for page := 0; page < searchKVScanPages; page++ {
			batch, err := drv.ScanKeys(ctx, cursor, "*", searchKVScanCount)
			if err != nil {
				return err
			}
			for _, key := range batch.Keys {
				if strings.Contains(fuzzy.FoldString(key), lower) {
					found = append(found, ObjectMatch{
						ConnID:   conn.ID,
						Database: database,
						Type:     "key",
						Table:    key,
						Lower:    fuzzy.FoldString(key),
					})
					if len(found) >= limit {
						return nil
					}
				}
			}
			cursor = batch.Cursor
			if cursor == 0 {
				return nil
			}
		}
		return nil
	})
	return found, err
}

// searchPluginCatalog matches a fragment against the table list a plugin
// engine reports, reusing the driver the navigator already trusts so a plugin
// connection needs no SQL of its own here.
func searchPluginCatalog(a *App, conn *Connection, lower string, limit int) ([]ObjectMatch, error) {
	if limit <= 0 {
		return nil, nil
	}
	database := conn.Config.Database
	drv, err := a.sqlDriver(conn, database)
	if err != nil {
		return nil, err
	}
	ctx, done := a.beginRun(conn.ID)
	defer done()
	tables, err := drv.ListTables(ctx, "")
	if err != nil {
		return nil, err
	}
	var found []ObjectMatch
	for _, t := range tables {
		if strings.Contains(fuzzy.FoldString(t.Name), lower) {
			found = append(found, ObjectMatch{
				ConnID:   conn.ID,
				Database: database,
				Schema:   t.Schema,
				Type:     normalizeTableType(t.Type),
				Table:    t.Name,
				Lower:    fuzzy.FoldString(t.Name),
			})
			if len(found) >= limit {
				break
			}
		}
	}
	return found, nil
}
