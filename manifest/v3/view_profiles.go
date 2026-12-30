package v3

// Reserved keys of Manifest.ViewProfiles. Every other key is open: a new kind
// of business needs no change in the kernel or the host.
const (
	// ViewProfileStandard is the base profile of an addon: it applies to every
	// organization, below the profile of its kind of business. It may move a
	// field one tap away but never turn it off.
	ViewProfileStandard = "standard"
	// ViewProfileComplete means "show everything, as without profiles". It
	// belongs to the host, so a manifest cannot declare it.
	ViewProfileComplete = "complete"
)

// Values of ViewSurface.Rest.
const (
	ViewRestMain      = "main"
	ViewRestSecondary = "secondary"
)

// ViewRelationPrefix names an embedded relation (embed: true) in the lists of
// a ViewSurface: "relation:<name>".
const ViewRelationPrefix = "relation:"

// ViewProfile says, for one kind of business, which fields of this addon's
// models are shown, which are one tap away and which are off.
//
//   - It is PRESENTATION only: it never deletes or clears data, never grants
//     access (permissions, visibility and hidden always win) and the DDL, write
//     and API planes ignore it.
//   - The kernel validates it (view_profiles_validate.go) and offers the shared
//     resolution (package viewprofile). The HOST picks the profile of each
//     organization, applies its overrides and serves the result.
//   - It fails open: a profile, model or field nobody knows is ignored.
type ViewProfile struct {
	// Label and Description are i18n keys of the addon, or plain text.
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	// Models is keyed by "<addon_key>.<ModelKey>": an own model, or one of
	// another addon that this manifest extends (then only the contributed
	// fields may be named, by their own name).
	Models map[string]ViewModel `json:"models"`
}

// ViewModel holds the blocks of one model, per surface. Within one document a
// surface takes a field from the first block that names it: table -> table, all;
// card -> card, table, all; form -> form, all; detail -> detail, form, all.
type ViewModel struct {
	All    *ViewSurface `json:"all,omitempty"`
	Table  *ViewSurface `json:"table,omitempty"`
	Card   *ViewSurface `json:"card,omitempty"`
	Form   *ViewSurface `json:"form,omitempty"`
	Detail *ViewSurface `json:"detail,omitempty"`
}

// ViewSurface is one block of field lists.
type ViewSurface struct {
	// Main fields are shown.
	Main []string `json:"main,omitempty"`
	// Secondary fields are one tap away.
	Secondary []string `json:"secondary,omitempty"`
	// Off fields are not offered to the organization on this surface.
	Off []string `json:"off,omitempty"`
	// Order lists the fields that go first, in this order; the others keep
	// their current one.
	Order []string `json:"order,omitempty"`
	// Rest is the level of the fields nobody names: "main" (default) or
	// "secondary". Never "off".
	Rest string `json:"rest,omitempty"`
}
