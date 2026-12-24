package parser

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// extractPDF extracts selectable text from standard PDF files using pure Go (zero CGo / external binaries).
// Supports uncompressed and FlateDecode content streams, literal strings, hex strings, TJ arrays, and ToUnicode CMaps.
func extractPDF(data []byte) (string, error) {
	if !bytes.HasPrefix(data, []byte("%PDF")) {
		return "", errors.New("file does not have a valid %PDF header")
	}

	// Detect password-protected / encrypted PDFs early with a clear, actionable message
	if bytes.Contains(data, []byte("/Encrypt")) {
		return "", errors.New("this PDF is encrypted or password-protected; remove the password or save an unprotected copy before uploading")
	}

	// Collect all streams in the PDF
	streams := extractAllPDFStreams(data)
	if len(streams) == 0 {
		return "", errors.New("no readable text streams found in this PDF (it may be a scanned image). Please upload a text-based PDF or .docx file")
	}

	// Pass 1: Build merged ToUnicode CMap table (if any CMap streams exist)
	cmap := make(map[string]string)
	for _, st := range streams {
		if bytes.Contains(st, []byte("begincmap")) || bytes.Contains(st, []byte("beginbfchar")) || bytes.Contains(st, []byte("beginbfrange")) {
			parseCMap(string(st), cmap)
		}
	}

	// Pass 2: Extract text from BT ... ET text blocks across content streams
	var out strings.Builder
	for _, st := range streams {
		if !bytes.Contains(st, []byte("BT")) || !bytes.Contains(st, []byte("ET")) {
			continue
		}
		// Skip CMap or metadata streams
		if bytes.Contains(st, []byte("begincmap")) || bytes.Contains(st, []byte("<x:xmpmeta")) {
			continue
		}
		extracted := extractTextFromContentStream(st, cmap)
		if strings.TrimSpace(extracted) != "" {
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
			out.WriteString(extracted)
		}
	}

	return out.String(), nil
}

// extractAllPDFStreams locates every stream...endstream block and decompresses FlateDecode streams safely.
func extractAllPDFStreams(data []byte) [][]byte {
	var results [][]byte
	pos := 0
	n := len(data)

	for pos < n {
		idx := bytes.Index(data[pos:], []byte("stream"))
		if idx == -1 {
			break
		}
		streamKeywordPos := pos + idx

		// Ensure "stream" is not part of "endstream" or another identifier
		if streamKeywordPos > 0 {
			prev := data[streamKeywordPos-1]
			if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') {
				pos = streamKeywordPos + 6
				continue
			}
		}

		// Find preceding dictionary snippet (up to 512 bytes back) to check /Filter
		dictStart := streamKeywordPos - 512
		if dictStart < 0 {
			dictStart = 0
		}
		dictChunk := data[dictStart:streamKeywordPos]

		// Advance past "stream" and its mandatory EOL (\r\n or \n)
		bodyStart := streamKeywordPos + 6
		if bodyStart < n && data[bodyStart] == '\r' {
			bodyStart++
		}
		if bodyStart < n && data[bodyStart] == '\n' {
			bodyStart++
		} else {
			pos = streamKeywordPos + 6
			continue
		}

		endIdx := bytes.Index(data[bodyStart:], []byte("endstream"))
		if endIdx == -1 {
			break
		}
		bodyEnd := bodyStart + endIdx
		rawStream := bytes.TrimRight(data[bodyStart:bodyEnd], "\r\n")

		// Decompress if FlateDecode is declared (or try zlib if it starts with 0x78)
		isFlate := bytes.Contains(dictChunk, []byte("/FlateDecode"))
		isImage := bytes.Contains(dictChunk, []byte("/Subtype /Image")) || bytes.Contains(dictChunk, []byte("/Subtype/Image"))
		if !isImage && len(rawStream) > 0 {
			if isFlate {
				if decompressed, ok := tryZlibDecompress(rawStream); ok {
					results = append(results, decompressed)
				}
			} else {
				results = append(results, rawStream)
			}
		}

		pos = bodyEnd + len("endstream")
	}
	return results
}

func tryZlibDecompress(raw []byte) ([]byte, bool) {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	defer zr.Close()
	// Cap single decompressed stream at 15 MB
	out, err := io.ReadAll(io.LimitReader(zr, 15<<20))
	if err != nil && len(out) == 0 {
		return nil, false
	}
	return out, true
}

var (
	reBFCharBlock  = regexp.MustCompile(`(?s)beginbfchar(.*?)endbfchar`)
	reBFRangeBlock = regexp.MustCompile(`(?s)beginbfrange(.*?)endbfrange`)
	reHexToken     = regexp.MustCompile(`<([0-9A-Fa-f]+)>`)
)

func parseCMap(s string, cmap map[string]string) {
	for _, m := range reBFCharBlock.FindAllStringSubmatch(s, -1) {
		lines := strings.Split(m[1], "\n")
		for _, line := range lines {
			toks := reHexToken.FindAllStringSubmatch(line, -1)
			if len(toks) >= 2 {
				src := strings.ToUpper(toks[0][1])
				dst := decodePDFHexToUTF8(toks[1][1])
				if dst != "" {
					cmap[src] = dst
				}
			}
		}
	}

	for _, m := range reBFRangeBlock.FindAllStringSubmatch(s, -1) {
		lines := strings.Split(m[1], "\n")
		for _, line := range lines {
			toks := reHexToken.FindAllStringSubmatch(line, -1)
			if len(toks) >= 3 && !strings.Contains(line, "[") {
				startCode, err1 := strconv.ParseUint(toks[0][1], 16, 32)
				endCode, err2 := strconv.ParseUint(toks[1][1], 16, 32)
				dstStart, err3 := strconv.ParseUint(toks[2][1], 16, 32)
				if err1 == nil && err2 == nil && err3 == nil && endCode >= startCode && endCode-startCode <= 512 {
					hexLen := len(toks[0][1])
					for c := startCode; c <= endCode; c++ {
						srcKey := strings.ToUpper(fmtHexPadded(c, hexLen))
						r := rune(dstStart + (c - startCode))
						cmap[srcKey] = string(r)
					}
				}
			}
		}
	}
}

func fmtHexPadded(v uint64, width int) string {
	h := strings.ToUpper(strconv.FormatUint(v, 16))
	for len(h) < width {
		h = "0" + h
	}
	return h
}

func decodePDFHexToUTF8(hexStr string) string {
	if len(hexStr)%2 != 0 {
		hexStr += "0"
	}
	raw, err := hex.DecodeString(hexStr)
	if err != nil || len(raw) == 0 {
		return ""
	}
	if len(raw) >= 2 && len(raw)%2 == 0 {
		u16 := make([]uint16, len(raw)/2)
		for i := 0; i < len(raw); i += 2 {
			u16[i/2] = uint16(raw[i])<<8 | uint16(raw[i+1])
		}
		return string(utf16.Decode(u16))
	}
	return string(raw)
}

type pdfToken struct {
	kind string // "lit", "hex", "arr", "op", "num"
	val  string
	arr  []pdfToken
}

func extractTextFromContentStream(stream []byte, cmap map[string]string) string {
	var out strings.Builder
	inText := false
	var operands []pdfToken

	i := 0
	n := len(stream)

	for i < n {
		// Skip whitespace
		for i < n && isPDFSpace(stream[i]) {
			i++
		}
		if i >= n {
			break
		}

		ch := stream[i]
		if ch == '%' {
			for i < n && stream[i] != '\n' && stream[i] != '\r' {
				i++
			}
			continue
		}

		if ch == '(' {
			lit, next := readPDFLiteral(stream, i)
			operands = append(operands, pdfToken{kind: "lit", val: lit})
			i = next
			continue
		}

		if ch == '<' {
			if i+1 < n && stream[i+1] == '<' {
				i += 2
				continue
			}
			hx, next := readPDFHex(stream, i)
			operands = append(operands, pdfToken{kind: "hex", val: hx})
			i = next
			continue
		}

		if ch == '>' {
			i++
			continue
		}

		if ch == '[' {
			arr, next := readPDFArray(stream, i)
			operands = append(operands, pdfToken{kind: "arr", arr: arr})
			i = next
			continue
		}

		if ch == '/' {
			// Name token
			start := i
			i++
			for i < n && !isPDFDelimiter(stream[i]) && !isPDFSpace(stream[i]) {
				i++
			}
			operands = append(operands, pdfToken{kind: "op", val: string(stream[start:i])})
			continue
		}

		// Number or Operator
		start := i
		for i < n && !isPDFDelimiter(stream[i]) && !isPDFSpace(stream[i]) {
			i++
		}
		word := string(stream[start:i])

		switch word {
		case "BT":
			inText = true
			operands = operands[:0]
		case "ET":
			if inText && out.Len() > 0 {
				out.WriteString("\n")
			}
			inText = false
			operands = operands[:0]
		case "Tj":
			if inText && len(operands) > 0 {
				out.WriteString(decodeTokenText(operands[len(operands)-1], cmap))
			}
			operands = operands[:0]
		case "'", "\"":
			if inText && len(operands) > 0 {
				out.WriteString("\n")
				out.WriteString(decodeTokenText(operands[len(operands)-1], cmap))
			}
			operands = operands[:0]
		case "TJ":
			if inText && len(operands) > 0 && operands[len(operands)-1].kind == "arr" {
				for _, item := range operands[len(operands)-1].arr {
					switch item.kind {
					case "lit", "hex":
						out.WriteString(decodeTokenText(item, cmap))
					case "num":
						if f, err := strconv.ParseFloat(item.val, 64); err == nil && f < -120 {
							out.WriteString(" ")
						}
					}
				}
			}
			operands = operands[:0]
		case "T*":
			if inText {
				out.WriteString("\n")
			}
			operands = operands[:0]
		case "Td", "TD":
			if inText && len(operands) >= 2 {
				ty, err := strconv.ParseFloat(operands[len(operands)-1].val, 64)
				if err == nil && (ty < -2 || ty > 2) {
					out.WriteString("\n")
				} else if out.Len() > 0 {
					out.WriteString(" ")
				}
			}
			operands = operands[:0]
		case "Tm":
			if inText && out.Len() > 0 {
				out.WriteString("\n")
			}
			operands = operands[:0]
		default:
			if isPDFNumber(word) {
				operands = append(operands, pdfToken{kind: "num", val: word})
			} else {
				// Other graphics/state operator resets operands
				operands = operands[:0]
			}
		}
	}

	return out.String()
}

func decodeTokenText(tok pdfToken, cmap map[string]string) string {
	switch tok.kind {
	case "lit":
		return tok.val
	case "hex":
		hx := strings.ToUpper(tok.val)
		if len(cmap) > 0 {
			// Try 4-hex-digit (2-byte) then 2-hex-digit (1-byte) CMap lookup
			if len(hx)%4 == 0 {
				var b strings.Builder
				matched := 0
				for i := 0; i < len(hx); i += 4 {
					if v, ok := cmap[hx[i:i+4]]; ok {
						b.WriteString(v)
						matched++
					}
				}
				if matched > 0 {
					return b.String()
				}
			}
			if len(hx)%2 == 0 {
				var b strings.Builder
				matched := 0
				for i := 0; i < len(hx); i += 2 {
					if v, ok := cmap[hx[i:i+2]]; ok {
						b.WriteString(v)
						matched++
					}
				}
				if matched > 0 {
					return b.String()
				}
			}
		}
		// Fallback: decode raw ASCII or UTF-16BE
		if len(hx)%2 != 0 {
			hx += "0"
		}
		raw, err := hex.DecodeString(hx)
		if err != nil {
			return ""
		}
		if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
			return decodePDFHexToUTF8(hx[4:])
		}
		var clean strings.Builder
		for _, b := range raw {
			if b >= 32 && b <= 126 || b == '\n' || b == '\t' {
				clean.WriteByte(b)
			}
		}
		return clean.String()
	}
	return ""
}

func readPDFLiteral(data []byte, start int) (string, int) {
	var b strings.Builder
	depth := 0
	i := start
	n := len(data)
	for i < n {
		ch := data[i]
		if ch == '(' {
			if depth > 0 {
				b.WriteByte('(')
			}
			depth++
			i++
			continue
		}
		if ch == ')' {
			depth--
			i++
			if depth <= 0 {
				break
			}
			b.WriteByte(')')
			continue
		}
		if ch == '\\' && i+1 < n {
			i++
			esc := data[i]
			switch esc {
			case 'n':
				b.WriteByte('\n')
				i++
			case 'r':
				b.WriteByte('\r')
				i++
			case 't':
				b.WriteByte('\t')
				i++
			case 'b':
				b.WriteByte('\b')
				i++
			case 'f':
				b.WriteByte('\f')
				i++
			case '(', ')', '\\':
				b.WriteByte(esc)
				i++
			case '\r':
				i++
				if i < n && data[i] == '\n' {
					i++
				}
			case '\n':
				i++
			default:
				// Octal escape up to 3 digits
				if esc >= '0' && esc <= '7' {
					octEnd := i + 1
					for octEnd < n && octEnd < i+3 && data[octEnd] >= '0' && data[octEnd] <= '7' {
						octEnd++
					}
					if val, err := strconv.ParseInt(string(data[i:octEnd]), 8, 32); err == nil {
						b.WriteByte(byte(val))
					}
					i = octEnd
				} else {
					b.WriteByte(esc)
					i++
				}
			}
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), i
}

func readPDFHex(data []byte, start int) (string, int) {
	var b strings.Builder
	i := start + 1
	n := len(data)
	for i < n && data[i] != '>' {
		if !isPDFSpace(data[i]) {
			b.WriteByte(data[i])
		}
		i++
	}
	if i < n && data[i] == '>' {
		i++
	}
	return b.String(), i
}

func readPDFArray(data []byte, start int) ([]pdfToken, int) {
	var items []pdfToken
	i := start + 1
	n := len(data)
	for i < n {
		for i < n && isPDFSpace(data[i]) {
			i++
		}
		if i >= n || data[i] == ']' {
			if i < n {
				i++
			}
			break
		}
		switch data[i] {
		case '(':
			lit, next := readPDFLiteral(data, i)
			items = append(items, pdfToken{kind: "lit", val: lit})
			i = next
		case '<':
			hx, next := readPDFHex(data, i)
			items = append(items, pdfToken{kind: "hex", val: hx})
			i = next
		default:
			tokStart := i
			for i < n && !isPDFSpace(data[i]) && !isPDFDelimiter(data[i]) {
				i++
			}
			w := string(data[tokStart:i])
			if isPDFNumber(w) {
				items = append(items, pdfToken{kind: "num", val: w})
			}
			if i == tokStart {
				i++
			}
		}
	}
	return items, i
}

func isPDFSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f' || b == 0
}

func isPDFDelimiter(b byte) bool {
	return b == '(' || b == ')' || b == '<' || b == '>' || b == '[' || b == ']' || b == '{' || b == '}' || b == '/' || b == '%'
}

func isPDFNumber(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}
