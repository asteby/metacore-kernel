# opsgolden: how the parity golden is produced

`document_render.go` here is a VERBATIM copy (only the `package` line is
renamed to `main`) of `backend/services/document_render.go` from
`asteby-hq/ops` at commit `8499d87e8889e0513706b3898e12ff30e54fbb07`
(origin/main on 2026-12-01). `stub.go` supplies the three symbols the file
takes from the rest of Ops' package:

| symbol | what the stub is |
| --- | --- |
| `DocumentDef` | only the two fields `FilenameFor` reads |
| `printThemeMarker` | the one-line regexp copied from `print_theme.go:16` |
| `QRCodeDataURI` | a deterministic stand-in; the real one needs `skip2/go-qrcode`, and the kernel engine takes the encoder as a host-injected port (`Options.QR`), so the parity test passes the same stand-in |

`../legacy_edge/` holds 3 synthetic templates for the quirks the real ones do not hit (bare `{{line_items}}`, stray `item.*`, mismatched block names, flags inside blocks, comments with tokens).

`main.go` runs Ops' `HydrateTemplate`, `FilenameFor` and `valueToString` over
`../legacy/*.html` (the 21 templates of `asteby-hq/addons` `packages/*/templates`
at `ef05ae3c`), `../context.json` and `../values.json`, and writes `../golden/`.

```
cd doctemplate/testdata/opsgolden
go run . ..
```

This directory is its own Go module (`go.mod`), so the kernel build and
`go vet ./...` never see it. Regenerate only when Ops' hydrator is meant to
change; then the parity test shows exactly which bytes moved.
