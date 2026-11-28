package manifest

import (
	"reflect"
	"testing"

	"github.com/asteby/metacore-kernel/manifest/v3"
)

func TestFromV3SharedDatasets(t *testing.T) {
	sets := []v3.SharedDataset{{Key: "catalog", Version: 2, Models: []string{"Product", "Category"}}}
	m := FromV3(&v3.Manifest{Tenancy: &v3.Tenancy{SharedDatasets: sets}})
	if !reflect.DeepEqual(m.SharedDatasets, sets) {
		t.Fatalf("projected datasets = %v, want %v", m.SharedDatasets, sets)
	}
}

func TestFromV3WholeAddonSharing(t *testing.T) {
	m := FromV3(&v3.Manifest{Tenancy: &v3.Tenancy{AddonSharing: &v3.AddonSharing{Version: 2}}})
	if m.AddonSharing == nil || m.AddonSharing.Version != 2 || len(m.SharedDatasets) != 0 {
		t.Fatalf("unexpected addon sharing projection: %+v", m.AddonSharing)
	}
}
