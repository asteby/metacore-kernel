package blocks

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/asteby/metacore-kernel/translations"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

//go:embed schema/asteby-doc-v2.schema.json
var schemaBytes []byte

var compiledSchema *jsonschema.Schema

// printer renders the schema errors in English (the library needs one).
var printer = message.NewPrinter(language.English)

func init() {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaBytes))
	if err != nil {
		panic(fmt.Errorf("blocks: parse embedded schema: %w", err))
	}
	if err := c.AddResource("asteby-doc-v2.schema.json", doc); err != nil {
		panic(fmt.Errorf("blocks: add schema resource: %w", err))
	}
	s, err := c.Compile("asteby-doc-v2.schema.json")
	if err != nil {
		panic(fmt.Errorf("blocks: compile schema: %w", err))
	}
	compiledSchema = s
}

// SchemaJSON returns the asteby-doc/v2 JSON Schema (for tools, IDEs, docs).
func SchemaJSON() []byte { return append([]byte(nil), schemaBytes...) }

var (
	langTagRe  = regexp.MustCompile(`^[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})*$`)
	currencyRe = regexp.MustCompile(`^[A-Za-z]{3}$`)
	accentRe   = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	refKeyRe   = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+){0,3}$`)
	varPathRe  = regexp.MustCompile(`^(record|company|market|brand|org\.branding)(\.[a-z_][a-z0-9_]*){1,4}$`)
	rowPathRe  = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*){0,3}$`)
	sourceRe   = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	qrPathRe   = regexp.MustCompile(`^record\.[a-z_][a-z0-9_]*$`)
)

var (
	papers        = map[string]bool{PaperA4: true, PaperLetter: true, PaperTicket80: true}
	fonts         = map[string]bool{"sans": true, "serif": true, "mono": true}
	formats       = map[string]bool{FormatText: true, FormatMoney: true, FormatDate: true, FormatDateTime: true}
	companyFields = map[string]bool{"name": true, "legal_name": true, "tax_id": true, "address": true, "phone": true, "email": true, "website": true}
	textStyles    = map[string]bool{"body": true, "small": true, "heading": true}
	spacerSizes   = map[string]bool{"sm": true, "md": true, "lg": true}
)

// Validate checks a document against the JSON Schema and then against the
// rules the schema cannot express (duplicate languages after normalization,
// the size bounds on rune counts, ...). It returns every problem, empty when
// the document is valid. Both layers enforce the same rules (dual
// validation), so a problem is never accepted by one and rejected by the
// other.
func Validate(raw []byte) []string {
	if len(raw) > MaxDocBytes {
		return []string{fmt.Sprintf("document has %d bytes, the limit is %d", len(raw), MaxDocBytes)}
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return []string{"not valid JSON: " + err.Error()}
	}
	var problems []string
	if err := compiledSchema.Validate(inst); err != nil {
		problems = append(problems, schemaProblems(err)...)
	}
	var d Doc
	if err := json.Unmarshal(raw, &d); err != nil {
		if len(problems) == 0 {
			problems = append(problems, err.Error())
		}
		return problems
	}
	return append(problems, validateDoc(&d)...)
}

func schemaProblems(err error) []string {
	ve, ok := err.(*jsonschema.ValidationError)
	if !ok {
		return []string{err.Error()}
	}
	var out []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			loc := "/" + strings.Join(e.InstanceLocation, "/")
			out = append(out, fmt.Sprintf("%s: %s", loc, e.ErrorKind.LocalizedString(printer)))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	sort.Strings(out)
	if len(out) > 20 {
		out = append(out[:20], fmt.Sprintf("... and %d more", len(out)-20))
	}
	return out
}

// ValidateDoc runs the semantic checks on an already decoded document (the
// JSON Schema layer needs the JSON text; use Validate for that).
func ValidateDoc(d *Doc) []string { return validateDoc(d) }

func validateDoc(d *Doc) []string {
	var errs []string
	add := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }

	if d.Schema != SchemaVersion {
		add("schema must be %q, got %q", SchemaVersion, d.Schema)
	}
	if !papers[d.Paper] {
		add("paper %q is not one of A4|letter|ticket80", d.Paper)
	}
	errs = append(errs, checkI18n("title", d.Title, MaxTextRunes)...)
	if d.Theme != nil {
		if d.Theme.Accent != "" && !accentRe.MatchString(d.Theme.Accent) {
			add("theme.accent %q must be #RGB or #RRGGBB", d.Theme.Accent)
		}
		if d.Theme.Font != "" && !fonts[d.Theme.Font] {
			add("theme.font %q is not one of sans|serif|mono", d.Theme.Font)
		}
	}
	if len(d.Locales) > MaxLocales {
		add("locales has %d entries, the limit is %d", len(d.Locales), MaxLocales)
	}
	seenLang := map[string]bool{}
	for i, l := range d.Locales {
		if !langTagRe.MatchString(l) {
			add("locales[%d] %q is not a language tag", i, l)
			continue
		}
		n := strings.ToLower(l)
		if seenLang[n] {
			add("locales[%d] %q is duplicated", i, l)
		}
		seenLang[n] = true
	}
	if len(d.Blocks) == 0 {
		add("blocks must have at least one block")
	}
	if len(d.Blocks) > MaxBlocks {
		add("blocks has %d entries, the limit is %d", len(d.Blocks), MaxBlocks)
	}
	for i, b := range d.Blocks {
		where := fmt.Sprintf("blocks[%d](%s)", i, b.BlockType())
		errs = append(errs, checkWhen(where, b.condition())...)
		switch x := b.(type) {
		case *HeaderBlock:
			errs = append(errs, checkShow(where, x.Show)...)
			errs = append(errs, checkI18n(where+".title", x.Title, MaxTextRunes)...)
		case *FieldsBlock:
			if len(x.Items) == 0 || len(x.Items) > MaxItems {
				add("%s.items needs between 1 and %d entries", where, MaxItems)
			}
			if x.Columns != 0 && x.Columns != 1 && x.Columns != 2 {
				add("%s.columns must be 1 or 2", where)
			}
			for j, it := range x.Items {
				w := fmt.Sprintf("%s.items[%d]", where, j)
				errs = append(errs, checkRequiredI18n(w+".label", it.Label, MaxLabelRunes)...)
				if !varPathRe.MatchString(it.Path) {
					add("%s.path %q is not a variable path (record.x, company.x, market.x, brand.x, org.branding.x)", w, it.Path)
				}
				errs = append(errs, checkFormat(w, it.Format)...)
			}
		case *LinesBlock:
			if x.Source != "" && !sourceRe.MatchString(x.Source) {
				add("%s.source %q is not a row-set name", where, x.Source)
			}
			errs = append(errs, checkI18n(where+".caption", x.Caption, MaxLabelRunes)...)
			if len(x.Columns) == 0 || len(x.Columns) > MaxColumns {
				add("%s.columns needs between 1 and %d entries", where, MaxColumns)
			}
			for j, c := range x.Columns {
				w := fmt.Sprintf("%s.columns[%d]", where, j)
				errs = append(errs, checkRequiredI18n(w+".label", c.Label, MaxLabelRunes)...)
				if !rowPathRe.MatchString(c.Path) {
					add("%s.path %q is not a row field", w, c.Path)
				}
				errs = append(errs, checkFormat(w, c.Format)...)
			}
		case *TotalsBlock:
			if len(x.Rows) == 0 || len(x.Rows) > MaxTotalsRows {
				add("%s.rows needs between 1 and %d entries", where, MaxTotalsRows)
			}
			for j, r := range x.Rows {
				w := fmt.Sprintf("%s.rows[%d]", where, j)
				errs = append(errs, checkRequiredI18n(w+".label", r.Label, MaxLabelRunes)...)
				if !varPathRe.MatchString(r.Path) {
					add("%s.path %q is not a variable path", w, r.Path)
				}
				errs = append(errs, checkFormat(w, r.Format)...)
			}
		case *QRBlock:
			if !qrPathRe.MatchString(x.Path) {
				add("%s.path %q must be record.<field>", where, x.Path)
			}
			errs = append(errs, checkI18n(where+".caption", x.Caption, MaxLabelRunes)...)
		case *TextBlock:
			errs = append(errs, checkRequiredI18n(where+".text", x.Text, MaxTextRunes)...)
			if x.Style != "" && !textStyles[x.Style] {
				add("%s.style %q is not one of body|small|heading", where, x.Style)
			}
		case *LegalFooterBlock:
			errs = append(errs, checkI18n(where+".text", x.Text, MaxTextRunes)...)
			errs = append(errs, checkShow(where, x.Show)...)
		case *SpacerBlock:
			if x.Size != "" && !spacerSizes[x.Size] {
				add("%s.size %q is not one of sm|md|lg", where, x.Size)
			}
		}
	}
	return errs
}

func checkFormat(where, f string) []string {
	if f != "" && !formats[f] {
		return []string{fmt.Sprintf("%s.format %q is not one of text|money|date|datetime", where, f)}
	}
	return nil
}

func checkShow(where string, show []string) []string {
	var errs []string
	if len(show) > MaxShowFields {
		errs = append(errs, fmt.Sprintf("%s.show has %d entries, the limit is %d", where, len(show), MaxShowFields))
	}
	seen := map[string]bool{}
	for _, s := range show {
		if !companyFields[s] {
			errs = append(errs, fmt.Sprintf("%s.show %q is not one of name|legal_name|tax_id|address|phone|email|website", where, s))
		}
		if seen[s] {
			errs = append(errs, fmt.Sprintf("%s.show %q is duplicated", where, s))
		}
		seen[s] = true
	}
	return errs
}

func checkWhen(where string, w *When) []string {
	if w == nil {
		return nil
	}
	var errs []string
	lists := map[string][]string{"market": w.Market, "locale": w.Locale, "currency": w.Currency}
	for _, name := range []string{"market", "locale", "currency"} {
		vals := lists[name]
		if len(vals) > MaxWhenValues {
			errs = append(errs, fmt.Sprintf("%s.when.%s has %d entries, the limit is %d", where, name, len(vals), MaxWhenValues))
		}
		seen := map[string]bool{}
		for _, v := range vals {
			bad := v == "" || utf8.RuneCountInString(v) > 32
			if name == "locale" {
				bad = !langTagRe.MatchString(v)
			}
			if name == "currency" {
				bad = !currencyRe.MatchString(v)
			}
			if bad {
				errs = append(errs, fmt.Sprintf("%s.when.%s %q is not valid", where, name, v))
			}
			if seen[strings.ToLower(v)] {
				errs = append(errs, fmt.Sprintf("%s.when.%s %q is duplicated", where, name, v))
			}
			seen[strings.ToLower(v)] = true
		}
	}
	return errs
}

func checkRequiredI18n(where string, v I18n, maxRunes int) []string {
	if v.IsZero() {
		return []string{where + " is required"}
	}
	return checkI18n(where, v, maxRunes)
}

// checkI18n validates one text: a non-empty literal, 1..MaxI18nLangs
// languages with distinct normalized tags, or a reference key.
func checkI18n(where string, v I18n, maxRunes int) []string {
	if v.IsZero() {
		return nil
	}
	var errs []string
	if v.Ref != "" && !refKeyRe.MatchString(v.Ref) {
		errs = append(errs, fmt.Sprintf("%s: reference %q is not a text key", where, v.Ref))
	}
	if len(v.Langs) > MaxI18nLangs {
		errs = append(errs, fmt.Sprintf("%s has %d languages, the limit is %d", where, len(v.Langs), MaxI18nLangs))
	}
	seen := map[string]bool{}
	keys := make([]string, 0, len(v.Langs))
	for k := range v.Langs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		text := v.Langs[k]
		if !langTagRe.MatchString(k) {
			errs = append(errs, fmt.Sprintf("%s: %q is not a language tag", where, k))
		}
		n := translations.Language(k)
		if seen[n] {
			errs = append(errs, fmt.Sprintf("%s: language %q appears twice", where, n))
		}
		seen[n] = true
		if text == "" {
			errs = append(errs, fmt.Sprintf("%s[%s] is empty", where, k))
		}
		if utf8.RuneCountInString(text) > maxRunes {
			errs = append(errs, fmt.Sprintf("%s[%s] is longer than %d characters", where, k, maxRunes))
		}
	}
	if utf8.RuneCountInString(v.Text) > maxRunes {
		errs = append(errs, fmt.Sprintf("%s is longer than %d characters", where, maxRunes))
	}
	return errs
}
