// Package adminpolicy is the built-in "administrator policy" extension
// (db-dev's internal/admin): a machine-level settings file that IT drops on
// the computer, which tightens what the user may choose. User settings are
// still read and written as before; only the values in force are tightened,
// so personal preference and company control coexist.
//
// The file is JSON. Every field is optional; a zero value means "no rule".
//
//	{
//	  "forcePasscode":    true,
//	  "lockOnHide":       true,
//	  "minIdleLockMinutes": 15,
//	  "minSafeMode":      "blockNoWhere",
//	  "disableAI":        true,
//	  "disableCloud":     true,
//	  "disablePlugins":   true,
//	  "disableMCP":       true
//	}
//
// It lives in the machine-wide configuration directory: %PROGRAMDATA%\TableProGo
// on Windows, /Library/Application Support/TableProGo on macOS, /etc/tableprogo
// elsewhere. TABLEPRO_ADMIN_CONFIG overrides the path.
package adminpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/admin-policy.json).
const (
	ID           = "com.bengz.ext.admin-policy"
	EntrypointID = "admin-policy"
	fileName     = "config.json"
)

// envOverride lets a test — or an operator — point at another file.
const envOverride = "TABLEPRO_ADMIN_CONFIG"

// Config is the administrator's rules. Zero values mean "no rule".
type Config struct {
	// ForcePasscode requires a local passcode; the UI prompts for one.
	ForcePasscode bool `json:"forcePasscode"`
	// LockOnHide, when true, forces "lock as soon as the window is hidden".
	LockOnHide *bool `json:"lockOnHide"`
	// MinIdleLockMinutes is a lower bound for the idle lock.
	MinIdleLockMinutes int `json:"minIdleLockMinutes"`
	// MinSafeMode is a floor for the safe mode: off / confirmWrites /
	// confirmNoWhere / blockNoWhere.
	MinSafeMode string `json:"minSafeMode"`
	// The switches below turn a feature off for this machine.
	DisableAI      bool `json:"disableAI"`
	DisableCloud   bool `json:"disableCloud"`
	DisablePlugins bool `json:"disablePlugins"`
	DisableMCP     bool `json:"disableMCP"`
}

// Path returns where the administrator settings are looked for.
func Path() string {
	if p := strings.TrimSpace(os.Getenv(envOverride)); p != "" {
		return p
	}
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/TableProGo/config.json"
	case "windows":
		base := os.Getenv("PROGRAMDATA")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "TableProGo", "config.json")
	default:
		return "/etc/tableprogo/config.json"
	}
}

// safeRanks orders the safe modes from loosest to strictest.
var safeRanks = map[string]int{"": 0, "off": 0, "confirmwrites": 1, "confirmnowhere": 2, "blocknowhere": 3}

// safeModes spells each floor the way the host spells its setting.
var safeModes = map[string]string{"confirmwrites": "confirmWrites", "confirmnowhere": "confirmNoWhere", "blocknowhere": "blockNoWhere"}

func safeRank(level string) int { return safeRanks[strings.ToLower(strings.TrimSpace(level))] }

// Policy is the extension object.
type Policy struct {
	// path is read on every check, so an operator's change takes effect
	// without a restart. It is a field so a test can point it elsewhere.
	path string
}

// New builds the extension. It reads the file lazily: a missing file is an
// empty policy, never an error.
func New() *Policy { return &Policy{path: Path()} }

// Policies implements hostapi.PolicyEnforcer.
func (p *Policy) Policies() []string {
	return []string{"setting", "ai", "mcp", "plugins", "sync"}
}

// Load reads the administrator settings. The second result says whether a
// readable file was there; a damaged file counts as absent and is reported
// by Status rather than silently applied in part.
func (p *Policy) Load() (Config, bool) {
	b, err := os.ReadFile(p.path)
	if err != nil {
		return Config{}, false
	}
	var c Config
	if json.Unmarshal(b, &c) != nil {
		return Config{}, false
	}
	c.MinSafeMode = strings.ToLower(strings.TrimSpace(c.MinSafeMode))
	return c, true
}

// Status is what the settings screen shows: whether a policy is in force and
// which settings it locks.
func (p *Policy) Status() (present bool, locked []string) {
	c, ok := p.Load()
	if !ok {
		return false, nil
	}
	if c.MinSafeMode != "" {
		locked = append(locked, "safeMode")
	}
	if c.MinIdleLockMinutes > 0 {
		locked = append(locked, "idleLockMinutes")
	}
	if c.LockOnHide != nil && *c.LockOnHide {
		locked = append(locked, "lockOnHide")
	}
	return true, locked
}

// Check implements hostapi.PolicyEnforcer.
func (p *Policy) Check(_ context.Context, pol hostapi.Policy) (hostapi.PolicyDecision, bool) {
	c, ok := p.Load()
	if !ok {
		return hostapi.PolicyDecision{Allowed: true}, false
	}
	switch pol.Capability {
	case "setting":
		return p.setting(c, pol.Args)
	case "ai":
		if c.DisableAI {
			return deny("此机器的管理员已停用 AI 助手"), true
		}
	case "mcp":
		if c.DisableMCP {
			return deny("此机器的管理员已停用 MCP 服务"), true
		}
	case "plugins":
		if c.DisablePlugins {
			return deny("此机器的管理员已停用插件"), true
		}
	case "sync":
		if c.DisableCloud {
			return deny("此机器的管理员已停用工作区同步"), true
		}
	default:
		return hostapi.PolicyDecision{Allowed: true}, false
	}
	return hostapi.PolicyDecision{Allowed: true}, true
}

func deny(reason string) hostapi.PolicyDecision {
	return hostapi.PolicyDecision{Allowed: false, Reason: reason}
}

// setting applies the floors: the stricter of the user's choice and the
// administrator's minimum.
func (p *Policy) setting(c Config, args map[string]any) (hostapi.PolicyDecision, bool) {
	name, _ := args["name"].(string)
	switch name {
	case "safeMode":
		user, _ := args["value"].(string)
		if c.MinSafeMode == "" || safeRank(c.MinSafeMode) == 0 {
			return hostapi.PolicyDecision{Allowed: true}, false
		}
		if safeRank(c.MinSafeMode) > safeRank(user) {
			return hostapi.PolicyDecision{Allowed: true, Value: safeModes[c.MinSafeMode]}, true
		}
	case "idleLockMinutes":
		user, _ := toInt(args["value"])
		if c.MinIdleLockMinutes > user {
			return hostapi.PolicyDecision{Allowed: true, Value: c.MinIdleLockMinutes}, true
		}
	case "lockOnHide":
		if c.LockOnHide != nil && *c.LockOnHide {
			if on, _ := args["value"].(bool); !on {
				return hostapi.PolicyDecision{Allowed: true, Value: true}, true
			}
		}
	}
	return hostapi.PolicyDecision{Allowed: true}, false
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		return int(n), true
	}
	return 0, false
}

// Actions implements extension.SQLAction: the one action reports the policy.
func (p *Policy) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{{ID: "status", Title: "管理员策略状态"}}
}

// Run implements extension.SQLAction. "status" returns one row: whether a
// policy file is present and which settings it locks (comma-separated).
func (p *Policy) Run(ctx context.Context, action string, _ map[string]any) (extension.Chunk, error) {
	if action != "status" {
		return extension.Chunk{}, fmt.Errorf("admin policy: unknown action %q", action)
	}
	present, locked := p.Status()
	return extension.Chunk{
		Columns: []string{"present", "locked"},
		Rows:    [][]any{{present, strings.Join(locked, ",")}},
	}, nil
}
