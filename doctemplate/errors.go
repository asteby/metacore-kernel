package doctemplate

import "fmt"

// Stable error codes (Error.Code). Hosts map them to their own responses.
const (
	CodeTemplateTooLarge = "doctemplate_template_too_large"
	CodeOutputTooLarge   = "doctemplate_output_too_large"
	CodeLimitExceeded    = "doctemplate_limit_exceeded"
	CodePartialUnknown   = "doctemplate_partial_unknown"
	CodePartialCycle     = "doctemplate_partial_cycle"
	CodePartialDepth     = "doctemplate_partial_depth"
	CodePartialInvalid   = "doctemplate_partial_invalid"
	CodeSyntax           = "doctemplate_syntax"
	CodeMissingTranslate = "doctemplate_missing_translation"
	CodeFormat           = "doctemplate_format"
	CodeUnsafeURL        = "doctemplate_unsafe_url"
	CodeTimeZone         = "doctemplate_time_zone"
	CodeUnknownVariable  = "doctemplate_unknown_variable"
)

// Error is the typed error of the package. errors.Is(err, ErrX) matches on
// Code, so a wrapped or re-created error of the same code still matches.
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return "doctemplate: " + e.Code
	}
	return fmt.Sprintf("doctemplate: %s: %s", e.Code, e.Detail)
}

// Is makes errors.Is compare by Code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// Sentinels for errors.Is.
var (
	ErrTemplateTooLarge = &Error{Code: CodeTemplateTooLarge}
	ErrOutputTooLarge   = &Error{Code: CodeOutputTooLarge}
	ErrLimitExceeded    = &Error{Code: CodeLimitExceeded}
	ErrPartialUnknown   = &Error{Code: CodePartialUnknown}
	ErrPartialCycle     = &Error{Code: CodePartialCycle}
	ErrPartialDepth     = &Error{Code: CodePartialDepth}
	ErrPartialInvalid   = &Error{Code: CodePartialInvalid}
	ErrSyntax           = &Error{Code: CodeSyntax}
	ErrMissingTranslate = &Error{Code: CodeMissingTranslate}
	ErrFormat           = &Error{Code: CodeFormat}
	ErrUnsafeURL        = &Error{Code: CodeUnsafeURL}
	ErrTimeZone         = &Error{Code: CodeTimeZone}
	ErrUnknownVariable  = &Error{Code: CodeUnknownVariable}
)

func newErr(code, format string, a ...any) *Error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, a...)}
}

// Warning is a non-fatal finding in lenient mode (the legacy behavior: the
// token expands to nothing). Strict mode turns the same findings into errors.
type Warning struct {
	Code   string
	Detail string
}
