package exporter

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"time"
)

// buildDOCX generates a valid OpenXML Microsoft Word (.docx) document.
// In "redlined" mode, applied edits are emitted as native Word Track Changes (<w:del> and <w:ins>).
func buildDOCX(opts DocumentExportOptions) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := map[string]string{
		"[Content_Types].xml":          docxContentTypes,
		"_rels/.rels":                  docxRootRels,
		"word/_rels/document.xml.rels": docxDocumentRels,
		"word/styles.xml":              docxStylesXML,
		"word/settings.xml":            docxSettingsXML(opts.Mode == "redlined"),
		"word/document.xml":            buildDocumentXML(opts),
	}

	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			return nil, fmt.Errorf("create zip entry %s: %w", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			return nil, fmt.Errorf("write zip entry %s: %w", name, err)
		}
	}

	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("finalize docx archive: %w", err)
	}
	return buf.Bytes(), nil
}

func buildDocumentXML(opts DocumentExportOptions) string {
	var body strings.Builder
	nowISO := time.Now().UTC().Format(time.RFC3339)
	revID := 1

	useTracked := opts.Mode == "redlined" && len(opts.AppliedEdits) > 0

	if !useTracked {
		// Clean finalized document
		lines := splitContractParagraphs(opts.FinalizedText)
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			body.WriteString(docxParagraph(line, isHeadingLine(line)))
		}
	} else {
		// Tracked-changes mode: emit <w:del> and <w:ins> inline against OriginalText
		replaceEdits := make([]AppliedEdit, 0)
		insertEdits := make([]AppliedEdit, 0)
		for _, ed := range opts.AppliedEdits {
			if strings.EqualFold(ed.ActionType, "REPLACE") && strings.TrimSpace(ed.OriginalQuote) != "" {
				replaceEdits = append(replaceEdits, ed)
			} else {
				insertEdits = append(insertEdits, ed)
			}
		}

		// Render original paragraphs, substituting any matched quote with <w:del> + <w:ins>
		matched := make([]bool, len(replaceEdits))
		lines := splitContractParagraphs(opts.OriginalText)
		for _, para := range lines {
			if strings.TrimSpace(para) == "" {
				continue
			}

			// Find if any unapplied replaceEdit matches inside this paragraph
			var appliedInPara *AppliedEdit
			for idx := range replaceEdits {
				if !matched[idx] && strings.Contains(para, replaceEdits[idx].OriginalQuote) {
					matched[idx] = true
					appliedInPara = &replaceEdits[idx]
					break
				}
			}

			if appliedInPara == nil {
				body.WriteString(docxParagraph(para, isHeadingLine(para)))
				continue
			}

			// Split paragraph around OriginalQuote
			pos := strings.Index(para, appliedInPara.OriginalQuote)
			before := para[:pos]
			after := para[pos+len(appliedInPara.OriginalQuote):]

			body.WriteString(`<w:p><w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr>`)
			if before != "" {
				body.WriteString(docxRun(before, false))
			}
			body.WriteString(fmt.Sprintf(
				`<w:del w:id="%d" w:author="SG Playbook Reviewer" w:date="%s"><w:r><w:delText xml:space="preserve">%s</w:delText></w:r></w:del>`,
				revID, nowISO, escapeXML(appliedInPara.OriginalQuote),
			))
			revID++
			body.WriteString(fmt.Sprintf(
				`<w:ins w:id="%d" w:author="SG Playbook Reviewer" w:date="%s"><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:ins>`,
				revID, nowISO, escapeXML(appliedInPara.ProposedClause),
			))
			revID++
			if after != "" {
				body.WriteString(docxRun(after, false))
			}
			body.WriteString(`</w:p>`)
		}

		// Any unmatched replaceEdits fall back to tracked insertions at the end
		for idx, ed := range replaceEdits {
			if !matched[idx] {
				insertEdits = append(insertEdits, ed)
			}
		}

		if len(insertEdits) > 0 {
			body.WriteString(docxParagraph("ADDED STATUTORY & PLAYBOOK CLAUSES", true))
			for _, ed := range insertEdits {
				heading := fmt.Sprintf("[%s] %s", ed.RuleID, ed.RuleTitle)
				body.WriteString(fmt.Sprintf(
					`<w:p><w:pPr><w:spacing w:before="140" w:after="60"/></w:pPr><w:ins w:id="%d" w:author="SG Playbook Reviewer" w:date="%s"><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:ins></w:p>`,
					revID, nowISO, escapeXML(heading),
				))
				revID++
				for _, subLine := range splitContractParagraphs(ed.ProposedClause) {
					if strings.TrimSpace(subLine) == "" {
						continue
					}
					body.WriteString(fmt.Sprintf(
						`<w:p><w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr><w:ins w:id="%d" w:author="SG Playbook Reviewer" w:date="%s"><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:ins></w:p>`,
						revID, nowISO, escapeXML(subLine),
					))
					revID++
				}
			}
		}
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    %s
    <w:sectPr>
      <w:pgSz w:w="11906" w:h="16838"/>
      <w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/>
    </w:sectPr>
  </w:body>
</w:document>`, body.String())
}

func splitContractParagraphs(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

func docxParagraph(text string, bold bool) string {
	spacing := `<w:spacing w:after="120" w:line="276" w:lineRule="auto"/>`
	if bold {
		spacing = `<w:spacing w:before="200" w:after="80" w:line="276" w:lineRule="auto"/>`
	}
	return fmt.Sprintf(`<w:p><w:pPr>%s</w:pPr>%s</w:p>`, spacing, docxRun(text, bold))
}

func docxRun(text string, bold bool) string {
	rPr := ""
	if bold {
		rPr = `<w:rPr><w:b/></w:rPr>`
	}
	return fmt.Sprintf(`<w:r>%s<w:t xml:space="preserve">%s</w:t></w:r>`, rPr, escapeXML(text))
}

func escapeXML(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func docxSettingsXML(trackRevisions bool) string {
	trackTag := ""
	if trackRevisions {
		trackTag = "<w:trackRevisions/>"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  %s
  <w:defaultTabStop w:val="720"/>
</w:settings>`, trackTag)
}

const docxContentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
  <Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>
</Types>`

const docxRootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`

const docxDocumentRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>
</Relationships>`

const docxStylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:docDefaults>
    <w:rPrDefault>
      <w:rPr>
        <w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:cs="Calibri"/>
        <w:sz w:val="22"/>
        <w:szCs w:val="22"/>
        <w:color w:val="1F2937"/>
      </w:rPr>
    </w:rPrDefault>
  </w:docDefaults>
</w:styles>`
