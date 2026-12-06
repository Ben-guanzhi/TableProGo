package servermetrics

import (
	"testing"

	"github.com/Ben-guanzhi/dbcore"
)

func TestEveryProbeIsARead(t *testing.T) {
	for i, p := range probes {
		if !dbcore.IsReadQuery(p.query) {
			t.Errorf("probe %d (%s/%s) is not classified as a read: %s", i, p.group, p.name, p.query)
		}
	}
}
