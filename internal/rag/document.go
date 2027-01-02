package rag

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dev/internal/i18n"
)

// maxDocumentSize — максимальный размер документа в режиме индексации одного
// файла. Документы (PDF, DOCX) крупнее исходного кода, поэтому лимит выше;
// ограничение защищает от индексации гигантских артефактов.
const maxDocumentSize = 512 * 1024 * 1024

// extractorVersion — версия логики извлечения текста из документов. При её
// изменении индекс документа пересобирается: чанки, извлечённые прежним
// алгоритмом, несовместимы с новым.
const extractorVersion = "1"

// partialHashWindow — размер окна частичного хэша: берутся начало и конец
// файла такого размера.
const partialHashWindow = 64 * 1024

// documentTarget — цель индексации одного документа. Ключ индекса — частичный
// хэш содержимого: одинаковый документ в разных путях использует один индекс,
// а изменённый файл — новый.
type documentTarget struct {
	base string
	name string
	key  string
}

// newDocumentTarget создаёт цель индексации одного файла с готовым ключом.
func newDocumentTarget(abs, key string) target {
	return &documentTarget{
		base: filepath.Dir(abs),
		name: filepath.Base(abs),
		key:  key,
	}
}

func (t *documentTarget) indexKey() string { return t.key }
func (t *documentTarget) files() []string  { return []string{t.name} }

// meta сообщает версию экстрактора: её изменение требует пересборки индекса.
func (t *documentTarget) meta() map[string]string {
	return map[string]string{"extractor": extractorVersion}
}

// read читает документ: для документных форматов текст извлекается
// экстрактором, для остальных файл читается как обычный текст. Хэш считается
// по сырым байтам файла — это признак «изменился ли файл», независимый от
// алгоритма извлечения.
func (t *documentTarget) read(rel string) (source, bool, error) {
	name := filepath.Base(rel)
	data, ok := readRawFile(t.base, rel, maxDocumentSize)
	if !ok {
		return source{}, false, fmt.Errorf(i18n.T("cannot read %s (missing, a directory, or larger than %d bytes)"), name, maxDocumentSize)
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !IsDocument(ext) {
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return source{}, false, fmt.Errorf(i18n.T("%s is not valid UTF-8 text"), name)
		}
		return source{hash: hashBytes(data), text: string(data)}, true, nil
	}
	text, err := extractText(ext, data)
	if err != nil {
		return source{}, false, err
	}
	if strings.TrimSpace(text) == "" {
		return source{}, false, nil
	}
	return source{hash: hashBytes(data), text: text}, true, nil
}

// partialHash вычисляет частичный хэш файла: размер, первые и последние
// partialHashWindow байт. Полное чтение больших файлов ради ключа индекса
// избыточно, а для идентификации документа этого достаточно.
func partialHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()

	h := sha256.New()
	var sizeBuf [8]byte
	binary.LittleEndian.PutUint64(sizeBuf[:], uint64(size))
	h.Write(sizeBuf[:])

	head := make([]byte, min(int64(partialHashWindow), size))
	if _, err := io.ReadFull(f, head); err != nil {
		return "", err
	}
	h.Write(head)

	if size > partialHashWindow {
		tail := make([]byte, partialHashWindow)
		if _, err := f.Seek(size-partialHashWindow, io.SeekStart); err != nil {
			return "", err
		}
		if _, err := io.ReadFull(f, tail); err != nil {
			return "", err
		}
		h.Write(tail)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
