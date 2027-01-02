package rag

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestExtractDOCX(t *testing.T) {
	data := buildDOCX(t, "First paragraph", "Second paragraph")
	text, err := extractText(".docx", data)
	if err != nil {
		t.Fatalf("extractText() error: %v", err)
	}
	for _, want := range []string{"First paragraph", "Second paragraph"} {
		if !strings.Contains(text, want) {
			t.Errorf("extracted text %q does not contain %q", text, want)
		}
	}
}

// buildDOCX собирает минимальный DOCX: ZIP-архив с word/document.xml.
func buildDOCX(t *testing.T, paragraphs ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatalf("create docx entry: %v", err)
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, p := range paragraphs {
		b.WriteString("<w:p><w:r><w:t>")
		b.WriteString(p)
		b.WriteString("</w:t></w:r></w:p>")
	}
	b.WriteString(`</w:body></w:document>`)
	if _, err := w.Write([]byte(b.String())); err != nil {
		t.Fatalf("write docx xml: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close docx: %v", err)
	}
	return buf.Bytes()
}

func TestExtractHTML(t *testing.T) {
	markup := `<html><head><title>Hidden</title><style>p{color:red}</style></head>` +
		`<body><h1>Heading</h1><p>Body text</p><script>var x=1;</script></body></html>`
	text, err := extractText(".html", []byte(markup))
	if err != nil {
		t.Fatalf("extractText() error: %v", err)
	}
	for _, want := range []string{"Heading", "Body text"} {
		if !strings.Contains(text, want) {
			t.Errorf("extracted text %q is missing visible content %q", text, want)
		}
	}
	for _, hidden := range []string{"var x=1", "color:red", "Hidden"} {
		if strings.Contains(text, hidden) {
			t.Errorf("extracted text %q contains non-visible content %q", text, hidden)
		}
	}
}

func TestExtractPDF(t *testing.T) {
	data := buildPDF("Hello PDF")
	text, err := extractText(".pdf", data)
	if err != nil {
		t.Fatalf("extractText() error: %v", err)
	}
	if !strings.Contains(text, "Hello PDF") {
		t.Errorf("extracted text %q does not contain the PDF text", text)
	}
}

// buildPDF собирает минимальный одностраничный PDF с одной строкой текста.
func buildPDF(text string) []byte {
	var buf bytes.Buffer
	var offsets []int
	buf.WriteString("%PDF-1.4\n")
	obj := func(n int, body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", n, body)
	}
	content := fmt.Sprintf("BT /F1 24 Tf 72 720 Td (%s) Tj ET", text)
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R "+
		"/Resources << /Font << /F1 5 0 R >> >> >>")
	obj(4, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content))
	obj(5, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestExtractUnsupportedFormat(t *testing.T) {
	if _, err := extractText(".xyz", []byte("data")); err == nil {
		t.Error("extractText() on an unsupported format must return an error")
	}
}

func TestIsDocument(t *testing.T) {
	cases := map[string]bool{
		"a.pdf": true, "b.docx": true, "c.html": true, "d.htm": true,
		"e.txt": false, "f.go": false, "g.md": false,
	}
	for name, want := range cases {
		if got := IsDocument(name); got != want {
			t.Errorf("IsDocument(%q) = %v, want %v", name, got, want)
		}
	}
}
