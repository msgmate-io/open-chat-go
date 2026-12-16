package tokenwaste

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Baseline document (ci#1669).
//
// A baseline document is the plain-JSON input of the `tokenwastecheck` command:
// the interaction rows pulled from the usage envelopes of recent coding turns on
// ci.msgmate.io, plus an optional guard-rail block. It is deliberately a flat
// document so it can be produced with a single query and archived next to the
// ticket report.

// Document is a baseline document.
type Document struct {
	// GeneratedAt is an ISO-8601 timestamp of the extraction (no secrets).
	GeneratedAt string `json:"generated_at,omitempty"`
	// Source names the deployment the rows came from, e.g. "ci.msgmate.io".
	Source string `json:"source,omitempty"`
	// Limits optionally overrides the guard rails for this analysis.
	Limits *Limits `json:"limits,omitempty"`
	// Interactions are the analysed turns.
	Interactions []Interaction `json:"interactions"`
}

// DecodeDocument reads a baseline document from r.
func DecodeDocument(r io.Reader) (Document, error) {
	var doc Document
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return Document{}, fmt.Errorf("tokenwaste: decode baseline document: %w", err)
	}
	return doc, nil
}

// EncodeDocument writes the document as indented JSON.
func EncodeDocument(w io.Writer, doc Document) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("tokenwaste: encode baseline document: %w", err)
	}
	return nil
}

// ResolveLimits returns the guard rails of the document, falling back to the
// compiled-in defaults.
func (d Document) ResolveLimits() Limits {
	if d.Limits == nil {
		return DefaultLimits()
	}
	return d.Limits.Normalized()
}

// Title is the report title for the document.
func (d Document) Title() string {
	source := strings.TrimSpace(d.Source)
	if source == "" {
		return "Coder token and tool-call waste baseline"
	}
	return "Coder token and tool-call waste baseline — " + source
}

// Report analyses the document.
func (d Document) Report() Report {
	return Analyze(d.Interactions, d.ResolveLimits())
}
