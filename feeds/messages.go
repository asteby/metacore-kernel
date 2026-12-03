package feeds

import (
	"context"
	"embed"
	"errors"
	"strings"
	"sync"

	"github.com/asteby/metacore-kernel/i18n"
)

// Params holds interpolation parameters for a localized Message.
type Params map[string]any

// Message is a localizable message identified by a stable Code.
type Message struct {
	Code   Code   `json:"code"`
	Params Params `json:"params,omitempty"`
}

func msg(code Code, kv ...any) Message {
	m := Message{Code: code}
	if len(kv) > 1 {
		m.Params = Params{}
		for i := 0; i+1 < len(kv); i += 2 {
			k, ok := kv[i].(string)
			if !ok {
				continue
			}
			switch v := kv[i+1].(type) {
			case *Error:
				m.Params[k] = v.Message
			case error:
				m.Params[k] = v.Error()
			default:
				m.Params[k] = v
			}
		}
	}
	return m
}

// Text renders the message in lang (falling back to DefaultLanguage / en).
func (m Message) Text(lang string) string { return renderCode(Messages(), lang, m.Code, m.Params) }

// Localize renders the message in the language stored in ctx.
func (m Message) Localize(ctx context.Context) string {
	return m.Text(i18n.LanguageFromContext(ctx))
}

// String renders the message in DefaultLanguage.
func (m Message) String() string { return m.Text("") }

// Error is a structured feeds engine error with a stable Code.
type Error struct {
	Message
	Cause error `json:"-"`
}

func newErr(code Code, kv ...any) *Error { return &Error{Message: msg(code, kv...)} }

func wrapErr(cause error, code Code, kv ...any) *Error {
	return &Error{Message: msg(code, kv...), Cause: cause}
}

func (e *Error) Error() string { return e.text("") }

func (e *Error) text(lang string) string {
	var b strings.Builder
	b.WriteString(e.Message.Text(lang))
	if e.Cause != nil {
		b.WriteString(": ")
		b.WriteString(localizeErr(lang, e.Cause))
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Cause }

// Is compares errors by their stable Code so sentinel errors work with errors.Is.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Sentinel errors for common conditions.
var (
	ErrRunNotFound        = newErr(CodeRunNotFound)
	ErrRunNotInReview     = newErr(CodeRunNotInReview)
	ErrArtifactStale      = newErr(CodeArtifactStale)
	ErrCaptorNotFound     = newErr(CodeCaptorNotFound)
	ErrSinkNotFound       = newErr(CodeSinkNotFound)
	ErrProfileNotFound    = newErr(CodeProfileNotFound)
	ErrNumbersUnsupported = newErr(CodeNumbersUnsupported)
)

// ErrorCode returns the first feeds Code in err's chain ("" if none).
func ErrorCode(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// Localize renders err in the language stored in ctx.
func Localize(ctx context.Context, err error) string {
	return localizeErr(i18n.LanguageFromContext(ctx), err)
}

func localizeErr(lang string, err error) string {
	if err == nil {
		return ""
	}
	if e, ok := err.(*Error); ok {
		return e.text(lang)
	}
	return err.Error()
}

//go:embed locales/*.json
var localeFS embed.FS

var (
	catalogOnce sync.Once
	catalog     *i18n.Catalog
)

// DefaultLanguage is the fallback language for Error() and String().
const DefaultLanguage = "es"

// Messages returns the embedded i18n catalog for feeds (es and en).
func Messages() *i18n.Catalog {
	catalogOnce.Do(func() {
		c, err := i18n.LoadCatalogFS(localeFS, "locales/*.json")
		if err != nil {
			panic("feeds: locales: " + err.Error())
		}
		catalog = c.WithFallback(DefaultLanguage, "en")
	})
	return catalog
}

func renderCode(c *i18n.Catalog, lang string, code Code, p Params) string {
	t, ok := c.Lookup(lang, string(code))
	if !ok {
		return string(code)
	}
	if len(p) == 0 {
		return t
	}
	vals := make(map[string]any, len(p))
	for k, v := range p {
		switch x := v.(type) {
		case Message:
			vals[k] = x.Text(lang)
		case error:
			vals[k] = localizeErr(lang, x)
		default:
			vals[k] = v
		}
	}
	return i18n.Interpolate(t, vals)
}
