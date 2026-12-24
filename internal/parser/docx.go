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
// Uses depth counters so nested paragraphs (e.g., text boxes) and nested <w:del> elements never corrupt text.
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
	paraDepth := 0
	delDepth := 0 // skip <w:delText> inside <w:del> tracked deletions so we read current active text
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
				if paraDepth == 0 {
					curPara.Reset()
				} else if curPara.Len() > 0 {
					curPara.WriteString("\n")
				}
				paraDepth++
			case "del":
				delDepth++
			case "t":
				if paraDepth > 0 && delDepth == 0 {
					inText = true
				}
			case "tab":
				if paraDepth > 0 && delDepth == 0 {
					curPara.WriteString("\t")
				}
			case "br", "cr":
				if paraDepth > 0 && delDepth == 0 {
					curPara.WriteString("\n")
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
			case "p":
				if paraDepth > 0 {
					paraDepth--
					if paraDepth == 0 {
						paragraphs = append(paragraphs, curPara.String())
					}
				}
			}
		case xml.CharData:
			if inText && delDepth == 0 {
				curPara.Write(t)
			}
		}
	}

	return strings.Join(paragraphs, "\n\n"), nil
}
