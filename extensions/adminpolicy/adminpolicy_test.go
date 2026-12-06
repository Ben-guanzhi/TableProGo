package adminpolicy

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// withConfig points the policy at a file with the given body.
func withConfig(t *testing.T, body string) *Policy {
	t.Helper()
	p := &Policy{path: filepath.Join(t.TempDir(), "config.json")}
	if body != "" {
		if err := os.WriteFile(p.path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestNoFileMeansNoOpinion(t *testing.T) {
	p := withConfig(t, "")
	d, ok := p.Check(context.Background(), hostapi.Policy{Capability: "ai"})
	if ok || !d.Allowed {
		t.Errorf("without a policy file the extension must have no opinion and allow, got %+v ok=%v", d, ok)
	}
	if present, _ := p.Status(); present {
		t.Error("Status reports a policy that is not there")
	}
	// A damaged file is not a policy either: half-read rules must not apply.
	broken := withConfig(t, `{"disableAI": tru`)
	if _, ok := broken.Check(context.Background(), hostapi.Policy{Capability: "ai"}); ok {
		t.Error("a damaged file must count as absent")
	}
}

func TestSwitchesDenyTheirCapability(t *testing.T) {
	p := withConfig(t, `{"disableAI": true, "disableMCP": true, "disablePlugins": true, "disableCloud": true}`)
	for _, capability := range []string{"ai", "mcp", "plugins", "sync"} {
		d, ok := p.Check(context.Background(), hostapi.Policy{Capability: capability})
		if !ok || d.Allowed || d.Reason == "" {
			t.Errorf("%s = %+v ok=%v, want a denial with a reason", capability, d, ok)
		}
	}
	// A capability the file says nothing about is allowed.
	if d, ok := p.Check(context.Background(), hostapi.Policy{Capability: "setting", Args: map[string]any{"name": "safeMode", "value": "off"}}); ok {
		t.Errorf("a file without a floor must not replace the setting: %+v ok=%v", d, ok)
	}
	if _, ok := p.Check(context.Background(), hostapi.Policy{Capability: "something.else"}); ok {
		t.Error("an unknown capability is none of this extension's business")
	}
}

func TestFloorsTakeTheStricterChoice(t *testing.T) {
	p := withConfig(t, `{"minSafeMode": "confirmNoWhere", "minIdleLockMinutes": 15, "lockOnHide": true}`)
	ctx := context.Background()
	cases := []struct {
		args map[string]any
		want any
	}{
		{map[string]any{"name": "safeMode", "value": "off"}, "confirmNoWhere"},
		{map[string]any{"name": "safeMode", "value": "confirmWrites"}, "confirmNoWhere"},
		{map[string]any{"name": "safeMode", "value": "blockNoWhere"}, nil}, // already stricter: untouched
		{map[string]any{"name": "idleLockMinutes", "value": 0}, 15},        // off is raised
		{map[string]any{"name": "idleLockMinutes", "value": 60}, nil},
		{map[string]any{"name": "lockOnHide", "value": false}, true},
		{map[string]any{"name": "lockOnHide", "value": true}, nil},
	}
	for _, c := range cases {
		d, ok := p.Check(ctx, hostapi.Policy{Capability: "setting", Args: c.args})
		if !d.Allowed {
			t.Errorf("%v denied: a floor replaces, it never blocks", c.args)
		}
		switch {
		case c.want == nil && ok:
			t.Errorf("%v replaced the user's value with %v", c.args, d.Value)
		case c.want != nil && (!ok || d.Value != c.want):
			t.Errorf("%v = %v ok=%v, want %v", c.args, d.Value, ok, c.want)
		}
	}
	if present, locked := p.Status(); !present || len(locked) != 3 {
		t.Errorf("Status = %v %v, want three locked settings", present, locked)
	}
}

func TestAChangeToTheFileTakesEffectWithoutRestart(t *testing.T) {
	p := withConfig(t, `{}`)
	if d, ok := p.Check(context.Background(), hostapi.Policy{Capability: "ai"}); !ok || !d.Allowed {
		t.Fatalf("an empty file allows everything: %+v %v", d, ok)
	}
	if err := os.WriteFile(p.path, []byte(`{"disableAI": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, _ := p.Check(context.Background(), hostapi.Policy{Capability: "ai"}); d.Allowed {
		t.Error("the new rule was not picked up")
	}
}

func TestPathHonoursTheEnvironmentOverride(t *testing.T) {
	t.Setenv(envOverride, filepath.Join(t.TempDir(), "elsewhere.json"))
	if Path() != os.Getenv(envOverride) {
		t.Errorf("Path = %q", Path())
	}
}
