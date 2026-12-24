package exporter_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/yourusername/sg-playbook-reviewer/internal/exporter"
	"github.com/yourusername/sg-playbook-reviewer/internal/parser"
)

const sampleOriginal = `RESIDENTIAL TENANCY AGREEMENT (SINGAPORE)

1. PREMISES AND TERM
The Landlord agrees to let the apartment for a fixed term of one (1) month.

2. GOVERNING LAW
This Agreement is governed by the laws of California.`

const sampleFinalized = `RESIDENTIAL TENANCY AGREEMENT (SINGAPORE)

1. PREMISES AND TERM
The Landlord agrees to let the apartment for a fixed term of twelve (12) months.

2. GOVERNING LAW
This Agreement is governed by the laws of the Republic of Singapore.`

func TestDOCXRoundTrip_FinalizedAndTrackedChanges(t *testing.T) {
	// 1. Finalized DOCX export + parse back
	docxBytes, ct, ext, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "finalized",
		DocumentTitle: "Tenancy_Agreement",
		OriginalText:  sampleOriginal,
		FinalizedText: sampleFinalized,
	})
	if err != nil {
		t.Fatalf("finalized docx export failed: %v", err)
	}
	if ext != ".docx" || !strings.Contains(ct, "wordprocessingml") {
		t.Fatalf("unexpected ext=%s ct=%s", ext, ct)
	}

	parsed, err := parser.ExtractText("Tenancy_Agreement.docx", docxBytes)
	if err != nil {
		t.Fatalf("parse exported docx failed: %v", err)
	}
	if parsed.Format != parser.FormatDOCX {
		t.Errorf("expected format docx, got %s", parsed.Format)
	}
	if !strings.Contains(parsed.Text, "twelve (12) months") || !strings.Contains(parsed.Text, "Republic of Singapore") {
		t.Errorf("round-trip docx missing finalized clauses: %s", parsed.Text)
	}

	// 2. Redlined DOCX export with native Word Track Changes (<w:del> & <w:ins>)
	redlinedBytes, _, _, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "redlined",
		DocumentTitle: "Tenancy_Agreement",
		OriginalText:  sampleOriginal,
		FinalizedText: sampleFinalized,
		AppliedEdits: []exporter.AppliedEdit{
			{
				RuleID:          "SG-TA-02",
				RuleTitle:       "Statutory Minimum Stay",
				ActionType:      "REPLACE",
				OriginalQuote:   "a fixed term of one (1) month",
				ProposedClause:  "a fixed term of twelve (12) months",
				NegotiationNote: "URA requires at least 3 consecutive months.",
			},
			{
				RuleID:          "SG-TA-01",
				RuleTitle:       "Stamp Duty",
				ActionType:      "INSERT",
				ProposedClause:  "Stamp duty shall be paid by the Tenant to IRAS within 14 days.",
				NegotiationNote: "Required under Stamp Duties Act 1929 s. 52.",
			},
		},
	})
	if err != nil {
		t.Fatalf("redlined docx export failed: %v", err)
	}

	docXML := readZipEntry(t, redlinedBytes, "word/document.xml")
	settingsXML := readZipEntry(t, redlinedBytes, "word/settings.xml")
	if !strings.Contains(docXML, "<w:del ") || !strings.Contains(docXML, "<w:ins ") {
		t.Errorf("expected native Track Changes tags <w:del> and <w:ins> in word/document.xml")
	}
	if !strings.Contains(settingsXML, "<w:trackRevisions/>") {
		t.Errorf("expected <w:trackRevisions/> in word/settings.xml")
	}

	parsedRedlined, err := parser.ExtractText("Tenancy_Redlined.docx", redlinedBytes)
	if err != nil {
		t.Fatalf("parse redlined docx failed: %v", err)
	}
	if strings.Contains(parsedRedlined.Text, "one (1) month") {
		t.Errorf("parser should skip tracked-deleted text, got: %s", parsedRedlined.Text)
	}
	if !strings.Contains(parsedRedlined.Text, "twelve (12) months") || !strings.Contains(parsedRedlined.Text, "IRAS within 14 days") {
		t.Errorf("parser missing tracked-inserted text, got: %s", parsedRedlined.Text)
	}
}

func TestDOCXMultiEditSameParagraph_AndXMLSanitization(t *testing.T) {
	// Single paragraph containing TWO distinct violations + smart quotes + illegal control byte (\x07)
	orig := "1. TERMS\nThe Landlord\u2019s term is one (1) month and the deposit is three months\u2019 rent\x07 under California law."

	redlinedBytes, _, _, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "redlined",
		DocumentTitle: "MultiEdit_Test",
		OriginalText:  orig,
		FinalizedText: orig,
		AppliedEdits: []exporter.AppliedEdit{
			{
				RuleID:         "SG-TA-08",
				RuleTitle:      "Governing Law",
				ActionType:     "REPLACE",
				OriginalQuote:  "California law",
				ProposedClause: "Singapore law",
			},
			{
				RuleID:         "SG-TA-02",
				RuleTitle:      "Minimum Stay",
				ActionType:     "REPLACE",
				OriginalQuote:  "Landlord's term is one (1) month", // straight quote vs smart quote!
				ProposedClause: "Landlord's term is twelve (12) months\nwith renewal option",
			},
		},
	})
	if err != nil {
		t.Fatalf("multi-edit docx export failed: %v", err)
	}

	docXML := readZipEntry(t, redlinedBytes, "word/document.xml")
	// Verify document.xml is strictly valid XML (no illegal control chars or broken tags)
	var v any
	if err := xml.Unmarshal([]byte(docXML), &v); err != nil {
		t.Fatalf("word/document.xml is not valid XML: %v", err)
	}
	// Both edits must appear inline inside the SAME paragraph (no fallback "ADDED STATUTORY" section)
	if strings.Contains(docXML, "ADDED STATUTORY") {
		t.Errorf("expected both edits inline in the same paragraph, not appended to end")
	}
	if strings.Count(docXML, "<w:del ") != 2 || strings.Count(docXML, "<w:ins ") != 2 {
		t.Errorf("expected 2 <w:del> and 2 <w:ins> elements, got del=%d ins=%d",
			strings.Count(docXML, "<w:del "), strings.Count(docXML, "<w:ins "))
	}
	if !strings.Contains(docXML, "<w:br/>") {
		t.Errorf("expected embedded newline in ProposedClause to emit <w:br/>")
	}

	parsed, err := parser.ExtractText("MultiEdit_Test.docx", redlinedBytes)
	if err != nil {
		t.Fatalf("parse multi-edit docx failed: %v", err)
	}
	if !strings.Contains(parsed.Text, "twelve (12) months") || !strings.Contains(parsed.Text, "Singapore law") {
		t.Errorf("expected both replacements in parsed text, got: %s", parsed.Text)
	}
	if strings.Contains(parsed.Text, "California law") || strings.Contains(parsed.Text, "one (1) month") {
		t.Errorf("expected deleted spans to be excluded, got: %s", parsed.Text)
	}
}

func TestPDFRoundTrip_FinalizedAndRedlined(t *testing.T) {
	pdfBytes, ct, ext, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "pdf",
		Mode:          "redlined",
		DocumentTitle: "Tenancy_Agreement",
		OriginalText:  sampleOriginal,
		FinalizedText: sampleFinalized,
		AppliedEdits: []exporter.AppliedEdit{
			{
				RuleID:         "SG-TA-08",
				RuleTitle:      "Singapore Governing Law",
				ActionType:     "REPLACE",
				OriginalQuote:  "laws of California",
				ProposedClause: "laws of the Republic of Singapore",
			},
		},
	})
	if err != nil {
		t.Fatalf("pdf export failed: %v", err)
	}
	if ext != ".pdf" || ct != "application/pdf" {
		t.Fatalf("unexpected ext=%s ct=%s", ext, ct)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4")) {
		t.Fatalf("exported PDF missing %%PDF-1.4 header")
	}

	parsed, err := parser.ExtractText("Tenancy_Agreement.pdf", pdfBytes)
	if err != nil {
		t.Fatalf("parse exported pdf failed: %v", err)
	}
	if parsed.Format != parser.FormatPDF {
		t.Errorf("expected format pdf, got %s", parsed.Format)
	}
	if !strings.Contains(parsed.Text, "Republic of Singapore") || !strings.Contains(parsed.Text, "APPLIED PLAYBOOK REDLINES") {
		t.Errorf("round-trip pdf missing expected text: %s", parsed.Text)
	}
}

func TestParser_CrashSafetyOnMalformedAndEncryptedFiles(t *testing.T) {
	cases := []struct {
		name        string
		data        []byte
		expectMatch string
	}{
		{"corrupted.docx", []byte("not a zip archive at all"), "invalid .docx"},
		{"corrupted.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode >>\nstream\ngarbage\nendstream\nendobj"), "no readable text"},
		{"encrypted.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Encrypt 2 0 R >>\nendobj"), "encrypted"},
		{"empty.txt", []byte{}, "empty"},
		{"scanned_image_only.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Subtype /Image >>\nstream\n010101\nendstream\nendobj"), "scanned image"},
	}

	for _, tc := range cases {
		_, err := parser.ExtractText(tc.name, tc.data)
		if err == nil {
			t.Errorf("expected graceful error for %s, got nil", tc.name)
			continue
		}
		if !strings.Contains(strings.ToLower(err.Error()), tc.expectMatch) {
			t.Errorf("for %s expected error containing %q, got: %v", tc.name, tc.expectMatch, err)
		}
	}
}

func readZipEntry(t *testing.T, zipBytes []byte, entry string) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	for _, f := range zr.File {
		if f.Name == entry {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open %s: %v", entry, err)
			}
			defer rc.Close()
			b, _ := io.ReadAll(rc)
			return string(b)
		}
	}
	t.Fatalf("entry %s not found in zip", entry)
	return ""
}
