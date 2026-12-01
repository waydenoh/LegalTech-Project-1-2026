package exporter

import (
	"bytes"
	"fmt"
	"strings"
)

type pdfLine struct {
	text       string
	bold       bool
	fontSize   float64
	colorRGB   string // e.g. "0.1 0.1 0.1"
	spaceAfter float64
}

// buildPDF generates a clean, multi-page A4 PDF 1.4 document using pure Go (zero external dependencies).
// In "redlined" mode, it appends a formatted Revision Summary showing removed and inserted clauses.
func buildPDF(opts DocumentExportOptions) ([]byte, error) {
	lines := make([]pdfLine, 0, 128)

	// Render finalized contract body
	rawLines := splitContractParagraphs(opts.FinalizedText)
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			lines = append(lines, pdfLine{text: "", fontSize: 10.5, spaceAfter: 6})
			continue
		}
		heading := isHeadingLine(trimmed)
		fontSize := 10.5
		maxChars := 88
		color := "0.12 0.14 0.18"
		if heading {
			fontSize = 11.5
			maxChars = 76
			color = "0.05 0.07 0.10"
		}

		wrapped := wrapText(sanitizePDFText(trimmed), maxChars)
		for idx, wl := range wrapped {
			after := 4.0
			if idx == len(wrapped)-1 {
				if heading {
					after = 7.0
				} else {
					after = 8.0
				}
			}
			lines = append(lines, pdfLine{
				text:       wl,
				bold:       heading,
				fontSize:   fontSize,
				colorRGB:   color,
				spaceAfter: after,
			})
		}
	}

	// In redlined mode, append color-coded revision ledger
	if opts.Mode == "redlined" && len(opts.AppliedEdits) > 0 {
		lines = append(lines,
			pdfLine{text: "", fontSize: 10.5, spaceAfter: 10},
			pdfLine{text: "APPLIED PLAYBOOK REDLINES & REVISION LOG", bold: true, fontSize: 12, colorRGB: "0.05 0.07 0.10", spaceAfter: 10},
		)
		for i, ed := range opts.AppliedEdits {
			header := fmt.Sprintf("%d. [%s] %s (%s)", i+1, ed.RuleID, ed.RuleTitle, ed.ActionType)
			for _, wl := range wrapText(sanitizePDFText(header), 80) {
				lines = append(lines, pdfLine{text: wl, bold: true, fontSize: 10.5, colorRGB: "0.12 0.14 0.18", spaceAfter: 4})
			}
			if strings.TrimSpace(ed.OriginalQuote) != "" {
				for _, wl := range wrapText(sanitizePDFText("REMOVED: "+ed.OriginalQuote), 86) {
					lines = append(lines, pdfLine{text: wl, fontSize: 9.5, colorRGB: "0.72 0.14 0.14", spaceAfter: 3})
				}
			}
			for _, wl := range wrapText(sanitizePDFText("INSERTED: "+ed.ProposedClause), 86) {
				lines = append(lines, pdfLine{text: wl, fontSize: 9.5, colorRGB: "0.06 0.48 0.30", spaceAfter: 3})
			}
			if strings.TrimSpace(ed.NegotiationNote) != "" {
				for _, wl := range wrapText(sanitizePDFText("NOTE: "+ed.NegotiationNote), 86) {
					lines = append(lines, pdfLine{text: wl, fontSize: 9.0, colorRGB: "0.35 0.38 0.45", spaceAfter: 4})
				}
			}
			lines = append(lines, pdfLine{text: "", fontSize: 9.0, spaceAfter: 6})
		}
	}

	// Paginate lines onto A4 pages (595 x 842 pt)
	const (
		pageW     = 595.0
		pageH     = 842.0
		marginX   = 56.0
		marginTop = 58.0
		marginBot = 58.0
	)

	var pages [][]pdfLine
	var curPage []pdfLine
	curY := pageH - marginTop

	for _, ln := range lines {
		lineHeight := ln.fontSize + ln.spaceAfter
		if curY-lineHeight < marginBot && len(curPage) > 0 {
			pages = append(pages, curPage)
			curPage = nil
			curY = pageH - marginTop
		}
		curPage = append(curPage, ln)
		curY -= lineHeight
	}
	if len(curPage) > 0 || len(pages) == 0 {
		pages = append(pages, curPage)
	}

	// Assemble PDF objects:
	// 1: Catalog
	// 2: Pages
	// 3: Font F1 (Helvetica)
	// 4: Font F2 (Helvetica-Bold)
	// 5..: Alternating Page & Content stream objects
	var objects []string
	objects = append(objects, "") // placeholder 1: Catalog
	objects = append(objects, "") // placeholder 2: Pages
	objects = append(objects, `<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>`)
	objects = append(objects, `<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>`)

	var pageObjIDs []string
	totalPages := len(pages)

	for pIdx, pLines := range pages {
		var stream bytes.Buffer
		y := pageH - marginTop

		for _, ln := range pLines {
			if ln.text != "" {
				fontName := "/F1"
				if ln.bold {
					fontName = "/F2"
				}
				stream.WriteString(fmt.Sprintf("BT %s %.1f Tf %s rg %.2f %.2f Td (%s) Tj ET\n",
					fontName, ln.fontSize, ln.colorRGB, marginX, y, escapePDFLiteral(ln.text)))
			}
			y -= (ln.fontSize + ln.spaceAfter)
		}

		// Subtle footer with page number
		footerText := fmt.Sprintf("Page %d of %d", pIdx+1, totalPages)
		stream.WriteString(fmt.Sprintf("BT /F1 8.5 Tf 0.45 0.48 0.54 rg %.2f 32.00 Td (%s) Tj ET\n",
			pageW-marginX-52, escapePDFLiteral(footerText)))

		contentObjID := len(objects) + 1
		streamBytes := stream.Bytes()
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(streamBytes), string(streamBytes)))

		pageObjID := len(objects) + 1
		objects = append(objects, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>",
			pageW, pageH, contentObjID,
		))
		pageObjIDs = append(pageObjIDs, fmt.Sprintf("%d 0 R", pageObjID))
	}

	objects[0] = `<< /Type /Catalog /Pages 2 0 R >>`
	objects[1] = fmt.Sprintf(`<< /Type /Pages /Kids [%s] /Count %d >>`, strings.Join(pageObjIDs, " "), len(pageObjIDs))

	// Write complete PDF with accurate xref table
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")

	offsets := make([]int, len(objects)+1)
	for i, body := range objects {
		objNum := i + 1
		offsets[objNum] = out.Len()
		out.WriteString(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", objNum, body))
	}

	xrefPos := out.Len()
	out.WriteString(fmt.Sprintf("xref\n0 %d\n", len(objects)+1))
	out.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objects); i++ {
		out.WriteString(fmt.Sprintf("%010d 00000 n \n", offsets[i]))
	}

	out.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefPos))
	return out.Bytes(), nil
}

func wrapText(text string, maxChars int) []string {
	if len(text) <= maxChars {
		return []string{text}
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	var cur strings.Builder
	for _, w := range words {
		if cur.Len() == 0 {
			cur.WriteString(w)
			continue
		}
		if cur.Len()+1+len(w) <= maxChars {
			cur.WriteByte(' ')
			cur.WriteString(w)
		} else {
			lines = append(lines, cur.String())
			cur.Reset()
			cur.WriteString(w)
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

func sanitizePDFText(s string) string {
	replacer := strings.NewReplacer(
		"\u2014", "--",
		"\u2013", "-",
		"\u2018", "'",
		"\u2019", "'",
		"\u201C", `"`,
		"\u201D", `"`,
		"\u2022", "*",
		"\u00A0", " ",
		"\t", "    ",
	)
	s = replacer.Replace(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 32 && r <= 126 {
			b.WriteRune(r)
		} else if r >= 160 && r <= 255 {
			b.WriteByte(byte(r))
		}
	}
	return b.String()
}

func escapePDFLiteral(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `(`, `\(`)
	s = strings.ReplaceAll(s, `)`, `\)`)
	return s
}
