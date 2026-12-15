// Package blocks is the asteby-doc/v2 document schema: a configurable
// document described as a list of typed blocks (header, fields, lines,
// totals, qr, text, legal footer, spacer) instead of hand written HTML, with
// its validator and the compiler that turns it into a doctemplate template.
//
// The compiler is pure and deterministic: the same document and Selector give
// the same bytes. Everything the author wrote is HTML-escaped (and made
// unable to form a template token); everything that comes from the record is
// a doctemplate token, escaped when hydrated. The output has no script and no
// network reference: images are data: URIs or paths the host substitutes.
//
// Document shape (JSON):
//
//	{
//	  "schema": "asteby-doc/v2",
//	  "paper": "A4",                       // A4 | letter | ticket80
//	  "title": {"es": "Cotizacion", "en": "Quote"},
//	  "theme": {"accent": "#0f766e", "font": "sans"},
//	  "locales": ["es", "en"],             // optional allow-list
//	  "blocks": [
//	    {"type": "header", "show": ["name", "tax_id"]},
//	    {"type": "fields", "items": [{"label": {"es": "Folio", "en": "No."}, "path": "record.number"}]},
//	    {"type": "lines", "source": "line_items", "columns": [
//	      {"label": "Description", "path": "description"},
//	      {"label": "Amount", "path": "subtotal", "format": "money"}]},
//	    {"type": "totals", "rows": [{"label": "Total", "path": "record.total", "format": "money", "emphasis": true}]},
//	    {"type": "text", "text": "Valid 30 days", "when": {"market": ["mx"], "locale": ["en"]}},
//	    {"type": "legal_footer"}
//	  ]
//	}
//
// A user-visible string is an I18n: a literal ("Total"), an object of
// translations ({"es": "Total", "en": "Total"}) or a reference to the host's
// shared texts ({"t": "total"}, written as {{t.total}}).
package blocks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/asteby/metacore-kernel/translations"
)

// SchemaVersion is the value of the document's "schema" field.
const SchemaVersion = "asteby-doc/v2"

// Paper sizes (the same enum as DocumentDef.paper).
const (
	PaperA4       = "A4"
	PaperLetter   = "letter"
	PaperTicket80 = "ticket80"
)

// Block types.
const (
	TypeHeader      = "header"
	TypeFields      = "fields"
	TypeLines       = "lines"
	TypeTotals      = "totals"
	TypeQR          = "qr"
	TypeText        = "text"
	TypeLegalFooter = "legal_footer"
	TypeSpacer      = "spacer"
)

// Column and field formats.
const (
	FormatText     = "text"
	FormatMoney    = "money"
	FormatDate     = "date"
	FormatDateTime = "datetime"
)

// Bounds of a document. They keep a stored or uploaded document from becoming
// a resource problem; Validate reports every one it exceeds.
const (
	MaxDocBytes     = 256 << 10
	MaxBlocks       = 64
	MaxItems        = 64 // fields items per block
	MaxColumns      = 12 // lines columns per block
	MaxTotalsRows   = 24
	MaxTextRunes    = 4000
	MaxLabelRunes   = 200
	MaxI18nLangs    = 16
	MaxWhenValues   = 32
	MaxLocales      = 16
	MaxShowFields   = 16
	maxPathSegments = 4
)

// Doc is a parsed asteby-doc/v2 document.
type Doc struct {
	Schema  string   `json:"schema"`
	Paper   string   `json:"paper"`
	Title   I18n     `json:"title,omitzero"`
	Theme   *Theme   `json:"theme,omitempty"`
	Locales []string `json:"locales,omitempty"`
	Blocks  []Block  `json:"blocks"`
}

// Theme is the small, closed set of visual knobs: no free CSS.
type Theme struct {
	// Accent is a #RGB or #RRGGBB color.
	Accent string `json:"accent,omitempty"`
	// Font is a family class: sans | serif | mono.
	Font string `json:"font,omitempty"`
}

// When restricts a block to a market, a locale and/or a currency. Every
// non-empty list must contain the document's value; empty lists match all.
type When struct {
	Market   []string `json:"market,omitempty"`
	Locale   []string `json:"locale,omitempty"`
	Currency []string `json:"currency,omitempty"`
}

// Block is one element of a document. The concrete types are HeaderBlock,
// FieldsBlock, LinesBlock, TotalsBlock, QRBlock, TextBlock, LegalFooterBlock
// and SpacerBlock.
type Block interface {
	// BlockType is the "type" discriminator.
	BlockType() string
	condition() *When
}

// HeaderBlock prints the issuing company and the logo.
type HeaderBlock struct {
	Type string `json:"type"`
	When *When  `json:"when,omitempty"`
	// Logo shows brand.logo_url (default true).
	Logo *bool `json:"logo,omitempty"`
	// Show lists the company fields: name, legal_name, tax_id, address, phone,
	// email, website. Default: name, legal_name, tax_id, address, phone.
	Show []string `json:"show,omitempty"`
	// Title is an optional document title under the company.
	Title I18n `json:"title,omitzero"`
}

// Field is one label/value pair of a fields block.
type Field struct {
	Label  I18n   `json:"label"`
	Path   string `json:"path"`
	Format string `json:"format,omitempty"`
}

// FieldsBlock prints label/value pairs as an accessible table.
type FieldsBlock struct {
	Type  string  `json:"type"`
	When  *When   `json:"when,omitempty"`
	Items []Field `json:"items"`
	// Columns lays the pairs out in 1 (default) or 2 side by side tables.
	Columns int `json:"columns,omitempty"`
}

// Column is one column of a lines block.
type Column struct {
	Label  I18n   `json:"label"`
	Path   string `json:"path"` // field of the row (item.<path>)
	Format string `json:"format,omitempty"`
}

// LinesBlock prints a repeatable table of rows.
type LinesBlock struct {
	Type string `json:"type"`
	When *When  `json:"when,omitempty"`
	// Source is the named row set (default "line_items").
	Source  string   `json:"source,omitempty"`
	Caption I18n     `json:"caption,omitzero"`
	Columns []Column `json:"columns"`
}

// TotalsRow is one line of a totals block.
type TotalsRow struct {
	Label    I18n   `json:"label"`
	Path     string `json:"path"`
	Format   string `json:"format,omitempty"`
	Emphasis bool   `json:"emphasis,omitempty"`
}

// TotalsBlock prints the summary rows of a document.
type TotalsBlock struct {
	Type string      `json:"type"`
	When *When       `json:"when,omitempty"`
	Rows []TotalsRow `json:"rows"`
}

// QRBlock prints a QR image of a record field. The host supplies the encoder
// (doctemplate.Options.QR).
type QRBlock struct {
	Type    string `json:"type"`
	When    *When  `json:"when,omitempty"`
	Path    string `json:"path"` // record.<field>
	Caption I18n   `json:"caption,omitzero"`
}

// TextBlock prints a paragraph. Its text is I18n, and When lets one document
// carry a market- or language-specific clause.
type TextBlock struct {
	Type  string `json:"type"`
	When  *When  `json:"when,omitempty"`
	Text  I18n   `json:"text"`
	Style string `json:"style,omitempty"` // body (default) | small | heading
}

// LegalFooterBlock prints the legal identity of the issuer and an optional
// legal text.
type LegalFooterBlock struct {
	Type string   `json:"type"`
	When *When    `json:"when,omitempty"`
	Text I18n     `json:"text,omitzero"`
	Show []string `json:"show,omitempty"` // default: legal_name, tax_id, address
}

// SpacerBlock adds vertical space.
type SpacerBlock struct {
	Type string `json:"type"`
	When *When  `json:"when,omitempty"`
	Size string `json:"size,omitempty"` // sm | md (default) | lg
}

func (b *HeaderBlock) BlockType() string      { return TypeHeader }
func (b *FieldsBlock) BlockType() string      { return TypeFields }
func (b *LinesBlock) BlockType() string       { return TypeLines }
func (b *TotalsBlock) BlockType() string      { return TypeTotals }
func (b *QRBlock) BlockType() string          { return TypeQR }
func (b *TextBlock) BlockType() string        { return TypeText }
func (b *LegalFooterBlock) BlockType() string { return TypeLegalFooter }
func (b *SpacerBlock) BlockType() string      { return TypeSpacer }

func (b *HeaderBlock) condition() *When      { return b.When }
func (b *FieldsBlock) condition() *When      { return b.When }
func (b *LinesBlock) condition() *When       { return b.When }
func (b *TotalsBlock) condition() *When      { return b.When }
func (b *QRBlock) condition() *When          { return b.When }
func (b *TextBlock) condition() *When        { return b.When }
func (b *LegalFooterBlock) condition() *When { return b.When }
func (b *SpacerBlock) condition() *When      { return b.When }

// UnmarshalJSON decodes a block by its "type", strictly: a field that does not
// belong to the type is an error.
func (d *Doc) UnmarshalJSON(raw []byte) error {
	type plain struct {
		Schema  string            `json:"schema"`
		Paper   string            `json:"paper"`
		Title   I18n              `json:"title"`
		Theme   *Theme            `json:"theme"`
		Locales []string          `json:"locales"`
		Blocks  []json.RawMessage `json:"blocks"`
	}
	var p plain
	if err := strictDecode(raw, &p); err != nil {
		return err
	}
	d.Schema, d.Paper, d.Title, d.Theme, d.Locales = p.Schema, p.Paper, p.Title, p.Theme, p.Locales
	d.Blocks = make([]Block, 0, len(p.Blocks))
	for i, rb := range p.Blocks {
		b, err := decodeBlock(rb)
		if err != nil {
			return fmt.Errorf("blocks[%d]: %w", i, err)
		}
		d.Blocks = append(d.Blocks, b)
	}
	return nil
}

func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data after the JSON value")
	}
	return nil
}

func decodeBlock(raw json.RawMessage) (Block, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, err
	}
	var b Block
	switch head.Type {
	case TypeHeader:
		b = &HeaderBlock{}
	case TypeFields:
		b = &FieldsBlock{}
	case TypeLines:
		b = &LinesBlock{}
	case TypeTotals:
		b = &TotalsBlock{}
	case TypeQR:
		b = &QRBlock{}
	case TypeText:
		b = &TextBlock{}
	case TypeLegalFooter:
		b = &LegalFooterBlock{}
	case TypeSpacer:
		b = &SpacerBlock{}
	case "":
		return nil, fmt.Errorf("type is required")
	default:
		return nil, fmt.Errorf("unknown block type %q", head.Type)
	}
	if err := strictDecode(raw, b); err != nil {
		return nil, err
	}
	return b, nil
}

// MarshalJSON writes every block with its "type" discriminator, even when the
// block was built in code with an empty Type field.
func (d Doc) MarshalJSON() ([]byte, error) {
	blocks := make([]json.RawMessage, 0, len(d.Blocks))
	for _, b := range d.Blocks {
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		m["type"], _ = json.Marshal(b.BlockType())
		if raw, err = json.Marshal(m); err != nil {
			return nil, err
		}
		blocks = append(blocks, raw)
	}
	type plain struct {
		Schema  string            `json:"schema"`
		Paper   string            `json:"paper"`
		Title   *I18n             `json:"title,omitempty"`
		Theme   *Theme            `json:"theme,omitempty"`
		Locales []string          `json:"locales,omitempty"`
		Blocks  []json.RawMessage `json:"blocks"`
	}
	p := plain{Schema: d.Schema, Paper: d.Paper, Theme: d.Theme, Locales: d.Locales, Blocks: blocks}
	if !d.Title.IsZero() {
		p.Title = &d.Title
	}
	return json.Marshal(p)
}

// I18n is a user-visible string: a literal, a per-language object, or a
// reference to a shared host text.
type I18n struct {
	// Text is the literal form.
	Text string
	// Langs is the per-language form ({"es": "...", "en": "..."}); keys are
	// language tags, normalized with translations.Language when resolved.
	Langs map[string]string
	// Ref is the host shared text key ({"t": "total"}), written {{t.total}}.
	Ref string
}

// IsZero reports whether the value carries nothing (for omitempty).
func (i I18n) IsZero() bool { return i.Text == "" && len(i.Langs) == 0 && i.Ref == "" }

// UnmarshalJSON accepts a string or an object.
func (i *I18n) UnmarshalJSON(raw []byte) error {
	*i = I18n{}
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return nil
	}
	if t[0] == '"' {
		return json.Unmarshal(t, &i.Text)
	}
	var m map[string]string
	if err := json.Unmarshal(t, &m); err != nil {
		return fmt.Errorf("an i18n text is a string or an object of strings: %w", err)
	}
	if ref, ok := m["t"]; ok {
		if len(m) != 1 {
			return fmt.Errorf(`an i18n reference {"t": key} takes no other key`)
		}
		i.Ref = ref
		return nil
	}
	i.Langs = m
	return nil
}

// MarshalJSON writes the form the value was read in.
func (i I18n) MarshalJSON() ([]byte, error) {
	switch {
	case i.Ref != "":
		return json.Marshal(map[string]string{"t": i.Ref})
	case len(i.Langs) > 0:
		return json.Marshal(i.Langs)
	}
	return json.Marshal(i.Text)
}

// Resolve picks the text for lang: the object's entry for lang, then for
// fallback, then the literal, then the first language in alphabetical order
// (deterministic). ok is false for a reference or an empty value.
func (i I18n) Resolve(lang, fallback string) (text string, ok bool) {
	if len(i.Langs) > 0 {
		norm := make(map[string]string, len(i.Langs))
		keys := make([]string, 0, len(i.Langs))
		raw := make([]string, 0, len(i.Langs))
		for k := range i.Langs {
			raw = append(raw, k)
		}
		sort.Strings(raw) // two tags of one language ("es", "es-MX"): the first in this order wins, always
		for _, k := range raw {
			nk := translations.Language(k)
			if _, dup := norm[nk]; !dup {
				keys = append(keys, nk)
				norm[nk] = i.Langs[k]
			}
		}
		sort.Strings(keys)
		for _, want := range []string{translations.Language(lang), translations.Language(fallback)} {
			if want == "" {
				continue
			}
			if v, found := norm[want]; found {
				return v, true
			}
		}
		if i.Text != "" {
			return i.Text, true
		}
		return norm[keys[0]], true
	}
	if i.Text != "" {
		return i.Text, true
	}
	return "", false
}

// Parse decodes and VALIDATES a document. The error is a *ValidationError
// listing every problem.
func Parse(raw []byte) (*Doc, error) {
	if problems := Validate(raw); len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	var d Doc
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, &ValidationError{Problems: []string{err.Error()}}
	}
	return &d, nil
}

// ValidationError carries every problem of a document.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string {
	return "asteby-doc/v2: " + strings.Join(e.Problems, "; ")
}
