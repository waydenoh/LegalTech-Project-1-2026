package exporter

import (
	"errors"
	"fmt"
	"strings"
)

// AppliedEdit represents a single playbook redline that the user accepted into the document.
type AppliedEdit struct {
	RuleID          string `json:"rule_id"`
	RuleTitle       string `json:"rule_title"`
	ActionType      string `json:"action_type"` // "REPLACE" or "INSERT"
	OriginalQuote   string `json:"original_quote"`
	ProposedClause  string `json:"proposed_clause"`
	NegotiationNote string `json:"negotiation_note"`
}

// DocumentExportOptions configures format-preserving export of a reviewed contract.
type DocumentExportOptions struct {
	Format        string        `json:"format"`         // "docx", "pdf", "txt"
	Mode          string        `json:"mode"`           // "finalized" or "redlined"
	DocumentTitle string        `json:"document_title"` // base filename without extension
	DocID         string        `json:"doc_id,omitempty"`
	OriginalText  string        `json:"original_text"`
	FinalizedText string        `json:"finalized_text"`
	AppliedEdits  []AppliedEdit `json:"applied_edits"`
	OriginalDOCX  []byte        `json:"-"` // optional original .docx archive bytes for in-place XML patching
}

// ExportDocument renders the reviewed contract in the requested format ("docx", "pdf", or "txt").
func ExportDocument(opts DocumentExportOptions) (data []byte, contentType string, ext string, err error) {
	defer func() {
		if r := recover(); r != nil {
			data = nil
			err = fmt.Errorf("export failed safely: %v", r)
		}
	}()

	format := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(opts.Format), "."))
	if format == "" {
		format = "txt"
	}
	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "finalized"
	}
	opts.Format = format
	opts.Mode = mode

	if strings.TrimSpace(opts.FinalizedText) == "" && strings.TrimSpace(opts.OriginalText) == "" {
		return nil, "", "", errors.New("contract text is empty; nothing to export")
	}
	if strings.TrimSpace(opts.FinalizedText) == "" {
		opts.FinalizedText = opts.OriginalText
	}
	if strings.TrimSpace(opts.OriginalText) == "" {
		opts.OriginalText = opts.FinalizedText
	}

	switch format {
	case "docx":
		b, err := buildDOCX(opts)
		if err != nil {
			return nil, "", "", err
		}
		return b, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".docx", nil

	case "pdf":
		b, err := buildPDF(opts)
		if err != nil {
			return nil, "", "", err
		}
		return b, "application/pdf", ".pdf", nil

	case "txt", "md":
		b := buildTXT(opts)
		return b, "text/plain; charset=utf-8", ".txt", nil

	default:
		return nil, "", "", fmt.Errorf("unsupported export format %q", format)
	}
}

func buildTXT(opts DocumentExportOptions) []byte {
	if opts.Mode != "redlined" || len(opts.AppliedEdits) == 0 {
		return []byte(opts.FinalizedText)
	}

	var b strings.Builder
	b.WriteString(opts.FinalizedText)
	b.WriteString("\n\n====================================================================\n")
	b.WriteString("APPLIED PLAYBOOK REDLINES SUMMARY\n")
	b.WriteString("====================================================================\n\n")
	for i, ed := range opts.AppliedEdits {
		b.WriteString(fmt.Sprintf("%d. [%s] %s (%s)\n", i+1, ed.RuleID, ed.RuleTitle, ed.ActionType))
		if ed.OriginalQuote != "" {
			b.WriteString(fmt.Sprintf("   - Removed:  %s\n", ed.OriginalQuote))
		}
		b.WriteString(fmt.Sprintf("   + Inserted: %s\n", ed.ProposedClause))
		if ed.NegotiationNote != "" {
			b.WriteString(fmt.Sprintf("   Note:       %s\n", ed.NegotiationNote))
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

// isHeadingLine detects contract titles and numbered ALL-CAPS section headings (e.g., "1. PREMISES AND TERM").
func isHeadingLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || len(t) > 95 {
		return false
	}
	hasLetter := false
	for _, r := range t {
		if r >= 'a' && r <= 'z' {
			return false
		}
		if r >= 'A' && r <= 'Z' {
			hasLetter = true
		}
	}
	return hasLetter
}
