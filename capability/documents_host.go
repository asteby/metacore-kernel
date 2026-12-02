package capability

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

// Host-implemented document contracts. Like the payments ledger's
// (payments/ledger/host.go) they have NO provider addon: the host answers
// them itself, from its document engine and its stored templates. A guest
// calls them with the capability_query import like any capability, gated by
// its manifest grant (`capability:query documents.render`,
// `capability:query documents.template.get`, or `capability:query documents.*`
// once it needs both). The guest NEVER names an organization: the host binds
// the invocation's.
//
// documents.enrich is NOT host-implemented (a region pack provides it), which
// is why a host recognizes these two by IsHostDocumentContract and not by the
// "documents." prefix.
const (
	// DocumentsRender renders one document of a record to its final bytes
	// (PDF for print, HTML for email) in the organization of the invocation.
	DocumentsRender = "documents.render"
	// DocumentsTemplateGet returns the template an organization uses for a
	// document on a channel (its own correction, or the addon's default), so a
	// WASM addon that builds its own message can render it with the pure
	// doctemplate engine.
	DocumentsTemplateGet = "documents.template.get"
)

// Timeouts and size bounds of the host document contracts.
const (
	// DocumentsRenderTimeout covers loading the record, hydrating and the
	// HTML-to-PDF conversion.
	DocumentsRenderTimeout = 30 * time.Second
	// DocumentsTemplateGetTimeout is a read of a stored template.
	DocumentsTemplateGetTimeout = 5 * time.Second
	// DocumentsRenderMaxOutputBytes bounds the raw JSON answer of
	// documents.render, base64 included (about 12 MB of document).
	DocumentsRenderMaxOutputBytes = 16 << 20
	// DocumentsTemplateMaxOutputBytes bounds documents.template.get (a
	// template is at most 512 KiB by the doctemplate limit).
	DocumentsTemplateMaxOutputBytes = 1 << 20
	// DocumentsFilenameMaxLen bounds the filename a render returns.
	DocumentsFilenameMaxLen = 120
)

// Content types documents.render answers with.
const (
	DocumentContentPDF  = "application/pdf"
	DocumentContentHTML = "text/html"
)

// Template formats documents.template.get answers with.
const (
	// DocumentTemplateHTML: content is an HTML template with {{...}} tokens.
	DocumentTemplateHTML = "html"
	// DocumentTemplateBlocks: content is an asteby-doc/v2 JSON document.
	DocumentTemplateBlocks = "blocks"
)

// Where a stored template came from (documents.template.get "source").
const (
	// DocumentSourceAddon: the default shipped by the addon.
	DocumentSourceAddon = "addon"
	// DocumentSourceOrganization: the organization's own correction.
	DocumentSourceOrganization = "organization"
)

// Error codes the host reports for these contracts (NewCodedError).
const (
	// ErrCodeDocumentNotAvailable: the document exists but cannot be printed
	// for this record (requires_state or condition not met, or the channel is
	// not the document's).
	ErrCodeDocumentNotAvailable = "document_not_available"
	// ErrCodeRenderFailed: the render itself failed (bad template, conversion).
	ErrCodeRenderFailed = "render_failed"
)

var (
	documentKeyPattern = `^[a-z][a-z0-9_]*$`
	// record ids are uuids or short numeric/text keys; never a path or a query.
	documentRecordIDPattern = `^[A-Za-z0-9_-]{1,64}$`
	documentMarketPattern   = `^[a-z][a-z0-9_-]{0,31}$`
	documentLocalePattern   = `^[A-Za-z]{2,3}([-_][A-Za-z0-9]{2,8})*$`
	documentFilenameRe      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)
)

// hostDocumentKeys are the contracts the host answers itself.
var hostDocumentKeys = map[string]bool{DocumentsRender: true, DocumentsTemplateGet: true}

// IsHostDocumentContract reports whether key is a document contract the host
// implements (as opposed to documents.enrich, which a provider implements).
func IsHostDocumentContract(key string) bool { return hostDocumentKeys[key] }

func init() {
	for _, c := range hostDocumentContracts() {
		mustRegister(c)
	}
}

func patField(name string, t FieldType, required bool, pattern, doc string) Field {
	return Field{Name: name, Type: t, Required: required, Pattern: pattern, Doc: doc}
}

// hostDocumentContracts: both are read-only queries. Idempotent stays false on
// purpose: in this registry Idempotent marks a MUTATING query and makes the
// Executor demand an idempotency_key; rendering and reading a template change
// nothing and are naturally repeatable.
func hostDocumentContracts() []Contract {
	return []Contract{
		{
			Key: DocumentsRender, Kind: KindQuery, Cardinality: One, Timeout: DocumentsRenderTimeout,
			Doc: "render one document of a record (DocumentDef.key) to PDF or HTML for a market and language, in the organization of the call",
			Input: schema(
				patField("document_key", TypeString, true, documentKeyPattern, "DocumentDef.key of the document to render"),
				req("model", TypeString, "model key of the record (must be the document's model)"),
				patField("record_id", TypeString, true, documentRecordIDPattern, "id of the record to render"),
				patField("market", TypeString, false, documentMarketPattern, "market code the document is for (default: the record's market or the organization's)"),
				patField("locale", TypeString, false, documentLocalePattern, "BCP 47 language of the document (default: the market's)"),
			),
			Output: schema(
				Field{Name: "content_type", Type: TypeString, Required: true, Enum: []string{DocumentContentPDF, DocumentContentHTML}, Doc: "application/pdf for print, text/html for the email channel"},
				patField("filename", TypeString, true, `^[A-Za-z0-9._-]{1,120}$`, "safe download name, with extension"),
				req("base64", TypeString, "the document bytes, standard base64"),
			),
			MaxOutputBytes: DocumentsRenderMaxOutputBytes,
			CheckOutput:    checkDocumentsRenderOutput,
			Errors:         []string{ErrCodeInvalidInput, ErrCodeNotFound, ErrCodeDocumentNotAvailable, ErrCodeRenderFailed},
		},
		{
			Key: DocumentsTemplateGet, Kind: KindQuery, Cardinality: One, Timeout: DocumentsTemplateGetTimeout,
			Doc: "read the template an organization uses for a document on a channel (its own correction, else the addon's default)",
			Input: schema(
				patField("document_key", TypeString, true, documentKeyPattern, "DocumentDef.key of the document"),
				Field{Name: "channel", Type: TypeString, Enum: []string{"print", "email"}, Doc: "delivery channel (default: the document's own)"},
				patField("locale", TypeString, false, documentLocalePattern, "BCP 47 language; only informs which texts a blocks document resolves"),
				patField("market", TypeString, false, documentMarketPattern, "market code"),
			),
			Output: &Schema{Open: true, Fields: []Field{
				req("document_key", TypeString, "echo of the request"),
				Field{Name: "channel", Type: TypeString, Required: true, Enum: []string{"print", "email"}, Doc: "channel the template serves"},
				Field{Name: "format", Type: TypeString, Required: true, Enum: []string{DocumentTemplateHTML, DocumentTemplateBlocks}, Doc: "html: {{...}} template; blocks: asteby-doc/v2 JSON"},
				req("content", TypeString, "the template text"),
				Field{Name: "source", Type: TypeString, Required: true, Enum: []string{DocumentSourceAddon, DocumentSourceOrganization}, Doc: "addon default or the organization's correction"},
				opt("etag", TypeString, "changes whenever the template does"),
				opt("updated_at", TypeString, "RFC 3339, when the organization last changed it"),
				opt("locales", TypeArray, "languages the document has texts for"),
				opt("variables", TypeArray, "DocumentDef.variables of the document"),
			}},
			MaxOutputBytes: DocumentsTemplateMaxOutputBytes,
			Errors:         []string{ErrCodeInvalidInput, ErrCodeNotFound, ErrCodeDocumentNotAvailable},
		},
	}
}

// checkDocumentsRenderOutput validates what the schema cannot: the filename is
// not a path, the base64 really decodes, and the bytes agree with the type
// (a PDF starts with %PDF-). A consumer never sees an output that fails.
func checkDocumentsRenderOutput(raw []byte, _ time.Time) []string {
	var out struct {
		ContentType string `json:"content_type"`
		Filename    string `json:"filename"`
		Base64      string `json:"base64"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return []string{err.Error()}
	}
	var problems []string
	if !documentFilenameRe.MatchString(out.Filename) || out.Filename == "." || out.Filename == ".." {
		problems = append(problems, "filename: must be a plain file name")
	}
	if out.Base64 == "" {
		return append(problems, "base64: empty document")
	}
	data, err := base64.StdEncoding.DecodeString(out.Base64)
	if err != nil {
		return append(problems, fmt.Sprintf("base64: %v", err))
	}
	if out.ContentType == DocumentContentPDF && !(len(data) >= 5 && string(data[:5]) == "%PDF-") {
		problems = append(problems, "base64: content_type is application/pdf but the bytes are not a PDF")
	}
	return problems
}
