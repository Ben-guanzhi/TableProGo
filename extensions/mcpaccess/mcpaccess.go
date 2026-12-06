// Package mcpaccess is the built-in "MCP access" extension (db-dev's MCP
// tokens and audit): named tokens, each with a level — readonly, readwrite or
// full — and a log of what each was used for.
//
// The host's own API token is one credential for the whole application. An
// MCP client that must be handed a narrower credential gets a token here. A
// request presenting one is held to its level before the tool runs; the
// host's own write confirmation still applies on top, so a token never makes a
// write unattended.
package mcpaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Ben-guanzhi/dbcore/sqlrisk"
	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/mcp-access.json).
const (
	ID           = "com.bengz.ext.mcp-access"
	EntrypointID = "mcp-access"
	tokensFile   = "tokens.json"
	auditFile    = "mcp-audit.jsonl"
)

// Levels, from least to most.
const (
	LevelReadOnly  = "readonly"
	LevelReadWrite = "readwrite"
	LevelFull      = "full"
)

var levels = map[string]bool{LevelReadOnly: true, LevelReadWrite: true, LevelFull: true}

// Token is one issued credential. The secret itself is not kept: only its hash.
type Token struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Level      string    `json:"level"`
	SecretHash string    `json:"secretHash"`
	CreatedAt  time.Time `json:"createdAt"`
	LastUsedAt time.Time `json:"lastUsedAt,omitempty"`
}

// AuditEntry is one use of a token.
type AuditEntry struct {
	Time    time.Time `json:"ts"`
	TokenID string    `json:"tokenId"`
	Name    string    `json:"name"`
	Level   string    `json:"level"`
	Tool    string    `json:"tool"`
	SQL     string    `json:"sql,omitempty"`
	OK      bool      `json:"ok"`
	Reason  string    `json:"reason,omitempty"`
}

// Store is the extension object: a policy enforcer for "mcp.tool" and a sql
// action that issues, inspects and revokes tokens and reads the audit log.
type Store struct {
	host hostapi.Host
	mu   sync.Mutex
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Store { return &Store{host: host} }

func (s *Store) tokensPath() string { return s.host.DataPath(ID, tokensFile) }
func (s *Store) auditPath() string  { return s.host.DataPath(ID, auditFile) }

func (s *Store) load() []Token {
	b, err := s.host.ReadFile(s.tokensPath())
	if err != nil {
		return []Token{}
	}
	var list []Token
	if json.Unmarshal(b, &list) != nil {
		return []Token{}
	}
	return list
}

func (s *Store) save(list []Token) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return s.host.WriteFile(s.tokensPath(), b)
}

// Policies implements hostapi.PolicyEnforcer.
func (s *Store) Policies() []string { return []string{"mcp.tool"} }

// Check implements hostapi.PolicyEnforcer. A request without a token is none
// of this extension's business (the host's own credential governs it); a
// request with an unknown token is refused; a known one is held to its level.
func (s *Store) Check(_ context.Context, p hostapi.Policy) (hostapi.PolicyDecision, bool) {
	if p.Capability != "mcp.tool" {
		return hostapi.PolicyDecision{Allowed: true}, false
	}
	secret, _ := p.Args["token"].(string)
	if secret == "" {
		return hostapi.PolicyDecision{Allowed: true}, false
	}
	tool, _ := p.Args["tool"].(string)
	sql, _ := p.Args["sql"].(string)
	token, ok := s.lookup(secret)
	if !ok {
		s.audit(AuditEntry{Time: time.Now(), Tool: tool, SQL: head(sql), OK: false, Reason: "unknown token"})
		return hostapi.PolicyDecision{Allowed: false, Reason: "MCP 令牌无效"}, true
	}
	reason := allowed(token.Level, tool, sql)
	s.touch(token.ID)
	s.audit(AuditEntry{
		Time: time.Now(), TokenID: token.ID, Name: token.Name, Level: token.Level,
		Tool: tool, SQL: head(sql), OK: reason == "", Reason: reason,
	})
	if reason != "" {
		return hostapi.PolicyDecision{Allowed: false, Reason: reason}, true
	}
	return hostapi.PolicyDecision{Allowed: true}, true
}

// allowed says why a level may not run a tool, or "" when it may.
func allowed(level, tool, sql string) string {
	if !levels[level] {
		return "MCP 令牌级别无效"
	}
	switch tool {
	case "list_connections", "list_schemas", "list_tables", "describe_table", "sample_table":
		return ""
	case "query", "stream_query":
		if isRead(sql) {
			return ""
		}
		return fmt.Sprintf("令牌级别 %s 不允许通过 %s 执行写语句", level, tool)
	case "execute":
		if isDDL(sql) && level != LevelFull {
			return fmt.Sprintf("结构变更需要 %s 级别的令牌（当前 %s）", LevelFull, level)
		}
		if level == LevelReadOnly {
			return fmt.Sprintf("写入需要 %s 或 %s 级别的令牌（当前 %s）", LevelReadWrite, LevelFull, level)
		}
		return ""
	}
	// A tool this extension does not know is held to the strictest level.
	if level != LevelFull {
		return fmt.Sprintf("工具 %s 需要 %s 级别的令牌（当前 %s）", tool, LevelFull, level)
	}
	return ""
}

func isRead(sql string) bool { return sqlrisk.Assess(sql).Level == sqlrisk.LevelRead }

// ddlVerbs are the statement starts that change structure rather than data.
var ddlVerbs = []string{"create", "alter", "drop", "truncate", "rename", "grant", "revoke", "comment"}

func isDDL(sql string) bool {
	words := strings.Fields(sqlrisk.StripLeadingComments(sql))
	if len(words) == 0 {
		return false
	}
	first := strings.ToLower(words[0])
	for _, v := range ddlVerbs {
		if strings.TrimSuffix(first, ";") == v {
			return true
		}
	}
	return false
}

func (s *Store) lookup(secret string) (Token, bool) {
	sum := hash(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.load() {
		if subtle.ConstantTimeCompare([]byte(t.SecretHash), []byte(sum)) == 1 {
			return t, true
		}
	}
	return Token{}, false
}

func (s *Store) touch(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.load()
	for i := range list {
		if list[i].ID == id {
			list[i].LastUsedAt = time.Now()
		}
	}
	_ = s.save(list)
}

func hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Store) audit(e AuditEntry) {
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	s.mu.Lock()
	old, _ := s.host.ReadFile(s.auditPath())
	s.mu.Unlock()
	_ = s.host.WriteFile(s.auditPath(), append(append(old, '\n'), b...))
}

// RecentAudit returns the last n audit entries, oldest first.
func (s *Store) RecentAudit(n int) []AuditEntry {
	b, err := s.host.ReadFile(s.auditPath())
	if err != nil {
		return []AuditEntry{}
	}
	var out []AuditEntry
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e AuditEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// Actions implements extension.SQLAction.
func (s *Store) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{
		{ID: "tokens", Title: "MCP 令牌"},
		{ID: "issue", Title: "签发 MCP 令牌"},
		{ID: "revoke", Title: "吊销 MCP 令牌"},
		{ID: "audit", Title: "MCP 审计日志"},
	}
}

// Run implements extension.SQLAction. "issue" takes a name and a level and
// returns the secret once; it is not kept and cannot be shown again.
func (s *Store) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	switch action {
	case "tokens":
		rows := [][]any{}
		for _, t := range s.load() {
			used := ""
			if !t.LastUsedAt.IsZero() {
				used = t.LastUsedAt.Format(time.RFC3339)
			}
			rows = append(rows, []any{t.ID, t.Name, t.Level, t.CreatedAt.Format(time.RFC3339), used})
		}
		return extension.Chunk{Columns: []string{"id", "name", "level", "createdAt", "lastUsedAt"}, Rows: rows}, nil
	case "issue":
		name := strings.TrimSpace(str(args["name"]))
		level := strings.ToLower(str(args["level"]))
		if name == "" || !levels[level] {
			return extension.Chunk{}, fmt.Errorf("签发令牌需要名称和级别（%s / %s / %s）", LevelReadOnly, LevelReadWrite, LevelFull)
		}
		var buf [32]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return extension.Chunk{}, err
		}
		secret := hex.EncodeToString(buf[:])
		id, err := newID()
		if err != nil {
			return extension.Chunk{}, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		list := append(s.load(), Token{ID: id, Name: name, Level: level, SecretHash: hash(secret), CreatedAt: time.Now()})
		if err := s.save(list); err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"id", "name", "level", "secret"}, Rows: [][]any{{id, name, level, secret}}}, nil
	case "revoke":
		id := str(args["id"])
		s.mu.Lock()
		defer s.mu.Unlock()
		list, kept := s.load(), []Token{}
		for _, t := range list {
			if t.ID != id {
				kept = append(kept, t)
			}
		}
		if len(kept) == len(list) {
			return extension.Chunk{}, fmt.Errorf("没有 id 为 %q 的令牌", id)
		}
		if err := s.save(kept); err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"revoked"}, Rows: [][]any{{id}}}, nil
	case "audit":
		limit := 100
		if n, ok := args["limit"].(float64); ok && n > 0 {
			limit = int(n)
		}
		rows := [][]any{}
		for _, e := range s.RecentAudit(limit) {
			rows = append(rows, []any{e.Time.Format(time.RFC3339), e.Name, e.Level, e.Tool, e.SQL, e.OK, e.Reason})
		}
		return extension.Chunk{Columns: []string{"ts", "token", "level", "tool", "sql", "ok", "reason"}, Rows: rows}, nil
	}
	return extension.Chunk{}, fmt.Errorf("mcp access: unknown action %q", action)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func newID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

func head(sql string) string {
	s := strings.Join(strings.Fields(sql), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}
