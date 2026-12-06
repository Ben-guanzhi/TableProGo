// Package tabscheme is the built-in "tabula://" deep-link extension (db-dev's
// applyDeepLink): a link names a saved connection and either opens it or runs
// one read on it.
//
//	tabula://open?conn=<id>[&database=<db>][&table=<table>]
//	tabula://query?conn=<id>&sql=<statement>[&limit=<n>]
//
// Both actions are reads as far as the database is concerned: query goes
// through the host's read-only path, and open only connects. A link that
// writes would need the interactive confirmation, so the third action db-dev
// offered (import from a URL) is refused here rather than silently allowed.
package tabscheme

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/tabscheme.json).
const (
	ID           = "com.bengz.ext.tabscheme"
	EntrypointID = "tabscheme"
)

// DefaultLimit caps a link's answer when it names no limit.
const DefaultLimit = 200

// MaxLimit is the most a link may ask for in one go.
const MaxLimit = 10000

// Link is one parsed deep link.
type Link struct {
	Action   string // open | query
	Conn     string
	Database string
	Table    string
	SQL      string
	Limit    int
}

// Parse reads a tabula:// link. The scheme and the action are case-insensitive
// because both are typed by people and passed by tools; the parameter values
// are not, since they name saved connections and statements.
func Parse(raw string) (Link, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Link{}, fmt.Errorf("链接无法解析: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "tabula") {
		return Link{}, fmt.Errorf("链接协议必须是 tabula://，收到 %q", u.Scheme)
	}
	link := Link{Limit: DefaultLimit}
	link.Action = strings.ToLower(strings.TrimPrefix(u.Host+u.Path, "/"))
	q := u.Query()
	link.Conn = q.Get("conn")
	link.Database = firstNonEmpty(q.Get("db"), q.Get("database"))
	link.Table = q.Get("table")
	link.SQL = q.Get("sql")
	if n := q.Get("limit"); n != "" {
		limit, perr := strconv.Atoi(n)
		if perr != nil || limit <= 0 {
			return Link{}, fmt.Errorf("链接的 limit 无效: %q", n)
		}
		link.Limit = min(limit, MaxLimit)
	}
	switch link.Action {
	case "open":
		if link.Conn == "" {
			return Link{}, fmt.Errorf("tabula://open 需要 conn 参数")
		}
	case "query":
		if link.Conn == "" || strings.TrimSpace(link.SQL) == "" {
			return Link{}, fmt.Errorf("tabula://query 需要 conn 和 sql 参数")
		}
	case "import":
		return Link{}, fmt.Errorf("tabula://import 未开放：链接只能读取，导入是写操作，仍请在界面里确认")
	default:
		return Link{}, fmt.Errorf("未知动作 %q：支持 open 和 query", link.Action)
	}
	return link, nil
}

// Runner is the extension object.
type Runner struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Runner { return &Runner{host: host} }

// Actions implements extension.SQLAction.
func (r *Runner) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{
		{ID: "parse", Title: "解析链接"},
		{ID: "open", Title: "打开连接"},
		{ID: "query", Title: "执行查询"},
	}
}

// Run implements extension.SQLAction.
//
//	parse  Args: url — the link's parts as one row: action, conn, database,
//	      table, sql, limit.
//	open  Args: connId, database?, table? — connects the saved connection and
//	      answers with its id, name and type.
//	query Args: connId, sql, limit? — one read through the host's read-only
//	      path, so a link cannot change data.
func (r *Runner) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	switch action {
	case "parse":
		link, err := Parse(str(args["url"]))
		if err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"action", "conn", "database", "table", "sql", "limit"},
			Rows: [][]any{{link.Action, link.Conn, link.Database, link.Table, link.SQL, link.Limit}}}, nil
	case "open":
		connID := str(args["connId"])
		if connID == "" {
			return extension.Chunk{}, fmt.Errorf("open 需要 connId")
		}
		if err := r.host.OpenConnection(connID); err != nil {
			return extension.Chunk{}, fmt.Errorf("打开连接 %s: %w", connID, err)
		}
		conn, err := r.host.LiveConnection(connID)
		if err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"id", "name", "type"}, Rows: [][]any{{conn.ID, conn.Name, conn.Type}}}, nil
	case "query":
		connID, sql := str(args["connId"]), str(args["sql"])
		if connID == "" || strings.TrimSpace(sql) == "" {
			return extension.Chunk{}, fmt.Errorf("query 需要 connId 和 sql")
		}
		if _, err := r.host.LiveConnection(connID); err != nil {
			if oerr := r.host.OpenConnection(connID); oerr != nil {
				return extension.Chunk{}, fmt.Errorf("打开连接 %s: %w", connID, oerr)
			}
		}
		res, err := r.host.Query(ctx, connID, str(args["database"]), sql)
		if err != nil {
			return extension.Chunk{}, err
		}
		limit := limitOf(args)
		if limit > 0 && len(res.Rows) > limit {
			res.Rows = res.Rows[:limit]
		}
		return extension.Chunk{Columns: res.Columns, Rows: res.Rows}, nil
	}
	return extension.Chunk{}, fmt.Errorf("tabscheme: unknown action %q", action)
}

// limitOf reads the requested row cap: 0 or absent means DefaultLimit.
func limitOf(args map[string]any) int {
	switch n := args["limit"].(type) {
	case float64:
		if n > 0 {
			return int(min(n, MaxLimit))
		}
	case int:
		if n > 0 {
			return min(n, MaxLimit)
		}
	}
	return DefaultLimit
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
