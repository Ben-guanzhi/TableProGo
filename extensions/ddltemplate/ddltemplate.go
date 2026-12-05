// Package ddltemplate is the built-in "DDL viewer" extension: the starter DDL
// the new-table editor opens with. The dialects live in the kernel
// (dbcore/sqltext.CreateTableTemplate); this package only carries the host
// seam, so the host can switch the feature off without touching the kernel.
package ddltemplate

import (
	tableprosql "github.com/Ben-guanzhi/dbcore/sqltext"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/ddl-viewer.json).
const (
	ID           = "com.bengz.ext.ddl-viewer"
	EntrypointID = "ddl-template"
)

// Viewer is the extension object the host attaches under EntrypointID.
type Viewer struct{}

// New builds the extension. Rendering is pure, so the host is not consulted.
func New(hostapi.Host) *Viewer { return &Viewer{} }

// CreateTableTemplate renders the starter DDL for a new table in the given
// engine and schema.
func (v *Viewer) CreateTableTemplate(dbType, schema string) string {
	return tableprosql.CreateTableTemplate(dbType, schema)
}
