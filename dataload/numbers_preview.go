package dataload

import "strings"

// NumbersPreview describes only an explicitly configured, immutable source mapping.
// SourceColumns are zero-based and correspond positionally to Mapping.Columns.
// It is not inherited, and does not authorize or enable writes.
type NumbersPreview struct {
	SourceColumns     []int          `json:"sourceColumns"`
	Mapping           NumbersMapping `json:"mapping"`
	UnavailableFields []string       `json:"unavailableFields,omitempty"`
}

type NumbersMapping struct {
	RequireUniqueIdentifiers bool            `json:"requireUniqueIdentifiers"`
	Columns                  []NumbersColumn `json:"columns"`
}

type NumbersColumn struct {
	SourceHeader            string   `json:"sourceHeader"`
	Role                    string   `json:"role"`
	NumericIdentifierPolicy string   `json:"numericIdentifierPolicy,omitempty"`
	MissingTextValues       []string `json:"missingTextValues,omitempty"`
}

// Validate independently of the file: the SDK additionally validates actual
// table dimensions, exact headers and each physical cell before a dry-run.
func (n NumbersPreview) valid() bool {
	if !n.Mapping.RequireUniqueIdentifiers || len(n.SourceColumns) == 0 || len(n.SourceColumns) != len(n.Mapping.Columns) || len(n.SourceColumns) > 16384 {
		return false
	}
	indices, headers := map[int]bool{}, map[string]bool{}
	identifiers := 0
	for i, col := range n.Mapping.Columns {
		index := n.SourceColumns[i]
		if index < 0 || index >= 16384 || indices[index] || strings.TrimSpace(col.SourceHeader) == "" || headers[col.SourceHeader] {
			return false
		}
		indices[index], headers[col.SourceHeader] = true, true
		switch col.Role {
		case "identifier":
			identifiers++
		case "quantity", "text":
		default:
			return false
		}
		if col.NumericIdentifierPolicy != "" && (col.Role != "identifier" || col.NumericIdentifierPolicy != "safe_nonnegative_integer") {
			return false
		}
		if len(col.MissingTextValues) > 0 && col.Role != "quantity" {
			return false
		}
		seen := map[string]bool{}
		for _, marker := range col.MissingTextValues {
			if marker == "" || seen[marker] {
				return false
			}
			seen[marker] = true
		}
	}
	if identifiers != 1 {
		return false
	}
	for _, field := range n.UnavailableFields {
		if strings.TrimSpace(field) == "" || headers[field] {
			return false
		}
		headers[field] = true
	}
	return true
}
