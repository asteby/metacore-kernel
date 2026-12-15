package doctemplate

import (
	"math"
	"regexp"
	"time"
)

// SafeHTML is a value the HOST has already sanitized: Hydrate writes it
// without escaping. Templates cannot create one, only code that builds the
// Context can, which keeps "who may emit raw HTML" out of reach of template
// authors (including organization admins editing a template in a UI).
type SafeHTML string

// Context is the hydration context of one document render. The first five
// fields are the legacy Ops DocumentData one for one.
type Context struct {
	// Record is the primary record ({{record.<col>}}).
	Record map[string]any `json:"record,omitempty"`
	// Branding feeds {{org.branding.<field>}}.
	Branding map[string]string `json:"branding,omitempty"`
	// LineItems are the rows of {{#line_items}} and the bare {{line_items}}.
	LineItems []map[string]any `json:"line_items,omitempty"`
	// Blocks are NAMED row sets for {{#<name>}}..{{/<name>}}; "line_items" is
	// taken from LineItems when absent here.
	Blocks map[string][]map[string]any `json:"blocks,omitempty"`
	// Now is {{now}} ("2006-01-02 15:04" in its own zone).
	Now time.Time `json:"now"`

	// Locale is the active BCP 47 locale ("es-MX"). Its language picks the
	// translation and, with its country, the number/date style and the
	// currency symbol. Empty = DefaultLocale, then "en".
	Locale string `json:"locale,omitempty"`
	// DefaultLocale is the market default language: the fallback of
	// {{t.<key>}} and of formatting when Locale is empty.
	DefaultLocale string `json:"default_locale,omitempty"`
	// CurrencyCode is the currency of the DOCUMENT (ISO 4217). Nothing is ever
	// converted. Empty = Record["currency_code"].
	CurrencyCode string `json:"currency_code,omitempty"`
	// TimeZone is the IANA zone dates are shown in. Empty = "UTC".
	TimeZone string `json:"time_zone,omitempty"`
	// Translations has the shape of the translations package bag:
	// {"<lang>": {"<key>": "<text>"}}. Language keys are normalized with
	// translations.Language.
	Translations map[string]map[string]string `json:"translations,omitempty"`
	// Company is the issuing legal entity ({{company.<path>}}): name,
	// legal_name, tax_id, address, phone, email, website...
	Company map[string]any `json:"company,omitempty"`
	// Market is the market of the document ({{market.<path>}}): code, country...
	Market map[string]any `json:"market,omitempty"`
	// Brand is the visual identity ({{brand.<path>}}): logo_url, colors...
	Brand map[string]any `json:"brand,omitempty"`
}

// Partials is the registry of named templates {{> name}} expands. Names are
// snake_case identifiers. A partial sees the same Context as its caller.
type Partials map[string]string

// partialNameRe is the shape of a partial name.
var partialNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Validate checks every name and bounds the size of every partial with the
// default limits.
func (p Partials) Validate() error {
	for name, body := range p {
		if !partialNameRe.MatchString(name) {
			return newErr(CodePartialInvalid, "name %q is not snake_case", name)
		}
		if len(body) > DefaultMaxTemplateBytes {
			return newErr(CodeTemplateTooLarge, "partial %q has %d bytes", name, len(body))
		}
	}
	return nil
}

// Limits bound the work one Hydrate may do. A zero field takes its default; a
// NEGATIVE field turns that bound off (a host that trusts its templates, for
// example for very long statements). The output budget is shared by the whole
// render: blocks, rows, tokens and partials all count against MaxOutputBytes
// as they are produced.
type Limits struct {
	MaxTemplateBytes     int `json:"max_template_bytes,omitempty"`     // template and each partial (default 512 KiB)
	MaxOutputBytes       int `json:"max_output_bytes,omitempty"`       // result (default 8 MiB)
	MaxPartialDepth      int `json:"max_partial_depth,omitempty"`      // nesting of {{> x}} inside partials (default 8)
	MaxPartialExpansions int `json:"max_partial_expansions,omitempty"` // total {{> x}} expansions (default 256)
	MaxRowsPerBlock      int `json:"max_rows_per_block,omitempty"`     // rows of one {{#name}} block (default 10000)
	MaxSectionDepth      int `json:"max_section_depth,omitempty"`      // nesting of sections over variables (default 32)
	MaxQRCodes           int `json:"max_qr_codes,omitempty"`           // distinct {{qr.record.x}} payloads encoded (default 32)
}

// Default limits.
const (
	DefaultMaxTemplateBytes     = 512 << 10
	DefaultMaxOutputBytes       = 8 << 20
	DefaultMaxPartialDepth      = 8
	DefaultMaxPartialExpansions = 256
	DefaultMaxRowsPerBlock      = 100000
	DefaultMaxQRCodes           = 32
	DefaultMaxSectionDepth      = 32
)

func (l Limits) withDefaults() Limits {
	l.MaxTemplateBytes = limit(l.MaxTemplateBytes, DefaultMaxTemplateBytes)
	l.MaxOutputBytes = limit(l.MaxOutputBytes, DefaultMaxOutputBytes)
	l.MaxPartialDepth = limit(l.MaxPartialDepth, DefaultMaxPartialDepth)
	l.MaxPartialExpansions = limit(l.MaxPartialExpansions, DefaultMaxPartialExpansions)
	l.MaxRowsPerBlock = limit(l.MaxRowsPerBlock, DefaultMaxRowsPerBlock)
	l.MaxSectionDepth = limit(l.MaxSectionDepth, DefaultMaxSectionDepth)
	l.MaxQRCodes = limit(l.MaxQRCodes, DefaultMaxQRCodes)
	return l
}

// limit: 0 takes the default, a negative value turns that bound off.
func limit(v, def int) int {
	switch {
	case v == 0:
		return def
	case v < 0:
		return math.MaxInt
	}
	return v
}

// Options is the host policy of one Hydrate. The zero value is the legacy,
// lenient behavior.
type Options struct {
	// QR encodes the payload of {{qr.record.<field>}} as an image data: URI.
	// The kernel carries no encoder (the host owns the dependency); nil makes
	// the token expand to nothing.
	QR func(payload string) string
	// Partials is the registry for {{> name}}.
	Partials Partials
	// Strict turns what lenient mode silently drops into errors: unknown
	// partials, missing translations, values that do not format, unsafe URLs
	// and unbalanced sections.
	Strict bool
	// NestedPaths lets the plain tokens {{record.a.b}} and {{item.a.b}} walk
	// nested objects (legacy: the whole "a.b" is one column name). Variables
	// of the new namespaces, fmt.* and sections always walk.
	NestedPaths bool
	// URLSchemes are the extra schemes {{url <path>}} accepts, beyond relative
	// paths and data:image/* (for example "https"). Default: none, so a
	// document makes no network request.
	URLSchemes []string
	// Limits bound the work; zero fields take the defaults.
	Limits Limits
	// OnWarning receives the lenient-mode findings (optional).
	OnWarning func(Warning)
}
