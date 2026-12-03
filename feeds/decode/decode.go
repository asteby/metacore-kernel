// Package decode parses tabular feed artifacts (CSV, XLSX) into normalized
// headers and rows, and documents the Apple Numbers (.numbers) format limit.
package decode

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/asteby/metacore-kernel/importer"
	"github.com/xuri/excelize/v2"
)

// Supported format constants.
const (
	FormatAuto    = "auto"
	FormatCSV     = "csv"
	FormatXLSX    = "xlsx"
	FormatNumbers = "numbers"
)

// ErrNumbersUnsupported is returned when a feed artifact is an Apple Numbers
// (.numbers) file. Apple Numbers uses a proprietary Snappy-compressed IWA
// protobuf bundle; callers should export/convert .numbers to CSV or XLSX
// before ingesting.
var ErrNumbersUnsupported = errors.New("feeds.decode.numbers_unsupported: Apple Numbers (.numbers) files are not decoded natively; export to CSV or XLSX first")

// ErrFormatUnsupported is returned when a file format cannot be determined or
// is not in the supported set.
var ErrFormatUnsupported = errors.New("feeds.decode.format_unsupported")

// Result holds the decoded headers (in original column order) and rows.
type Result struct {
	Format  string           `json:"format"`
	Headers []string         `json:"headers"`
	Rows    []map[string]any `json:"rows"`
}

// ColumnPreview is a bounded sample of headers and rows used by the Feed
// Studio column mapper (`POST /api/feeds/{key}/preview-columns`).
type ColumnPreview struct {
	Format  string           `json:"format"`
	Headers []string         `json:"headers"`
	Rows    []map[string]any `json:"rows"`
	Total   int              `json:"total_sampled"`
}

// DetectFormat resolves the effective format from the declared format and
// filename extension. When declared is empty or "auto", the extension is used.
func DetectFormat(name, declared string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(declared))
	if d != "" && d != FormatAuto {
		switch d {
		case FormatCSV, FormatXLSX, FormatNumbers:
			return d, nil
		default:
			return "", fmt.Errorf("%w: %q", ErrFormatUnsupported, declared)
		}
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(strings.TrimSpace(name)), "."))
	switch ext {
	case "csv", "tsv", "txt":
		return FormatCSV, nil
	case "xlsx", "xlsm":
		return FormatXLSX, nil
	case "numbers":
		return FormatNumbers, nil
	case "":
		return FormatCSV, nil
	default:
		return "", fmt.Errorf("%w: extension %q", ErrFormatUnsupported, ext)
	}
}

// Decode decodes an artifact stream according to name and declared format.
func Decode(name, format string, r io.Reader) (Result, error) {
	resolved, err := DetectFormat(name, format)
	if err != nil {
		return Result{}, err
	}
	switch resolved {
	case FormatCSV:
		return DecodeCSV(r)
	case FormatXLSX:
		return DecodeXLSX(r)
	case FormatNumbers:
		return DecodeNumbers(r)
	default:
		return Result{}, fmt.Errorf("%w: %q", ErrFormatUnsupported, resolved)
	}
}

// DecodeCSV reads a UTF-8 CSV (with or without BOM), preserving original header
// order and skipping completely empty rows.
func DecodeCSV(r io.Reader) (Result, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return Result{}, fmt.Errorf("csv read: %w", err)
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

	cr := csv.NewReader(bytes.NewReader(raw))
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true

	headerRow, err := cr.Read()
	if err == io.EOF {
		return Result{Format: FormatCSV}, nil
	}
	if err != nil {
		return Result{}, fmt.Errorf("csv header: %w", err)
	}

	headers := make([]string, len(headerRow))
	for i, h := range headerRow {
		headers[i] = strings.TrimSpace(importer.StripBOM(h))
	}

	var rows []map[string]any
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Result{}, fmt.Errorf("csv row: %w", err)
		}
		row := make(map[string]any, len(headers))
		nonEmpty := false
		for i, h := range headers {
			if h == "" {
				continue
			}
			var val string
			if i < len(rec) {
				val = strings.TrimSpace(rec[i])
			}
			if val != "" {
				nonEmpty = true
			}
			row[h] = val
		}
		if nonEmpty {
			rows = append(rows, row)
		}
	}

	return Result{
		Format:  FormatCSV,
		Headers: compactHeaders(headers),
		Rows:    rows,
	}, nil
}

// DecodeXLSX reads the first sheet of an XLSX workbook via excelize, preserving
// original header order and skipping completely empty rows.
func DecodeXLSX(r io.Reader) (Result, error) {
	f, err := excelize.OpenReader(r)
	if err != nil {
		return Result{}, fmt.Errorf("xlsx open: %w", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return Result{Format: FormatXLSX}, nil
	}
	allRows, err := f.GetRows(sheets[0])
	if err != nil {
		return Result{}, fmt.Errorf("xlsx rows: %w", err)
	}
	if len(allRows) == 0 {
		return Result{Format: FormatXLSX}, nil
	}

	headers := make([]string, len(allRows[0]))
	for i, h := range allRows[0] {
		headers[i] = strings.TrimSpace(importer.StripBOM(h))
	}

	rows := make([]map[string]any, 0, len(allRows)-1)
	for _, rec := range allRows[1:] {
		row := make(map[string]any, len(headers))
		nonEmpty := false
		for i, h := range headers {
			if h == "" {
				continue
			}
			var val string
			if i < len(rec) {
				val = strings.TrimSpace(rec[i])
			}
			if val != "" {
				nonEmpty = true
			}
			row[h] = val
		}
		if nonEmpty {
			rows = append(rows, row)
		}
	}

	return Result{
		Format:  FormatXLSX,
		Headers: compactHeaders(headers),
		Rows:    rows,
	}, nil
}

// DecodeNumbers documents the intentional limit: Apple Numbers (.numbers) files
// are not decoded natively in kernel because the IWA/Snappy format has no
// pure-Go stable parser. Convert to CSV or XLSX upstream (e.g. LibreOffice /
// Numbers export) before submitting.
func DecodeNumbers(_ io.Reader) (Result, error) {
	return Result{}, ErrNumbersUnsupported
}

// PreviewColumns decodes the artifact and returns the detected headers plus at
// most maxRows sample rows (defaults to 20 when maxRows <= 0).
func PreviewColumns(name, format string, r io.Reader, maxRows int) (ColumnPreview, error) {
	if maxRows <= 0 {
		maxRows = 20
	}
	res, err := Decode(name, format, r)
	if err != nil {
		return ColumnPreview{}, err
	}
	sample := res.Rows
	if len(sample) > maxRows {
		sample = sample[:maxRows]
	}
	return ColumnPreview{
		Format:  res.Format,
		Headers: res.Headers,
		Rows:    sample,
		Total:   len(sample),
	}, nil
}

func compactHeaders(headers []string) []string {
	out := make([]string, 0, len(headers))
	for _, h := range headers {
		if h != "" {
			out = append(out, h)
		}
	}
	return out
}
