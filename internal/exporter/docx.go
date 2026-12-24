package exporter

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// buildDOCX generates a valid OpenXML Microsoft Word (.docx) document.
// If OriginalDOCX bytes are provided, it first attempts in-place XML patching to preserve
// original styles, headers, footers, numbering, and tables, falling back safely to the clean builder.
func buildDOCX(opts DocumentExportOptions) ([]byte, error) {
	if len(opts.OriginalDOCX) > 0 {
		if patched, err := patchOriginalDOCX(opts); err == nil && len(patched) > 0 {
			return patched, nil
		}
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	type zipEntry struct {
		name    string
		content string
	}
	// Deterministic entry order for reproducible builds and clean Word compatibility
	entries := []zipEntry{
		{"[Content_Types].xml", docxContentTypes},
		{"_rels/.rels", docxRootRels},
		{"word/_rels/document.xml.rels", docxDocumentRels},
		{"word/styles.xml", docxStylesXML},
		{"word/settings.xml", docxSettingsXML(opts.Mode == "redlined")},
		{"word/document.xml", buildDocumentXML(opts)},
	}

	for _, ent := range entries {
		w, err := zw.Create(ent.name)
		if err != nil {
			return nil, fmt.Errorf("create zip entry %s: %w", ent.name, err)
		}
		if _, err := w.Write([]byte(ent.content)); err != nil {
			return nil, fmt.Errorf("write zip entry %s: %w", ent.name, err)
		}
	}

	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("finalize docx archive: %w", err)
	}
	return buf.Bytes(), nil
}

type paraEditSpan struct {
	start int
	end   int
	edit  AppliedEdit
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

		// Render original paragraphs, substituting ALL matched quotes inside each paragraph
		matched := make([]bool, len(replaceEdits))
		lines := splitContractParagraphs(opts.OriginalText)
		for _, para := range lines {
			if strings.TrimSpace(para) == "" {
				continue
			}

			// Collect every unmatched replaceEdit that appears in this paragraph
			var spans []paraEditSpan
			for idx, ed := range replaceEdits {
				if matched[idx] {
					continue
				}
				if s, e, ok := findFlexibleSpan(para, ed.OriginalQuote); ok {
					spans = append(spans, paraEditSpan{start: s, end: e, edit: ed})
					matched[idx] = true
				}
			}

			if len(spans) == 0 {
				body.WriteString(docxParagraph(para, isHeadingLine(para)))
				continue
			}

			// Sort spans left-to-right (longest span first on tie) and drop overlapping duplicates safely
			sort.SliceStable(spans, func(i, j int) bool {
				if spans[i].start != spans[j].start {
					return spans[i].start < spans[j].start
				}
				return spans[i].end > spans[j].end
			})

			nonOverlapping := make([]paraEditSpan, 0, len(spans))
			cursor := 0
			for _, sp := range spans {
				if sp.start < cursor {
					// Overlapping edit falls back to tracked insertion section so no edit is ever lost
					insertEdits = append(insertEdits, sp.edit)
					continue
				}
				nonOverlapping = append(nonOverlapping, sp)
				cursor = sp.end
			}

			body.WriteString(`<w:p><w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr>`)
			pos := 0
			for _, sp := range nonOverlapping {
				if sp.start > pos {
					body.WriteString(docxRun(para[pos:sp.start], false))
				}
				deletedText := para[sp.start:sp.end]
				body.WriteString(fmt.Sprintf(
					`<w:del w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:del>`,
					revID, nowISO, docxDelRun(deletedText),
				))
				revID++
				body.WriteString(fmt.Sprintf(
					`<w:ins w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:ins>`,
					revID, nowISO, docxRun(sp.edit.ProposedClause, false),
				))
				revID++
				pos = sp.end
			}
			if pos < len(para) {
				body.WriteString(docxRun(para[pos:], false))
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
					`<w:p><w:pPr><w:spacing w:before="140" w:after="60"/></w:pPr><w:ins w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:ins></w:p>`,
					revID, nowISO, docxRun(heading, true),
				))
				revID++
				for _, subLine := range splitContractParagraphs(ed.ProposedClause) {
					if strings.TrimSpace(subLine) == "" {
						continue
					}
					body.WriteString(fmt.Sprintf(
						`<w:p><w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr><w:ins w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:ins></w:p>`,
						revID, nowISO, docxRun(subLine, false),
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

// findFlexibleSpan locates quote inside paragraph using exact match first,
// then smart-quote / dash / whitespace-normalized matching.
func findFlexibleSpan(para, quote string) (start, end int, ok bool) {
	q := strings.TrimSpace(quote)
	if q == "" || para == "" {
		return 0, 0, false
	}
	if idx := strings.Index(para, q); idx >= 0 {
		return idx, idx + len(q), true
	}

	normP, starts, ends := normalizeForDOCXMatch(para)
	normQ, _, _ := normalizeForDOCXMatch(q)
	if normQ == "" {
		return 0, 0, false
	}
	if idx := strings.Index(normP, normQ); idx >= 0 {
		s := starts[idx]
		e := ends[idx+len(normQ)-1]
		if s >= 0 && e <= len(para) && s < e {
			return s, e, true
		}
	}
	return 0, 0, false
}

func normalizeForDOCXMatch(src string) (string, []int, []int) {
	var b strings.Builder
	starts := make([]int, 0, len(src))
	ends := make([]int, 0, len(src))
	lastSpace := true

	for i := 0; i < len(src); {
		r, sz := utf8.DecodeRuneInString(src[i:])
		next := i + sz
		if unicode.IsSpace(r) || r == '\u00A0' {
			if !lastSpace {
				b.WriteByte(' ')
				starts = append(starts, i)
				ends = append(ends, next)
				lastSpace = true
			} else if len(ends) > 0 {
				ends[len(ends)-1] = next
			}
			i = next
			continue
		}
		lastSpace = false
		switch r {
		case '\u201C', '\u201D', '\u201E', '\u201F':
			r = '"'
		case '\u2018', '\u2019', '\u201A', '\u201B':
			r = '\''
		case '\u2013', '\u2014', '\u2015', '\u2212':
			r = '-'
		}
		r = unicode.ToLower(r)
		var tmp [utf8.UTFMax]byte
		n := utf8.EncodeRune(tmp[:], r)
		for k := 0; k < n; k++ {
			b.WriteByte(tmp[k])
			starts = append(starts, i)
			ends = append(ends, next)
		}
		i = next
	}
	out := b.String()
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
		starts = starts[:len(out)]
		ends = ends[:len(out)]
	}
	return out, starts, ends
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

// docxRun formats text into a Word <w:r>, emitting <w:br/> for embedded newlines.
func docxRun(text string, bold bool) string {
	rPr := ""
	if bold {
		rPr = `<w:rPr><w:b/></w:rPr>`
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	var inner strings.Builder
	for i, ln := range lines {
		if i > 0 {
			inner.WriteString(`<w:br/>`)
		}
		inner.WriteString(`<w:t xml:space="preserve">`)
		inner.WriteString(escapeXML(ln))
		inner.WriteString(`</w:t>`)
	}
	return fmt.Sprintf(`<w:r>%s%s</w:r>`, rPr, inner.String())
}

// docxDelRun formats deleted text into a Word <w:r> using <w:delText>, preserving embedded line breaks.
func docxDelRun(text string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	var inner strings.Builder
	for i, ln := range lines {
		if i > 0 {
			inner.WriteString(`<w:br/>`)
		}
		inner.WriteString(`<w:delText xml:space="preserve">`)
		inner.WriteString(escapeXML(ln))
		inner.WriteString(`</w:delText>`)
	}
	return fmt.Sprintf(`<w:r>%s</w:r>`, inner.String())
}

// escapeXML strips illegal XML 1.0 control characters before XML-escaping so Word never shows a repair dialog.
func escapeXML(s string) string {
	var clean strings.Builder
	clean.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r != 0xFFFE && r != 0xFFFF) {
			clean.WriteRune(r)
		}
	}
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(clean.String()))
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
