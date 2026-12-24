package reviewer

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MatchContractSpan locates quote inside contractText and returns the exact byte span [start, end)
// and verbatim substring from contractText.
//
// Matching strategy:
//  1. Fast exact substring match.
//  2. Normalized match that treats smart quotes (“”, ‘’), dashes (–, —), non-breaking spaces,
//     and arbitrary whitespace/newline runs as equivalent while mapping offsets back to contractText.
//  3. Case-insensitive normalized match as a final fallback.
func MatchContractSpan(contractText, quote string) (start, end int, matched string, ok bool) {
	q := strings.TrimSpace(quote)
	if q == "" || contractText == "" {
		return 0, 0, "", false
	}

	// 1. Exact match
	if idx := strings.Index(contractText, q); idx >= 0 {
		return idx, idx + len(q), q, true
	}

	// 2. Normalized match with exact source byte-offset map
	normText, byteStarts, byteEnds := normalizeWithOffsets(contractText, false)
	normQuote, _, _ := normalizeWithOffsets(q, false)
	if normQuote != "" {
		if idx := strings.Index(normText, normQuote); idx >= 0 {
			origStart := byteStarts[idx]
			origEnd := byteEnds[idx+len(normQuote)-1]
			if origStart >= 0 && origEnd <= len(contractText) && origStart < origEnd {
				return origStart, origEnd, contractText[origStart:origEnd], true
			}
		}
	}

	// 3. Case-insensitive normalized match
	normTextLower, byteStartsL, byteEndsL := normalizeWithOffsets(contractText, true)
	normQuoteLower, _, _ := normalizeWithOffsets(q, true)
	if normQuoteLower != "" {
		if idx := strings.Index(normTextLower, normQuoteLower); idx >= 0 {
			origStart := byteStartsL[idx]
			origEnd := byteEndsL[idx+len(normQuoteLower)-1]
			if origStart >= 0 && origEnd <= len(contractText) && origStart < origEnd {
				return origStart, origEnd, contractText[origStart:origEnd], true
			}
		}
	}

	return 0, 0, "", false
}

// normalizeWithOffsets maps punctuation variants and collapses whitespace runs to single ASCII spaces,
// recording the original [start, end) byte index in src for every emitted byte in the normalized string.
func normalizeWithOffsets(src string, lower bool) (norm string, starts []int, ends []int) {
	var b strings.Builder
	b.Grow(len(src))
	starts = make([]int, 0, len(src))
	ends = make([]int, 0, len(src))

	lastWasSpace := true // trims leading whitespace cleanly
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRuneInString(src[i:])
		next := i + size

		if unicode.IsSpace(r) || r == '\u00A0' || r == '\u200B' || r == '\uFEFF' {
			if !lastWasSpace {
				b.WriteByte(' ')
				starts = append(starts, i)
				ends = append(ends, next)
				lastWasSpace = true
			} else if len(ends) > 0 {
				// Extend end offset of previous space run
				ends[len(ends)-1] = next
			}
			i = next
			continue
		}

		lastWasSpace = false
		mapped := normalizeRune(r)
		if lower {
			mapped = unicode.ToLower(mapped)
		}

		var tmp [utf8.UTFMax]byte
		n := utf8.EncodeRune(tmp[:], mapped)
		for k := 0; k < n; k++ {
			b.WriteByte(tmp[k])
			starts = append(starts, i)
			ends = append(ends, next)
		}
		i = next
	}

	out := b.String()
	// Trim trailing single space if any
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
		starts = starts[:len(out)]
		ends = ends[:len(out)]
	}
	return out, starts, ends
}

func normalizeRune(r rune) rune {
	switch r {
	case '\u201C', '\u201D', '\u201E', '\u201F', '\u00AB', '\u00BB':
		return '"'
	case '\u2018', '\u2019', '\u201A', '\u201B', '\u2032':
		return '\''
	case '\u2013', '\u2014', '\u2015', '\u2212':
		return '-'
	default:
		return r
	}
}
