package sqlformat

import "github.com/Ben-guanzhi/TableProGo/extensions/hostapi"

// Built-in extension identity (manifest: builtin/manifests/sql-format.json).
const (
	ID           = "com.bengz.ext.sql-format"
	EntrypointID = "sql-format"
)

// Formatter is the extension object the host attaches under EntrypointID. The
// host reaches it through its own port interface (a Format method); this
// package only guarantees the method exists.
type Formatter struct{}

// New builds the extension. Formatting is pure, so the host is not consulted.
func New(hostapi.Host) *Formatter { return &Formatter{} }

// Format pretty-prints sql with the named preset. An unknown preset falls back
// to the default rather than failing the call.
func (f *Formatter) Format(preset, sql string) string {
	return FormatWith(sql, ParsePreset(preset))
}
