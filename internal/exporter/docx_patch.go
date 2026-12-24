package exporter

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	reExistingRevID = regexp.MustCompile(`w:id="(\d+)"`)
	rePPrBlock      = regexp.MustCompile(`(?s)<w:pPr\b[^>]*>.*?</w:pPr>`)
	reRPrBlock      = regexp.MustCompile(`(?s)<w:rPr\b[^>]*>.*?</w:rPr>`)
)

// patchOriginalDOCX attempts in-place XML patching on an uploaded .docx archive so original
// styles, headers, footers, numbering, tables, and margins are preserved intact.
// Returns an error if patching cannot be performed cleanly, allowing the caller to fall back
// safely to the clean OpenXML generator.
func patchOriginalDOCX(opts DocumentExportOptions) ([]byte, error) {
	if len(opts.OriginalDOCX) == 0 {
		return nil, errors.New("no original docx bytes supplied")
	}

	// If user made manual edits with zero applied redlines, rebuild clean DOCX from FinalizedText
	// so manual edits are never silently lost.
	if len(opts.AppliedEdits) == 0 && strings.TrimSpace(opts.FinalizedText) != strings.TrimSpace(opts.OriginalText) {
		return nil, errors.New("manual text edits without tracked redlines; using clean docx builder")
	}

	zr, err := zip.NewReader(bytes.NewReader(opts.OriginalDOCX), int64(len(opts.OriginalDOCX)))
	if err != nil {
		return nil, fmt.Errorf("open original docx zip: %w", err)
	}

	var docXMLBytes []byte
	var settingsXMLBytes []byte
	for _, f := range zr.File {
		switch f.Name {
		case "word/document.xml":
			b, err := readZipFileLimited(f, 50<<20)
			if err != nil {
				return nil, err
			}
			docXMLBytes = b
		case "word/settings.xml":
			b, err := readZipFileLimited(f, 5<<20)
			if err != nil {
				return nil, err
			}
			settingsXMLBytes = b
		}
	}
	if len(docXMLBytes) == 0 {
		return nil, errors.New("original docx missing word/document.xml")
	}

	patchedDocXML, err := patchWordDocumentXML(string(docXMLBytes), opts)
	if err != nil {
		return nil, err
	}

	// Validate patched XML strictly before emitting so Word never opens a corrupted file
	var checkDoc any
	if err := xml.Unmarshal([]byte(patchedDocXML), &checkDoc); err != nil {
		return nil, fmt.Errorf("patched word/document.xml failed XML validation: %w", err)
	}

	var patchedSettingsXML string
	if opts.Mode == "redlined" && len(settingsXMLBytes) > 0 {
		s := string(settingsXMLBytes)
		if !strings.Contains(s, "w:trackRevisions") {
			if idx := strings.LastIndex(s, "</w:settings>"); idx > 0 {
				s = s[:idx] + "<w:trackRevisions/>" + s[idx:]
			}
		}
		var checkSet any
		if err := xml.Unmarshal([]byte(s), &checkSet); err == nil {
			patchedSettingsXML = s
		}
	}

	// Copy every entry from original ZIP (preserving themes, headers, footers, numbering, styles, media)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			w, err := zw.Create(f.Name)
			if err != nil {
				return nil, err
			}
			if _, err := w.Write([]byte(patchedDocXML)); err != nil {
				return nil, err
			}
			continue
		}
		if f.Name == "word/settings.xml" && patchedSettingsXML != "" {
			w, err := zw.Create(f.Name)
			if err != nil {
				return nil, err
			}
			if _, err := w.Write([]byte(patchedSettingsXML)); err != nil {
				return nil, err
			}
			continue
		}

		// Preserve original archive entry verbatim
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		hdr := f.FileHeader
		w, err := zw.CreateHeader(&hdr)
		if err != nil {
			rc.Close()
			return nil, err
		}
		_, copyErr := io.Copy(w, io.LimitReader(rc, 50<<20))
		rc.Close()
		if copyErr != nil {
			return nil, copyErr
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func patchWordDocumentXML(docXML string, opts DocumentExportOptions) (string, error) {
	if len(opts.AppliedEdits) == 0 {
		return docXML, nil
	}

	nowISO := time.Now().UTC().Format(time.RFC3339)
	revID := nextRevisionID(docXML)
	useTracked := strings.EqualFold(opts.Mode, "redlined")

	replaceEdits := make([]AppliedEdit, 0)
	insertEdits := make([]AppliedEdit, 0)
	for _, ed := range opts.AppliedEdits {
		if strings.EqualFold(ed.ActionType, "REPLACE") && strings.TrimSpace(ed.OriginalQuote) != "" {
			replaceEdits = append(replaceEdits, ed)
		} else {
			insertEdits = append(insertEdits, ed)
		}
	}
	matched := make([]bool, len(replaceEdits))

	// Walk through every leaf <w:p ...>...</w:p> element in document.xml
	var out strings.Builder
	out.Grow(len(docXML) + 2048)

	pos := 0
	for pos < len(docXML) {
		pStart, pEnd, ok := findNextLeafParagraph(docXML, pos)
		if !ok {
			out.WriteString(docXML[pos:])
			break
		}

		out.WriteString(docXML[pos:pStart])
		paraXML := docXML[pStart:pEnd]
		paraText := extractParagraphVisibleText(paraXML)

		// Find all unmatched REPLACE edits inside this paragraph
		var spans []paraEditSpan
		for idx, ed := range replaceEdits {
			if matched[idx] {
				continue
			}
			if s, e, found := findFlexibleSpan(paraText, ed.OriginalQuote); found {
				spans = append(spans, paraEditSpan{start: s, end: e, edit: ed})
				matched[idx] = true
			}
		}

		if len(spans) == 0 {
			// Untouched paragraph: preserve original XML byte-for-byte
			out.WriteString(paraXML)
			pos = pEnd
			continue
		}

		// Sort non-overlapping spans left-to-right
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
				insertEdits = append(insertEdits, sp.edit)
				continue
			}
			nonOverlapping = append(nonOverlapping, sp)
			cursor = sp.end
		}

		// Preserve original <w:p ...> opening tag, <w:pPr>, and base <w:rPr>
		openEnd := strings.IndexByte(paraXML, '>')
		if openEnd < 0 {
			out.WriteString(paraXML)
			pos = pEnd
			continue
		}
		openTag := paraXML[:openEnd+1]
		pPr := rePPrBlock.FindString(paraXML)
		baseRPr := reRPrBlock.FindString(paraXML)

		var rebuilt strings.Builder
		rebuilt.WriteString(openTag)
		rebuilt.WriteString(pPr)

		textPos := 0
		for _, sp := range nonOverlapping {
			if sp.start > textPos {
				rebuilt.WriteString(docxRunWithRPr(paraText[textPos:sp.start], baseRPr))
			}
			if useTracked {
				deletedText := paraText[sp.start:sp.end]
				rebuilt.WriteString(fmt.Sprintf(
					`<w:del w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:del>`,
					revID, nowISO, docxDelRunWithRPr(deletedText, baseRPr),
				))
				revID++
				rebuilt.WriteString(fmt.Sprintf(
					`<w:ins w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:ins>`,
					revID, nowISO, docxRunWithRPr(sp.edit.ProposedClause, baseRPr),
				))
				revID++
			} else {
				rebuilt.WriteString(docxRunWithRPr(sp.edit.ProposedClause, baseRPr))
			}
			textPos = sp.end
		}
		if textPos < len(paraText) {
			rebuilt.WriteString(docxRunWithRPr(paraText[textPos:], baseRPr))
		}
		rebuilt.WriteString(`</w:p>`)

		out.WriteString(rebuilt.String())
		pos = pEnd
	}

	// Unmatched REPLACE edits fall back to INSERT clauses so no accepted edit is ever dropped
	for idx, ed := range replaceEdits {
		if !matched[idx] {
			insertEdits = append(insertEdits, ed)
		}
	}

	resultXML := out.String()

	// Append INSERT clauses cleanly right before <w:sectPr or </w:body>
	if len(insertEdits) > 0 {
		var insBuf strings.Builder
		if useTracked {
			insBuf.WriteString(docxParagraph("ADDED STATUTORY & PLAYBOOK CLAUSES", true))
		}
		for _, ed := range insertEdits {
			heading := fmt.Sprintf("%s", strings.ToUpper(ed.RuleTitle))
			if useTracked {
				heading = fmt.Sprintf("[%s] %s", ed.RuleID, ed.RuleTitle)
				insBuf.WriteString(fmt.Sprintf(
					`<w:p><w:pPr><w:spacing w:before="140" w:after="60"/></w:pPr><w:ins w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:ins></w:p>`,
					revID, nowISO, docxRun(heading, true),
				))
				revID++
				for _, subLine := range splitContractParagraphs(ed.ProposedClause) {
					if strings.TrimSpace(subLine) == "" {
						continue
					}
					insBuf.WriteString(fmt.Sprintf(
						`<w:p><w:pPr><w:spacing w:after="120" w:line="276" w:lineRule="auto"/></w:pPr><w:ins w:id="%d" w:author="Legal Llama" w:date="%s">%s</w:ins></w:p>`,
						revID, nowISO, docxRun(subLine, false),
					))
					revID++
				}
			} else {
				insBuf.WriteString(docxParagraph(heading, true))
				for _, subLine := range splitContractParagraphs(ed.ProposedClause) {
					if strings.TrimSpace(subLine) == "" {
						continue
					}
					insBuf.WriteString(docxParagraph(subLine, false))
				}
			}
		}

		insertAnchor := strings.LastIndex(resultXML, "<w:sectPr")
		if insertAnchor < 0 {
			insertAnchor = strings.LastIndex(resultXML, "</w:body>")
		}
		if insertAnchor < 0 {
			return "", errors.New("could not find </w:body> insertion point in word/document.xml")
		}
		resultXML = resultXML[:insertAnchor] + insBuf.String() + resultXML[insertAnchor:]
	}

	return resultXML, nil
}

// findNextLeafParagraph finds the next <w:p ...>...</w:p> that does not contain nested <w:p> elements.
func findNextLeafParagraph(s string, from int) (start, end int, ok bool) {
	i := from
	for i < len(s) {
		idx := strings.Index(s[i:], "<w:p")
		if idx < 0 {
			return 0, 0, false
		}
		candStart := i + idx
		afterTag := candStart + 4
		if afterTag >= len(s) {
			return 0, 0, false
		}
		// Must be <w:p> or <w:p ...>, NOT <w:pPr>, <w:pStyle>, <w:pBdr>, etc.
		ch := s[afterTag]
		if ch != '>' && ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' && ch != '/' {
			i = afterTag
			continue
		}
		// Self-closing <w:p/> has no text
		gt := strings.IndexByte(s[candStart:], '>')
		if gt < 0 {
			return 0, 0, false
		}
		if s[candStart+gt-1] == '/' {
			i = candStart + gt + 1
			continue
		}

		closeIdx := strings.Index(s[candStart+gt+1:], "</w:p>")
		if closeIdx < 0 {
			return 0, 0, false
		}
		candEnd := candStart + gt + 1 + closeIdx + len("</w:p>")

		// Skip paragraphs that contain nested <w:p> (e.g., text boxes)
		inner := s[candStart+gt+1 : candEnd-len("</w:p>")]
		if containsOpenWParagraph(inner) {
			i = candStart + gt + 1
			continue
		}
		return candStart, candEnd, true
	}
	return 0, 0, false
}

func containsOpenWParagraph(inner string) bool {
	i := 0
	for i < len(inner) {
		idx := strings.Index(inner[i:], "<w:p")
		if idx < 0 {
			return false
		}
		after := i + idx + 4
		if after < len(inner) {
			ch := inner[after]
			if ch == '>' || ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '/' {
				return true
			}
		}
		i = after
	}
	return false
}

func extractParagraphVisibleText(paraXML string) string {
	dec := xml.NewDecoder(strings.NewReader(paraXML))
	var b strings.Builder
	delDepth := 0
	inText := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "del":
				delDepth++
			case "t":
				if delDepth == 0 {
					inText = true
				}
			case "tab":
				if delDepth == 0 {
					b.WriteString("\t")
				}
			case "br", "cr":
				if delDepth == 0 {
					b.WriteString("\n")
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "del":
				if delDepth > 0 {
					delDepth--
				}
			}
		case xml.CharData:
			if inText && delDepth == 0 {
				b.Write(t)
			}
		}
	}
	return b.String()
}

func nextRevisionID(docXML string) int {
	maxID := 0
	for _, m := range reExistingRevID.FindAllStringSubmatch(docXML, -1) {
		if v, err := strconv.Atoi(m[1]); err == nil && v > maxID {
			maxID = v
		}
	}
	return maxID + 1
}

func docxRunWithRPr(text, rPr string) string {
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

func docxDelRunWithRPr(text, rPr string) string {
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
	return fmt.Sprintf(`<w:r>%s%s</w:r>`, rPr, inner.String())
}

func readZipFileLimited(f *zip.File, maxBytes int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxBytes))
}
