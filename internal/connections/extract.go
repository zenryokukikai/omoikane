package connections

// Text extraction for files the owner's librarian reads (issue #166):
// Gmail attachments and non-Google files in Drive. Read-only, in memory,
// bounded. Formats:
//   - text/*, CSV, JSON, Markdown: as is (UTF-8)
//   - PDF: poppler's pdftotext (an external binary in the kb-server
//     image), fed on stdin, killed after extractTimeout
//   - DOCX / PPTX / XLSX: Office Open XML parsed with the standard
//     library (zip + xml) — no third-party code touches the bytes
// Anything else answers ErrUnsupportedFile with the type, so the caller
// can say which file it could not open instead of guessing.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxExtractBytes caps a file we download for extraction.
const MaxExtractBytes = 25 << 20

const extractTimeout = 30 * time.Second

// ErrUnsupportedFile reports a type we cannot turn into text.
type ErrUnsupportedFile struct{ MimeType string }

func (e *ErrUnsupportedFile) Error() string {
	return "unsupported file type " + e.MimeType
}

// pdftotextBin is the poppler binary (overridable in tests).
var pdftotextBin = "pdftotext"

// ExtractText turns a file's bytes into plain text.
func ExtractText(ctx context.Context, name, mimeType string, data []byte) (string, error) {
	ext := strings.ToLower(path.Ext(name))
	mt := strings.ToLower(strings.TrimSpace(strings.SplitN(mimeType, ";", 2)[0]))
	switch {
	case mt == "application/pdf" || ext == ".pdf":
		return extractPDF(ctx, data)
	case mt == "application/vnd.openxmlformats-officedocument.wordprocessingml.document" || ext == ".docx":
		return extractOOXML(data, "docx")
	case mt == "application/vnd.openxmlformats-officedocument.presentationml.presentation" || ext == ".pptx":
		return extractOOXML(data, "pptx")
	case mt == "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" || ext == ".xlsx":
		return extractOOXML(data, "xlsx")
	case strings.HasPrefix(mt, "text/") || mt == "application/json" || mt == "application/csv" ||
		ext == ".txt" || ext == ".md" || ext == ".csv" || ext == ".json" || ext == ".tsv":
		if !utf8.Valid(data) {
			return strings.ToValidUTF8(string(data), "\uFFFD"), nil
		}
		return string(data), nil
	}
	if mt == "" {
		mt = ext
	}
	return "", &ErrUnsupportedFile{MimeType: mt}
}

func extractPDF(ctx context.Context, data []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pdftotextBin, "-layout", "-enc", "UTF-8", "-q", "-", "-")
	cmd.Stdin = bytes.NewReader(data)
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: 4 << 20}
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", &ErrUnsupportedFile{MimeType: "application/pdf (pdftotext not installed)"}
		}
		return "", fmt.Errorf("pdf extraction failed: %w", err)
	}
	t := strings.TrimSpace(out.String())
	if t == "" {
		return "", errors.New("pdf has no extractable text (scanned image?)")
	}
	return t, nil
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	q := p
	if len(q) > l.n {
		q = q[:l.n]
	}
	l.n -= len(q)
	_, err := l.w.Write(q)
	return len(p), err
}

var slideNumRe = regexp.MustCompile(`(\d+)\.xml$`)

func extractOOXML(data []byte, kind string) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("not a valid %s file", kind)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(name string) ([]byte, error) {
		f := files[name]
		if f == nil {
			return nil, nil
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, 32<<20)) // zip-bomb bound per part
	}
	switch kind {
	case "docx":
		b, err := read("word/document.xml")
		if err != nil || b == nil {
			return "", errors.New("docx without word/document.xml")
		}
		return xmlText(b, "p", "t", "tab", "br"), nil
	case "pptx":
		var names []string
		for n := range files {
			if strings.HasPrefix(n, "ppt/slides/slide") && strings.HasSuffix(n, ".xml") {
				names = append(names, n)
			}
		}
		sort.Slice(names, func(i, j int) bool { return slideNo(names[i]) < slideNo(names[j]) })
		var sb strings.Builder
		for _, n := range names {
			b, err := read(n)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&sb, "--- スライド %d ---\n%s\n", slideNo(n), xmlText(b, "p", "t", "", "br"))
		}
		return strings.TrimSpace(sb.String()), nil
	case "xlsx":
		return extractXLSX(read, files)
	}
	return "", &ErrUnsupportedFile{MimeType: kind}
}

func slideNo(n string) int {
	m := slideNumRe.FindStringSubmatch(n)
	if m == nil {
		return 0
	}
	v, _ := strconv.Atoi(m[1])
	return v
}

// xmlText concatenates the text of <textEl> elements, newline per
// <paraEl>, tab per <tabEl>, newline per <brEl> (local names).
func xmlText(b []byte, paraEl, textEl, tabEl, brEl string) string {
	dec := xml.NewDecoder(bytes.NewReader(b))
	var sb strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case textEl:
				inText = true
			case tabEl:
				if tabEl != "" {
					sb.WriteByte('\t')
				}
			case brEl:
				sb.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case textEl:
				inText = false
			case paraEl:
				sb.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				sb.Write(t)
			}
		}
	}
	return strings.TrimSpace(collapseBlank(sb.String()))
}

func collapseBlank(s string) string {
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

func extractXLSX(read func(string) ([]byte, error), files map[string]*zip.File) (string, error) {
	var shared []string
	if b, err := read("xl/sharedStrings.xml"); err == nil && b != nil {
		dec := xml.NewDecoder(bytes.NewReader(b))
		var cur strings.Builder
		in, inT := false, false
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "si" {
					in = true
					cur.Reset()
				} else if t.Name.Local == "t" {
					inT = true
				}
			case xml.EndElement:
				if t.Name.Local == "si" {
					in = false
					shared = append(shared, cur.String())
				} else if t.Name.Local == "t" {
					inT = false
				}
			case xml.CharData:
				if in && inT {
					cur.Write(t)
				}
			}
		}
	}
	var names []string
	for n := range files {
		if strings.HasPrefix(n, "xl/worksheets/sheet") && strings.HasSuffix(n, ".xml") {
			names = append(names, n)
		}
	}
	sort.Slice(names, func(i, j int) bool { return slideNo(names[i]) < slideNo(names[j]) })
	var sb strings.Builder
	for _, n := range names {
		b, err := read(n)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&sb, "--- シート %d ---\n", slideNo(n))
		dec := xml.NewDecoder(bytes.NewReader(b))
		var row []string
		var cellType string
		inV, inIS := false, false
		var val strings.Builder
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "row":
					row = row[:0]
				case "c":
					cellType = ""
					for _, a := range t.Attr {
						if a.Name.Local == "t" {
							cellType = a.Value
						}
					}
					val.Reset()
				case "v":
					inV = true
				case "is":
					inIS = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "v":
					inV = false
				case "is":
					inIS = false
				case "c":
					v := val.String()
					if cellType == "s" {
						if i, err := strconv.Atoi(v); err == nil && i >= 0 && i < len(shared) {
							v = shared[i]
						}
					}
					row = append(row, v)
				case "row":
					if strings.TrimSpace(strings.Join(row, "")) != "" {
						sb.WriteString(strings.Join(row, "\t"))
						sb.WriteByte('\n')
					}
				}
			case xml.CharData:
				if inV || inIS {
					val.Write(t)
				}
			}
		}
	}
	return strings.TrimSpace(sb.String()), nil
}
