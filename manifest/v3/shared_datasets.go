package v3

import (
	"fmt"
	"slices"
	"strings"
)

// Dataset membership is explicit. A model can resolve to only one owner.
// Composed child records follow the parent in both directions.
func validateSharedDatasets(m *Manifest) []string {
	if m.Tenancy == nil {
		return nil
	}
	groups := m.Tenancy.SharedDatasets
	whole := m.Tenancy.AddonSharing
	if whole != nil {
		if m.Kind != KindAddon || whole.Version < 1 || len(m.Models) == 0 {
			return []string{"tenancy.addon_sharing requires an Addon, a positive contract version and at least one model"}
		}
		if len(groups) > 0 {
			return []string{"tenancy.addon_sharing and tenancy.shared_datasets cannot declare competing owners"}
		}
		group := SharedDataset{Key: m.Metadata.Key, Version: whole.Version}
		for _, model := range m.Models {
			group.Models = append(group.Models, model.Key)
		}
		groups = []SharedDataset{group}
	}
	if len(groups) == 0 {
		return nil
	}
	if m.Kind != KindAddon {
		return []string{"tenancy.shared_datasets requires kind Addon"}
	}
	models := make(map[string]Model, len(m.Models))
	for _, model := range m.Models {
		models[model.Key] = model
	}
	var errs []string
	keys := map[string]bool{}
	owner := map[string]string{}
	for _, d := range groups {
		if keys[d.Key] {
			errs = append(errs, fmt.Sprintf("duplicate shared dataset %q", d.Key))
		}
		keys[d.Key] = true
		for _, key := range d.Models {
			model, ok := models[key]
			switch {
			case !ok:
				errs = append(errs, fmt.Sprintf("shared dataset %q references unknown model %q", d.Key, key))
			case model.Scope == ScopeMerchant || model.Scope == ScopeGroup:
				errs = append(errs, fmt.Sprintf("model %q with scope %q cannot be shared between branches", key, model.Scope))
			case whole != nil && !slices.ContainsFunc(model.Columns, func(c Column) bool { return c.Name == "data_owner_id" && c.Protected }):
				errs = append(errs, fmt.Sprintf("addon_sharing: model %q must protect data_owner_id from generic writes", key))
			case !slices.ContainsFunc(model.Columns, func(c Column) bool { return c.Name == "data_owner_id" && c.Type == "uuid" && c.Readonly }):
				errs = append(errs, fmt.Sprintf("model %q in shared dataset %q requires a readonly uuid data_owner_id", key, d.Key))
			case owner[key] != "":
				errs = append(errs, fmt.Sprintf("model %q occurs in multiple shared datasets", key))
			default:
				owner[key] = d.Key
			}
		}
	}
	for _, model := range m.Models {
		// A shared record cannot point into the private rows of whichever
		// branch created it. Local records may refer to a shared master.
		if dataset, shared := owner[model.Key]; shared {
			for _, fk := range model.ForeignKeys {
				target := strings.TrimPrefix(fk.References.Model, m.Metadata.Key+".")
				if owner[target] != dataset {
					errs = append(errs, fmt.Sprintf("shared model %q references %q outside its dataset %q", model.Key, fk.References.Model, dataset))
				}
			}
			if model.Extends != "" {
				target := strings.TrimPrefix(model.Extends, m.Metadata.Key+".")
				if owner[target] != dataset {
					errs = append(errs, fmt.Sprintf("shared extension %q must have the same dataset as %q", model.Key, model.Extends))
				}
			}
		}
		for _, rel := range model.Relations {
			child := strings.TrimPrefix(rel.Through, m.Metadata.Key+".")
			if whole != nil && (rel.Addon != "" && rel.Addon != m.Metadata.Key || owner[child] == "") {
				errs = append(errs, fmt.Sprintf("addon_sharing: child %q of %q must belong to the same addon", rel.Through, model.Key))
			}
			if rel.Embed && owner[model.Key] != owner[child] {
				errs = append(errs, fmt.Sprintf("composed models %q and %q must have the same shared dataset", model.Key, rel.Through))
			}
		}
	}
	return errs
}
