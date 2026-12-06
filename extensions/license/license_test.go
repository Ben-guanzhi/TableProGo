package license

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func newVerifier(t *testing.T) *Verifier {
	return New(fileHost{dir: t.TempDir()})
}

func issue(t *testing.T, lic Licence) (pub, priv, doc string) {
	t.Helper()
	pk, sk, err := Keygen()
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(lic, sk)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jsonMarshal(signed)
	return EncodeKey(pk), EncodeKey(sk), string(b)
}

var _ hostapi.PolicyEnforcer = (*Verifier)(nil)

func TestWithoutAKeyTheExtensionHasNoOpinion(t *testing.T) {
	v := newVerifier(t)
	d, ok := v.Check(context.Background(), hostapi.Policy{Capability: "license"})
	if !d.Allowed || ok {
		t.Errorf("no key configured: %+v ok=%v, want allow and no opinion", d, ok)
	}
}

func TestAValidLicenceIsRecognisedAndAnExpiredOneIsRefused(t *testing.T) {
	v := newVerifier(t)
	pub, _, doc := issue(t, Licence{Licensee: "Acme Ltd", Tier: "team", Features: []string{"export"}})
	chunk, err := v.Run(context.Background(), "install", map[string]any{"publicKey": pub, "license": doc, "required": true})
	if err != nil {
		t.Fatal(err)
	}
	if chunk.Rows[0][1] != true {
		t.Fatalf("install = %v, want valid", chunk.Rows)
	}
	s := v.Status()
	if !s.Valid || s.Licensee != "Acme Ltd" || s.Tier != "team" || len(s.Features) != 1 {
		t.Errorf("status = %+v", s)
	}
	if d, ok := v.Check(context.Background(), hostapi.Policy{Capability: "license"}); !ok || !d.Allowed {
		t.Errorf("a valid licence must be allowed: %+v", d)
	}

	pub2, _, expired := issue(t, Licence{Licensee: "Acme Ltd", Tier: "team", Expires: time.Now().Add(-time.Hour).Format(time.RFC3339)})
	if _, err := v.Run(context.Background(), "install", map[string]any{"publicKey": pub2, "license": expired, "required": true}); err != nil {
		t.Fatal(err)
	}
	d, ok := v.Check(context.Background(), hostapi.Policy{Capability: "license"})
	if !ok || d.Allowed || d.Reason == "" {
		t.Errorf("an expired licence with required=true must be denied with a reason: %+v", d)
	}
}

func TestATamperedLicenceDoesNotVerify(t *testing.T) {
	pub, _, doc := issue(t, Licence{Licensee: "Acme Ltd", Tier: "team"})
	doc = replaceOnce(doc, "Acme Ltd", "Evil Inc")
	v := newVerifier(t)
	if _, err := v.Run(context.Background(), "install", map[string]any{"publicKey": pub, "license": doc, "required": true}); err != nil {
		t.Fatal(err)
	}
	if s := v.Status(); s.Valid {
		t.Error("a licence whose text was changed verified")
	}
	// A genuine licence signed by a key that is not the installed one is refused.
	_, _, foreign := issue(t, Licence{Licensee: "Acme Ltd", Tier: "team"})
	if _, err := v.Run(context.Background(), "install", map[string]any{"publicKey": pub, "license": foreign, "required": true}); err != nil {
		t.Fatal(err)
	}
	if v.Status().Valid {
		t.Error("a licence signed by another key verified")
	}
}

func TestBadInputIsRefusedAndRemoveClearsTheGate(t *testing.T) {
	v := newVerifier(t)
	if _, err := v.Run(context.Background(), "install", map[string]any{"publicKey": "not base64!"}); err != ErrBadKey {
		t.Errorf("a bad key = %v, want ErrBadKey", err)
	}
	if _, err := v.Run(context.Background(), "bogus", nil); err == nil {
		t.Error("an unknown action must be refused")
	}
	pub, _, doc := issue(t, Licence{Licensee: "x", Tier: "y"})
	if _, err := v.Run(context.Background(), "install", map[string]any{"publicKey": pub, "license": doc, "required": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Run(context.Background(), "remove", nil); err != nil {
		t.Fatal(err)
	}
	if s := v.Status(); s.Valid || s.Required {
		t.Errorf("after remove = %+v, want the gate gone", s)
	}
	if d, _ := v.Check(context.Background(), hostapi.Policy{Capability: "license"}); !d.Allowed {
		t.Error("with the licence removed and required off, nothing is denied")
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func replaceOnce(s, old, new string) string { return strings.Replace(s, old, new, 1) }
