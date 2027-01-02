package rag

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"dev/internal/i18n"

	"github.com/ledongthuc/pdf"
	"golang.org/x/net/html"
)

// documentExts — расширения форматов, текст которых нельзя прочитать напрямую:
// он извлекается специализированным экстрактором. Остальные файлы (в том числе
// с расширениями .txt, .md, .csv, .json) индексируются как обычный текст.
var documentExts = map[string]bool{
	".pdf":  true,
	".docx": true,
	".html": true,
	".htm":  true,
}

// IsDocument сообщает, что путь относится к документному формату, текст
// которого извлекается экстрактором, а не читается как есть.
func IsDocument(path string) bool {
	return documentExts[strings.ToLower(filepath.Ext(path))]
}

// extractText извлекает plain text из документа по расширению. Пустой
// результат без ошибки означает, что текстового слоя в документе нет.
// Неизвестное расширение — ошибка: молчаливый пропуск скрыл бы опечатку
// вызывающей стороны.
func extractText(ext string, data []byte) (string, error) {
	switch strings.ToLower(ext) {
	case ".pdf":
		return pdfText(data)
	case ".docx":
		return docxText(data)
	case ".html", ".htm":
		return htmlText(data)
	default:
		return "", fmt.Errorf(i18n.T("unsupported document format %q"), ext)
	}
}

// pdfText извлекает текстовый слой PDF. Вызов обёрнут в recover: сторонний
// парсер на повреждённых файлах может паниковать, а падение процесса
// недопустимо — ошибка возвращается вызывающей стороне.
func pdfText(data []byte) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text = ""
			err = fmt.Errorf(i18n.T("failed to parse PDF: %v"), r)
		}
	}()

	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf(i18n.T("failed to parse PDF: %w"), err)
	}
	plain, err := reader.GetPlainText()
	if err != nil {
		return "", fmt.Errorf(i18n.T("failed to extract PDF text: %w"), err)
	}
	var b strings.Builder
	if _, err := io.Copy(&b, plain); err != nil {
		return "", fmt.Errorf(i18n.T("failed to read PDF text: %w"), err)
	}
	return b.String(), nil
}

// docxText извлекает текст из DOCX. DOCX — это ZIP-архив, основной текст
// лежит в word/document.xml.
func docxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf(i18n.T("failed to open DOCX archive: %w"), err)
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", fmt.Errorf(i18n.T("failed to read DOCX document: %w"), err)
		}
		text, err := docxDocumentText(rc)
		_ = rc.Close()
		return text, err
	}
	return "", errors.New(i18n.T("DOCX has no word/document.xml"))
}

// docxDocumentText разбирает word/document.xml потоком и собирает текст:
// содержимое узлов <w:t>, перевод строки на границе абзаца <w:p>, а также
// по узлам <w:br>/<w:cr> и табуляции <w:tab>.
func docxDocumentText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	var b strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf(i18n.T("failed to parse DOCX XML: %w"), err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "br", "cr":
				b.WriteByte('\n')
			case "tab":
				b.WriteByte('\t')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
	return b.String(), nil
}

// htmlText извлекает видимый текст HTML. Служебные узлы (script, style,
// head, noscript, template) пропускаются. Каждый текстовый узел завершается
// переводом строки: это даёт чанкеру естественные границы блоков.
func htmlText(data []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf(i18n.T("failed to parse HTML: %w"), err)
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "head", "noscript", "template":
				return
			}
		}
		if n.Type == html.TextNode {
			if text := strings.TrimSpace(n.Data); text != "" {
				b.WriteString(text)
				b.WriteByte('\n')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return b.String(), nil
}
