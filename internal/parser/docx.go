package parser

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// extractDOCX parses word/document.xml inside an OpenXML .docx archive using pure Go standard library.
func extractDOCX(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("invalid .docx archive (ensure the file is a modern .docx, not legacy .doc)")
	}

	var docFile *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return "", errors.New("missing word/document.xml inside .docx archive")
	}

	rc, err := docFile.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	// Guard against zip bombs by capping decompressed XML read to 50 MB
	limited := io.LimitReader(rc, 50<<20)
	decoder := xml.NewDecoder(limited)

	var paragraphs []string
	var curPara strings.Builder
	inParagraph := false
	inDeleted := false // skip <w:delText> inside <w:del> tracked deletions so we read current active text
	inText := false

	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}

		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				inParagraph = true
				curPara.Reset()
			case "del":
				inDeleted = true
			case "t":
				if inParagraph && !inDeleted {
					inText = true
				}
			case "tab":
				if inParagraph && !inDeleted {
					curPara.WriteString("\t")
				}
			case "br", "cr":
				if inParagraph && !inDeleted {
					curPara.WriteString("\n")
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "del":
				inDeleted = false
			case "p":
				if inParagraph {
					paragraphs = append(paragraphs, curPara.String())
					inParagraph = false
				}
			case "tc":
				// Separate table cells cleanly when multiple cells appear in a row
				if len(paragraphs) > 0 && paragraphs[len(paragraphs)-1] != "" {
					// keep cell boundary natural via paragraph separation
				}
			}
		case xml.CharData:
			if inText && !inDeleted {
				curPara.Write(t)
			}
		}
	}

	return strings.Join(paragraphs, "\n\n"), nil
}
