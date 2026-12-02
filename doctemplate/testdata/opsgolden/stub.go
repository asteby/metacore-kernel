package main

import (
	"regexp"
	"strings"
)

// Stubs for the two symbols document_render.go takes from the rest of Ops'
// backend/services package. document_render.go itself is VERBATIM
// (asteby-hq/ops @ 8499d87e, package line renamed to main).

// DocumentDef: only the fields FilenameFor reads (the real struct has more,
// none of them used by the code under test).
type DocumentDef struct {
	Key      string
	Filename string
}

// printThemeMarker is copied verbatim from backend/services/print_theme.go:16.
var printThemeMarker = regexp.MustCompile(`(?i)<!--\s*@print-theme:\s*(letter|ticket)\s*-->`)

// QRCodeDataURI: the real one encodes a PNG with github.com/skip2/go-qrcode
// (backend/services/document_qr.go). The kernel engine takes the encoder as a
// host-injected port (Options.QR), so the golden uses this deterministic stand
// in on both sides. Everything else is the real Ops code path.
func QRCodeDataURI(payload string) string {
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return ""
	}
	return "data:image/png;base64,QR[" + payload + "]"
}
