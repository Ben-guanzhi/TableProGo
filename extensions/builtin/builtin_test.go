package builtin

import (
	"testing"

	"github.com/Ben-guanzhi/workspace-spec/gen/go/spec"
)

// Every shipped manifest is loaded the way registration loads it: through the
// workspace-spec schema and against the definition table. A manifest that
// drifts from either fails here, not at first use in the application.
func TestEveryManifestMatchesContractAndTable(t *testing.T) {
	ids := map[string]bool{}
	for _, def := range All {
		m, err := readManifest(def)
		if err != nil {
			t.Errorf("%s: %v", def.ID, err)
			continue
		}
		ids[def.ID] = true
		if m.Kind != spec.EXTENSION_KIND_EXTENSION || m.Spec.Runtime != spec.EXTENSION_RUNTIME_INPROC {
			t.Errorf("%s: built-ins must be kind=extension runtime=inproc, got %s/%s", def.ID, m.Kind, m.Spec.Runtime)
		}
		if m.Spec.Uninstall.DataPolicy == spec.DATA_POLICY_UNSPECIFIED {
			t.Errorf("%s: uninstall.dataPolicy is not set", def.ID)
		}
	}
	if len(ids) != len(All) {
		t.Errorf("%d definitions but %d distinct ids", len(All), len(ids))
	}
}
