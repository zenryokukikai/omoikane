package connections

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func ooxml(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create(n)
		_, _ = w.Write([]byte(c))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestExtractDOCX(t *testing.T) {
	b := ooxml(t, map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:body>
<w:p><w:r><w:t>特許の</w:t></w:r><w:r><w:t>質問</w:t></w:r></w:p>
<w:p><w:r><w:t>請求項</w:t><w:tab/><w:t>1</w:t></w:r></w:p></w:body></w:document>`})
	got, err := ExtractText(context.Background(), "q.docx", "", b)
	if err != nil || got != "特許の質問\n請求項\t1" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExtractPPTXInSlideOrder(t *testing.T) {
	b := ooxml(t, map[string]string{
		"ppt/slides/slide10.xml": `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>ten</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide2.xml":  `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>two</a:t></a:r></a:p></p:sld>`,
	})
	got, err := ExtractText(context.Background(), "d.pptx", "", b)
	if err != nil || strings.Index(got, "two") > strings.Index(got, "ten") || !strings.Contains(got, "スライド 10") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExtractXLSX(t *testing.T) {
	b := ooxml(t, map[string]string{
		"xl/sharedStrings.xml":     `<sst><si><t>品目</t></si><si><t>金額</t></si><si><t>部品</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c t="s"><v>1</v></c></row><row><c t="s"><v>2</v></c><c><v>1200</v></c></row></sheetData></worksheet>`,
	})
	got, err := ExtractText(context.Background(), "a.xlsx", "", b)
	if err != nil || !strings.Contains(got, "品目\t金額") || !strings.Contains(got, "部品\t1200") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExtractUnsupportedAndBroken(t *testing.T) {
	_, err := ExtractText(context.Background(), "x.zip", "application/zip", []byte("PK"))
	var u *ErrUnsupportedFile
	if !errors.As(err, &u) {
		t.Fatalf("zip: %v", err)
	}
	if _, err := ExtractText(context.Background(), "x.docx", "", []byte("not a zip")); err == nil {
		t.Fatal("broken docx must fail")
	}
}

func TestExtractPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	// Minimal one-page PDF with the text "Hello PDF".
	pdf := minimalPDF("Hello PDF")
	got, err := ExtractText(context.Background(), "a.pdf", "application/pdf", pdf)
	if err != nil || !strings.Contains(got, "Hello PDF") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestExtractPDFWithoutBinary(t *testing.T) {
	old := pdftotextBin
	pdftotextBin = "pdftotext-definitely-missing"
	defer func() { pdftotextBin = old }()
	_, err := ExtractText(context.Background(), "a.pdf", "application/pdf", []byte("%PDF-1.4"))
	var u *ErrUnsupportedFile
	if !errors.As(err, &u) {
		t.Fatalf("want ErrUnsupportedFile, got %v", err)
	}
}

func minimalPDF(text string) []byte {
	var b bytes.Buffer
	offs := []int{}
	w := func(s string) { b.WriteString(s) }
	w("%PDF-1.4\n")
	content := "BT /F1 24 Tf 72 720 Td (" + text + ") Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		"<< /Length " + itoa(len(content)) + " >>\nstream\n" + content + "\nendstream",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	for i, o := range objs {
		offs = append(offs, b.Len())
		w(itoa(i+1) + " 0 obj\n" + o + "\nendobj\n")
	}
	x := b.Len()
	w("xref\n0 " + itoa(len(objs)+1) + "\n0000000000 65535 f \n")
	for _, o := range offs {
		s := itoa(o)
		w(strings.Repeat("0", 10-len(s)) + s + " 00000 n \n")
	}
	w("trailer\n<< /Size " + itoa(len(objs)+1) + " /Root 1 0 R >>\nstartxref\n" + itoa(x) + "\n%%EOF\n")
	return b.Bytes()
}

func itoa(i int) string {
	return strconv.Itoa(i)
}
