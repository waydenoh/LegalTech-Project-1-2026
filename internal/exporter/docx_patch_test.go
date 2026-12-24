package exporter_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"strings"
	"testing"

	"github.com/yourusername/sg-playbook-reviewer/internal/exporter"
	"github.com/yourusername/sg-playbook-reviewer/internal/parser"
)

// buildStyledFixtureDOCX creates a realistic .docx containing custom header, numbering style,
// split XML runs inside a paragraph, and a table so we can verify in-place XML patching preserves them.
func buildStyledFixtureDOCX(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	entries := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>
  <Override PartName="/word/header1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" Target="header1.xml"/>
</Relationships>`,
		"word/header1.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:p><w:r><w:t>CONFIDENTIAL SINGAPORE LEASE HEADER</w:t></w:r></w:p></w:hdr>`,
		"word/settings.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:defaultTabStop w:val="720"/></w:settings>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:rPr><w:rFonts w:ascii="Georgia"/><w:b/></w:rPr><w:t>RESIDENTIAL TENANCY AGREEMENT</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="ListParagraph"/></w:pPr><w:r><w:rPr><w:rFonts w:ascii="Georgia"/></w:rPr><w:t xml:space="preserve">1. The fixed term is </w:t></w:r><w:r><w:t xml:space="preserve">one (1) month</w:t></w:r><w:r><w:t xml:space="preserve"> and governed by California law.</w:t></w:r></w:p>
    <w:tbl><w:tr><w:tc><w:p><w:r><w:t>Monthly Rent: S$4,500</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
    <w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>
  </w:body>
</w:document>`,
	}

	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close fixture zip: %v", err)
	}
	return buf.Bytes()
}

func TestInPlaceDOCXPatching_PreservesHeaderTableStylesAndMultiEdits(t *testing.T) {
	origDOCX := buildStyledFixtureDOCX(t)
	parsedOrig, err := parser.ExtractText("fixture.docx", origDOCX)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	outBytes, _, _, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "redlined",
		DocumentTitle: "Styled_Lease",
		OriginalText:  parsedOrig.Text,
		FinalizedText: parsedOrig.Text,
		OriginalDOCX:  origDOCX,
		AppliedEdits: []exporter.AppliedEdit{
			{
				RuleID:         "SG-TA-02",
				RuleTitle:      "Minimum Stay",
				ActionType:     "REPLACE",
				OriginalQuote:  "one (1) month",
				ProposedClause: "twelve (12) months",
			},
			{
				RuleID:         "SG-TA-08",
				RuleTitle:      "Governing Law",
				ActionType:     "REPLACE",
				OriginalQuote:  "California law",
				ProposedClause: "Singapore law",
			},
			{
				RuleID:         "SG-TA-01",
				RuleTitle:      "Stamp Duty",
				ActionType:     "INSERT",
				ProposedClause: "Tenant shall stamp via IRAS within 14 days.",
			},
		},
	})
	if err != nil {
		t.Fatalf("in-place docx export failed: %v", err)
	}

	// Verify original header1.xml survived verbatim
	hdr := readZipEntry(t, outBytes, "word/header1.xml")
	if !strings.Contains(hdr, "CONFIDENTIAL SINGAPORE LEASE HEADER") {
		t.Errorf("expected original header1.xml to be preserved, got: %s", hdr)
	}

	// Verify word/settings.xml gained <w:trackRevisions/>
	settings := readZipEntry(t, outBytes, "word/settings.xml")
	if !strings.Contains(settings, "<w:trackRevisions/>") {
		t.Errorf("expected <w:trackRevisions/> in patched settings.xml")
	}

	// Verify word/document.xml is valid XML and preserves Heading1, ListParagraph, Georgia font, table, and inline Track Changes
	docXML := readZipEntry(t, outBytes, "word/document.xml")
	var v any
	if err := xml.Unmarshal([]byte(docXML), &v); err != nil {
		t.Fatalf("patched word/document.xml invalid XML: %v", err)
	}
	for _, mustKeep := range []string{`Heading1`, `ListParagraph`, `Georgia`, `<w:tbl>`, `Monthly Rent: S$4,500`, `<w:del `, `<w:ins `} {
		if !strings.Contains(docXML, mustKeep) {
			t.Errorf("expected patched document.xml to contain %q", mustKeep)
		}
	}

	// Parse back and confirm updated text
	parsedOut, err := parser.ExtractText("Styled_Lease_redlined.docx", outBytes)
	if err != nil {
		t.Fatalf("re-parse patched docx: %v", err)
	}
	if !strings.Contains(parsedOut.Text, "twelve (12) months") || !strings.Contains(parsedOut.Text, "Singapore law") || !strings.Contains(parsedOut.Text, "IRAS within 14 days") {
		t.Errorf("patched docx missing expected replacements/insertions: %s", parsedOut.Text)
	}
	if strings.Contains(parsedOut.Text, "one (1) month") || strings.Contains(parsedOut.Text, "California law") {
		t.Errorf("patched docx still exposes deleted clauses as active text: %s", parsedOut.Text)
	}
}

func TestInPlaceDOCXPatching_GracefulFallbackOnCorruptedOriginal(t *testing.T) {
	outBytes, _, ext, err := exporter.ExportDocument(exporter.DocumentExportOptions{
		Format:        "docx",
		Mode:          "finalized",
		DocumentTitle: "Fallback_Test",
		OriginalText:  "Original text",
		FinalizedText: "Clean finalized fallback text",
		OriginalDOCX:  []byte("not a valid zip file"),
	})
	if err != nil {
		t.Fatalf("expected graceful fallback to clean docx builder, got error: %v", err)
	}
	if ext != ".docx" {
		t.Fatalf("expected .docx ext, got %s", ext)
	}
	parsed, err := parser.ExtractText("Fallback_Test.docx", outBytes)
	if err != nil {
		t.Fatalf("fallback docx not parseable: %v", err)
	}
	if !strings.Contains(parsed.Text, "Clean finalized fallback text") {
		t.Errorf("fallback docx missing text: %s", parsed.Text)
	}
}
