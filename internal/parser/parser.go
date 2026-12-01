package parser

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxUploadBytes = 20 << 20 // 20 MB

// Format represents a supported contract document format.
type Format string

const (
	FormatDOCX Format = "docx"
	FormatPDF  Format = "pdf"
	FormatTXT  Format = "txt"
)

// ParseResult holds extracted plain text and metadata from an uploaded document.
type ParseResult struct {
	Text     string `json:"text"`
	Format   Format `json:"format"`
	Filename string `json:"filename"`
	Warnings string `json:"warnings,omitempty"`
}

// DetectFormat determines the document format from filename extension or magic bytes.
func DetectFormat(filename string, data []byte) (Format, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".docx":
		return FormatDOCX, nil
	case ".pdf":
		return FormatPDF, nil
	case ".txt", ".md", ".text":
		return FormatTXT, nil
	}

	// Fallback to magic bytes if extension is missing/unknown
	if len(data) >= 4 && bytes.HasPrefix(data, []byte("%PDF")) {
		return FormatPDF, nil
	}
	if len(data) >= 4 && bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return FormatDOCX, nil
	}
	if utf8.Valid(data) {
		return FormatTXT, nil
	}
	return "", fmt.Errorf("unsupported file format %q: please upload a .docx, .pdf, or .txt file", ext)
}

// ExtractText safely extracts readable text from .docx, .pdf, or .txt bytes.
// It recovers from any unexpected panics so malformed files never crash the desktop app.
func ExtractText(filename string, data []byte) (res *ParseResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = fmt.Errorf("could not parse %q safely (corrupted or unsupported file structure)", filename)
		}
	}()

	if len(data) == 0 {
		return nil, errors.New("uploaded file is empty")
	}
	if len(data) > MaxUploadBytes {
		return nil, fmt.Errorf("file exceeds maximum size of %d MB", MaxUploadBytes/(1<<20))
	}

	format, err := DetectFormat(filename, data)
	if err != nil {
		return nil, err
	}

	var text string
	var warning string

	switch format {
	case FormatDOCX:
		text, err = extractDOCX(data)
		if err != nil {
			return nil, fmt.Errorf("failed to read Word document (.docx): %w", err)
		}
	case FormatPDF:
		text, err = extractPDF(data)
		if err != nil {
			return nil, fmt.Errorf("failed to read PDF document: %w", err)
		}
	case FormatTXT:
		text = extractTXT(data)
	default:
		return nil, fmt.Errorf("unsupported format: %s", format)
	}

	text = normalizeText(text)
	if strings.TrimSpace(text) == "" {
		if format == FormatPDF {
			return nil, errors.New("no selectable text found in this PDF (it may be a scanned image). Please use a text-based PDF or .docx file")
		}
		return nil, errors.New("no readable text found in the uploaded document")
	}

	return &ParseResult{
		Text:     text,
		Format:   format,
		Filename: filepath.Base(filename),
		Warnings: warning,
	}, nil
}

func extractTXT(data []byte) string {
	// Strip UTF-8 BOM if present
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	return string(data)
}

// normalizeText standardizes line endings and trims excessive blank lines while preserving clause structure.
func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blankRun := 0
	for _, line := range lines {
		trimmed := strings.TrimRight(line, " \t")
		if strings.TrimSpace(trimmed) == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, trimmed)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
