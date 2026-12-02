package capability

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestHostDocumentContractsAreRegistered(t *testing.T) {
	for _, key := range []string{DocumentsRender, DocumentsTemplateGet} {
		c, ok := Lookup(key)
		if !ok {
			t.Fatalf("%s not registered", key)
		}
		if !c.IsQuery() || c.Fanout() || c.PinRequired {
			t.Fatalf("%s: must be a one-provider query: %+v", key, c)
		}
		// A read: the Executor must NOT demand an idempotency_key (Idempotent
		// marks mutating queries in this registry).
		if c.Idempotent {
			t.Fatalf("%s: Idempotent would make every guest invent an idempotency_key for a read", key)
		}
		if c.MaxOutputBytes <= 0 || c.Timeout <= 0 {
			t.Fatalf("%s: needs a size cap and a deadline", key)
		}
		if !IsHostDocumentContract(key) {
			t.Fatalf("%s: not recognized as host implemented", key)
		}
	}
	if IsHostDocumentContract(DocumentsEnrich) || IsHostDocumentContract("documents.other") {
		t.Fatal("documents.enrich is provider implemented; only the two host keys are host implemented")
	}
	if DocumentsRenderTimeout != 30*time.Second {
		t.Fatalf("render deadline changed: %v", DocumentsRenderTimeout)
	}
}

func TestDocumentsRenderInput(t *testing.T) {
	c := Contracts[DocumentsRender]
	if got := strings.Join(c.Required, ","); got != "document_key,model,record_id" {
		t.Fatalf("required = %q", got)
	}
	good := map[string]any{"document_key": "quote", "model": "Quote", "record_id": "0b5e4c8e-2f7a-4d7e-9a43-6f2a3b1c9d10", "market": "mx", "locale": "es-MX"}
	if errs := c.CheckInput(good); len(errs) != 0 {
		t.Fatalf("valid input rejected: %v", errs)
	}
	// The organization is the host's, never the guest's: an extra field passes
	// through the open input, so the HOST must ignore it; the contract does not
	// declare one.
	if c.Has("organization_id") || c.Has("org_id") || c.Has("tenant_id") {
		t.Fatal("the contract must not carry an organization")
	}
	for name, mut := range map[string]func(map[string]any){
		"missing key":       func(m map[string]any) { delete(m, "document_key") },
		"missing record id": func(m map[string]any) { delete(m, "record_id") },
		"key not snake":     func(m map[string]any) { m["document_key"] = "../quote" },
		"id with path":      func(m map[string]any) { m["record_id"] = "1/../2" },
		"id too long":       func(m map[string]any) { m["record_id"] = strings.Repeat("a", 65) },
		"bad locale":        func(m map[string]any) { m["locale"] = "es MX" },
		"bad market":        func(m map[string]any) { m["market"] = "MX/../" },
		"record id number":  func(m map[string]any) { m["record_id"] = 5 },
	} {
		in := map[string]any{}
		for k, v := range good {
			in[k] = v
		}
		mut(in)
		if errs := c.CheckInput(in); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func renderOut(ct, name string, data []byte) []byte {
	b, _ := json.Marshal(map[string]any{"content_type": ct, "filename": name, "base64": base64.StdEncoding.EncodeToString(data)})
	return b
}

func TestDocumentsRenderOutput(t *testing.T) {
	c := Contracts[DocumentsRender]
	ok := renderOut(DocumentContentPDF, "quote-42.pdf", []byte("%PDF-1.7 body"))
	if errs := c.ValidateOutput(ok); len(errs) != 0 {
		t.Fatalf("valid output rejected: %v", errs)
	}
	if problems := c.CheckOutput(ok, time.Now()); len(problems) != 0 {
		t.Fatalf("CheckOutput: %v", problems)
	}
	if errs := c.ValidateOutput(renderOut(DocumentContentHTML, "msg.html", []byte("<p>x</p>"))); len(errs) != 0 {
		t.Fatalf("html rejected: %v", errs)
	}
	bad := map[string][]byte{
		"unknown type":     renderOut("application/zip", "a.zip", []byte("PK")),
		"path in filename": renderOut(DocumentContentHTML, "../etc/passwd", []byte("x")),
		"empty filename":   renderOut(DocumentContentHTML, "", []byte("x")),
		"missing base64":   []byte(`{"content_type":"text/html","filename":"a.html"}`),
		"not base64":       []byte(`{"content_type":"text/html","filename":"a.html","base64":"***"}`),
		"fake pdf":         renderOut(DocumentContentPDF, "a.pdf", []byte("<html>")),
		"empty document":   []byte(`{"content_type":"text/html","filename":"a.html","base64":""}`),
	}
	for name, raw := range bad {
		errs := c.ValidateOutput(raw)
		if len(errs) == 0 {
			errs = c.CheckOutput(raw, time.Now())
		}
		if len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	// The size cap is declared so the Executor refuses an oversized answer
	// before decoding it.
	if c.MaxOutputBytes != DocumentsRenderMaxOutputBytes {
		t.Fatalf("MaxOutputBytes = %d", c.MaxOutputBytes)
	}
}

func TestDocumentsTemplateGetContract(t *testing.T) {
	c := Contracts[DocumentsTemplateGet]
	if got := strings.Join(c.Required, ","); got != "document_key" {
		t.Fatalf("required = %q", got)
	}
	if errs := c.CheckInput(map[string]any{"document_key": "email_order", "channel": "email", "locale": "en"}); len(errs) != 0 {
		t.Fatalf("valid input rejected: %v", errs)
	}
	for _, in := range []map[string]any{
		{"channel": "email"},
		{"document_key": "x", "channel": "sms"},
		{"document_key": "X-1"},
	} {
		if errs := c.CheckInput(in); len(errs) == 0 {
			t.Errorf("accepted %v", in)
		}
	}
	good, _ := json.Marshal(map[string]any{
		"document_key": "email_order", "channel": "email", "format": DocumentTemplateBlocks,
		"content": `{"schema":"asteby-doc/v2"}`, "source": DocumentSourceOrganization, "etag": "abc",
		"x_note": "open output",
	})
	if errs := c.ValidateOutput(good); len(errs) != 0 {
		t.Fatalf("valid output rejected: %v", errs)
	}
	for name, raw := range map[string]string{
		"unknown format": `{"document_key":"a","channel":"email","format":"pdf","content":"x","source":"addon"}`,
		"unknown source": `{"document_key":"a","channel":"email","format":"html","content":"x","source":"hub"}`,
		"no content":     `{"document_key":"a","channel":"email","format":"html","source":"addon"}`,
	} {
		if errs := c.ValidateOutput([]byte(raw)); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if c.MaxOutputBytes != DocumentsTemplateMaxOutputBytes {
		t.Fatalf("MaxOutputBytes = %d", c.MaxOutputBytes)
	}
}

// Both contracts declare the error codes a host may report, and only those.
func TestHostDocumentErrorCodes(t *testing.T) {
	for _, key := range []string{DocumentsRender, DocumentsTemplateGet} {
		c := Contracts[key]
		has := map[string]bool{}
		for _, e := range c.Errors {
			has[e] = true
		}
		for _, want := range []string{ErrCodeInvalidInput, ErrCodeNotFound, ErrCodeDocumentNotAvailable} {
			if !has[want] {
				t.Errorf("%s does not declare %s", key, want)
			}
		}
	}
	if !contains(Contracts[DocumentsRender].Errors, ErrCodeRenderFailed) {
		t.Error("documents.render must declare render_failed")
	}
}

func TestServeHostDocumentGuardsTheHost(t *testing.T) {
	now := time.Now()
	in := func() map[string]any {
		return map[string]any{"document_key": "quote", "model": "Quote", "record_id": "42", "addon_key": "quotes"}
	}
	good := renderOut(DocumentContentHTML, "q.html", []byte("<p>x</p>"))
	served := 0
	serve := func(map[string]any) ([]byte, error) { served++; return good, nil }

	if out, err := ServeHostDocument(DocumentsRender, in(), now, serve); err != nil || string(out) != string(good) {
		t.Fatalf("valid call: %v", err)
	}
	// The organization (and who the call is for) is never the guest's to name.
	for _, k := range []string{"organization_id", "org_id", "tenant_id", "branch_id", "data_owner_id", "user_id", "buyer_id"} {
		before := served
		m := in()
		m[k] = "someone-else"
		if _, err := ServeHostDocument(DocumentsRender, m, now, serve); err == nil || served != before {
			t.Errorf("%s reached the host implementation (err=%v)", k, err)
		}
	}
	// Input is validated before the host runs: bad model key, bad addon key.
	for name, mut := range map[string]func(map[string]any){
		"model with path": func(m map[string]any) { m["model"] = "../Quote" },
		"bad addon":       func(m map[string]any) { m["addon_key"] = "Quotes/../x" },
		"no record":       func(m map[string]any) { delete(m, "record_id") },
	} {
		before := served
		m := in()
		mut(m)
		if _, err := ServeHostDocument(DocumentsRender, m, now, serve); err == nil || served != before {
			t.Errorf("%s: not refused before serving", name)
		}
	}
	// The host's own bugs do not reach the guest as valid answers.
	for name, bad := range map[string][]byte{
		"path filename": renderOut(DocumentContentHTML, "../x", []byte("x")),
		"not json":      []byte("nope"),
		"oversized":     renderOut(DocumentContentHTML, "q.html", make([]byte, DocumentsRenderMaxOutputBytes)),
	} {
		_, err := ServeHostDocument(DocumentsRender, in(), now, func(map[string]any) ([]byte, error) { return bad, nil })
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != "invalid_output" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ServeHostDocument(DocumentsEnrich, in(), now, serve); err == nil {
		t.Error("a provider-implemented contract must not be served by the host helper")
	}
}
