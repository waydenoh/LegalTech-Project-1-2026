package exporter_test

import (
	"archive/zip"
	"bytes"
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

	// Verify raw XML contains <w:del>, <w:ins>, and <w:trackRevisions/>
	docXML := readZipEntry(t, redlinedBytes, "word/document.xml")
	settingsXML := readZipEntry(t, redlinedBytes, "word/settings.xml")
	if !strings.Contains(docXML, "<w:del ") || !strings.Contains(docXML, "<w:ins ") {
		t.Errorf("expected native Track Changes tags <w:del> and <w:ins> in word/document.xml")
	}
	if !strings.Contains(settingsXML, "<w:trackRevisions/>") {
		t.Errorf("expected <w:trackRevisions/> in word/settings.xml")
	}

	// Parsing the redlined DOCX should skip <w:del> text and preserve the new <w:ins> text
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

	// Parse our exported PDF back with the pure-Go PDF parser!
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

func TestParser_CrashSafetyOnMalformedFiles(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"corrupted.docx", []byte("not a zip archive at all")},
		{"corrupted.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode >>\nstream\ngarbage\nendstream\nendobj")},
		{"empty.txt", []byte{}},
		{"scanned_image_only.pdf", []byte("%PDF-1.4\n1 0 obj\n<< /Subtype /Image >>\nstream\n010101\nendstream\nendobj")},
	}

	for _, tc := range cases {
		_, err := parser.ExtractText(tc.name, tc.data)
		if err == nil {
			t.Errorf("expected graceful error for %s, got nil", tc.name)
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
