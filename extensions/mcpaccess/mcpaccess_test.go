package mcpaccess

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// fileHost is a DataPath with the two file methods the extension needs.
type fileHost struct {
	hostapi.Base
	dir string
}

func (h fileHost) DataPath(extensionID, name string) string {
	return filepath.Join(h.dir, extensionID, name)
}
func (h fileHost) WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
func (h fileHost) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func issue(t *testing.T, s *Store, name, level string) string {
	t.Helper()
	chunk, err := s.Run(context.Background(), "issue", map[string]any{"name": name, "level": level})
	if err != nil {
		t.Fatal(err)
	}
	return chunk.Rows[0][3].(string)
}

func check(t *testing.T, s *Store, token, tool, sql string) (allowed bool, reason string) {
	d, ok := s.Check(context.Background(), hostapi.Policy{
		Capability: "mcp.tool", Args: map[string]any{"token": token, "tool": tool, "sql": sql},
	})
	if !ok {
		t.Fatalf("the extension had no opinion for token %q", token)
	}
	return d.Allowed, d.Reason
}

var _ hostapi.PolicyEnforcer = (*Store)(nil)

func TestATokenIsHeldToItsLevel(t *testing.T) {
	s := New(fileHost{dir: t.TempDir()})
	ro := issue(t, s, "viewer", LevelReadOnly)
	rw := issue(t, s, "editor", LevelReadWrite)
	full := issue(t, s, "admin", LevelFull)

	cases := []struct {
		token, tool, sql string
		want             bool
	}{
		{ro, "list_tables", "", true},
		{ro, "query", "SELECT 1", true},
		{ro, "query", "DELETE FROM t", false},
		{ro, "execute", "UPDATE t SET a = 1 WHERE id = 2", false},
		{rw, "execute", "UPDATE t SET a = 1 WHERE id = 2", true},
		{rw, "execute", "DROP TABLE t", false},
		{rw, "execute", "/* hide it */ ALTER TABLE t ADD c INT", false},
		{full, "execute", "DROP TABLE t", true},
		{ro, "some_new_tool", "", false},
		{full, "some_new_tool", "", true},
	}
	for _, c := range cases {
		allowed, reason := check(t, s, c.token, c.tool, c.sql)
		if allowed != c.want || (allowed == false && reason == "") {
			t.Errorf("%s %s %q = %v (%s), want %v", c.token[:6], c.tool, c.sql, allowed, reason, c.want)
		}
	}
}

func TestNoTokenIsNoOpinionAndAnUnknownTokenIsRefused(t *testing.T) {
	s := New(fileHost{dir: t.TempDir()})
	d, ok := s.Check(context.Background(), hostapi.Policy{Capability: "mcp.tool", Args: map[string]any{"tool": "query"}})
	if ok || !d.Allowed {
		t.Errorf("a request without one of these tokens is governed by the host, so this extension has no opinion; got %+v %v", d, ok)
	}
	if d, _ := s.Check(context.Background(), hostapi.Policy{Capability: "ai"}); !d.Allowed {
		t.Error("another capability is none of this extension's business")
	}
	if allowed, reason := check(t, s, "forged", "list_tables", ""); allowed || reason == "" {
		t.Error("an unknown token was accepted")
	}
	audit := s.RecentAudit(0)
	if len(audit) != 1 || audit[0].OK || audit[0].Reason != "unknown token" {
		t.Errorf("audit = %+v", audit)
	}
}

func TestTheSecretIsNotKeptAndRevokingEndsIt(t *testing.T) {
	s := New(fileHost{dir: t.TempDir()})
	secret := issue(t, s, "viewer", LevelReadOnly)
	data, err := s.host.ReadFile(s.tokensPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || contains(string(data), secret) {
		t.Error("the token file holds the secret in clear text")
	}
	chunk, _ := s.Run(context.Background(), "tokens", nil)
	if len(chunk.Rows) != 1 || contains(rowText(chunk.Rows[0]), secret) {
		t.Errorf("the token list shows the secret: %v", chunk.Rows)
	}
	if allowed, _ := check(t, s, secret, "list_tables", ""); !allowed {
		t.Fatal("a freshly issued token was refused")
	}
	id := chunk.Rows[0][0].(string)
	if _, err := s.Run(context.Background(), "revoke", map[string]any{"id": id}); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := check(t, s, secret, "list_tables", ""); allowed {
		t.Error("a revoked token still works")
	}
	if _, err := s.Run(context.Background(), "revoke", map[string]any{"id": id}); err == nil {
		t.Error("revoking a token that is gone must be an error")
	}
}

func TestIssueValidatesItsInput(t *testing.T) {
	s := New(fileHost{dir: t.TempDir()})
	if _, err := s.Run(context.Background(), "issue", map[string]any{"name": "x", "level": "superuser"}); err == nil {
		t.Error("an unknown level must be refused")
	}
	if _, err := s.Run(context.Background(), "issue", map[string]any{"level": LevelReadOnly}); err == nil {
		t.Error("a token without a name must be refused")
	}
	if _, err := s.Run(context.Background(), "bogus", nil); err == nil {
		t.Error("an unknown action must be refused")
	}
	if isDDL("") {
		t.Error("no statement is not DDL")
	}
}

func contains(haystack, needle string) bool {
	return needle != "" && strings.Contains(haystack, needle)
}

func rowText(row []any) string {
	out := ""
	for _, v := range row {
		s, _ := v.(string)
		out += s + " "
	}
	return out
}
