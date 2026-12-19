package rag

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"dev/internal/i18n"

	_ "github.com/mattn/go-sqlite3"
)

// schemaVersion — версия схемы индекса. При несовпадении с сохранённой
// работать с индексом нельзя: смешение форматов запрещено, индекс
// пересобирается заново.
const schemaVersion = "1"

// indexSchema — схема основной базы индекса: файлы и чанки.
const indexSchema = `
CREATE TABLE IF NOT EXISTS rag_meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS rag_files (
	id     INTEGER PRIMARY KEY,
	path   TEXT NOT NULL UNIQUE,
	sha256 TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS rag_chunks (
	id           INTEGER PRIMARY KEY,
	file_id      INTEGER NOT NULL REFERENCES rag_files(id) ON DELETE CASCADE,
	ordinal      INTEGER NOT NULL,
	start_line   INTEGER NOT NULL,
	end_line     INTEGER NOT NULL,
	content      TEXT NOT NULL,
	content_hash TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rag_chunks_file ON rag_chunks(file_id);
CREATE INDEX IF NOT EXISTS idx_rag_chunks_hash ON rag_chunks(content_hash);
`

// embeddingsSchema — схема общего кэша эмбеддингов. Кэш отделён от индекса,
// потому что вектор зависит от содержимого чанка, а не от пути: одинаковый
// код в разных корнях не эмбеддится повторно.
const embeddingsSchema = `
CREATE TABLE IF NOT EXISTS rag_embeddings (
	content_hash TEXT NOT NULL,
	model        TEXT NOT NULL,
	dim          INTEGER NOT NULL,
	vector       BLOB NOT NULL,
	PRIMARY KEY (content_hash, model)
);
`

// Store — хранилище индекса: основная БД (файлы и чанки) и общий кэш
// эмбеддингов.
type Store struct {
	index *sql.DB
	emb   *sql.DB
}

// FileRecord — запись о проиндексированном файле.
type FileRecord struct {
	Path   string
	SHA256 string
}

// Open открывает (при необходимости создаёт) индекс и кэш эмбеддингов.
func Open(indexPath, embeddingsPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o755); err != nil {
		return nil, fmt.Errorf(i18n.T("failed to create index directory: %w"), err)
	}
	if err := os.MkdirAll(filepath.Dir(embeddingsPath), 0o755); err != nil {
		return nil, fmt.Errorf(i18n.T("failed to create embeddings directory: %w"), err)
	}

	idx, err := openSQLite(indexPath)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("failed to open index database: %w"), err)
	}
	if _, err := idx.Exec(indexSchema); err != nil {
		_ = idx.Close()
		return nil, fmt.Errorf(i18n.T("failed to create index schema: %w"), err)
	}

	emb, err := openSQLite(embeddingsPath)
	if err != nil {
		_ = idx.Close()
		return nil, fmt.Errorf(i18n.T("failed to open embeddings database: %w"), err)
	}
	if _, err := emb.Exec(embeddingsSchema); err != nil {
		_ = idx.Close()
		_ = emb.Close()
		return nil, fmt.Errorf(i18n.T("failed to create embeddings schema: %w"), err)
	}

	s := &Store{index: idx, emb: emb}
	if err := s.checkSchema(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// openSQLite открывает SQLite-базу с включёнными внешними ключами. Пул
// ограничен одним соединением: PRAGMA действует на соединение, и без этого
// ограничения внешние ключи могли бы не примениться на новом соединении.
func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// Close закрывает обе базы.
func (s *Store) Close() error {
	var err error
	if s.index != nil {
		err = s.index.Close()
	}
	if s.emb != nil {
		if e := s.emb.Close(); e != nil && err == nil {
			err = e
		}
	}
	return err
}

// checkSchema сверяет версию схемы; для нового индекса записывает текущую.
func (s *Store) checkSchema() error {
	v, err := s.Meta("schema_version")
	if err != nil {
		return err
	}
	if v == "" {
		return s.SetMeta("schema_version", schemaVersion)
	}
	if v != schemaVersion {
		return fmt.Errorf(i18n.T("unsupported index schema version %s (expected %s); rebuild the index"), v, schemaVersion)
	}
	return nil
}

// Meta возвращает значение служебного параметра или пустую строку.
func (s *Store) Meta(key string) (string, error) {
	var value string
	err := s.index.QueryRow("SELECT value FROM rag_meta WHERE key = ?", key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return value, nil
}

// SetMeta записывает служебный параметр.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.index.Exec(
		"INSERT INTO rag_meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	return err
}

// Files возвращает карту "путь → запись" для всех проиндексированных файлов.
func (s *Store) Files() (map[string]FileRecord, error) {
	rows, err := s.index.Query("SELECT path, sha256 FROM rag_files")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]FileRecord)
	for rows.Next() {
		var r FileRecord
		if err := rows.Scan(&r.Path, &r.SHA256); err != nil {
			return nil, err
		}
		result[r.Path] = r
	}
	return result, rows.Err()
}

// FilePlan — файл с чанками, подготовленный к записи в индекс.
type FilePlan struct {
	Record FileRecord
	Chunks []Chunk
}

// ReplaceAll атомарно заменяет содержимое индекса набором файлов и служебными
// параметрами. При любой ошибке изменения не применяются: прежний индекс
// остаётся нетронутым. Кэш эмбеддингов не затрагивается.
func (s *Store) ReplaceAll(files []FilePlan, meta map[string]string) error {
	tx, err := s.index.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec("DELETE FROM rag_files"); err != nil {
		return err
	}
	for _, fp := range files {
		if err := insertFile(tx, fp); err != nil {
			return err
		}
	}
	if err := setMetaTx(tx, meta); err != nil {
		return err
	}
	return tx.Commit()
}

// ApplyChanges атомарно применяет инкрементальные изменения: записывает
// upserts, удаляет removes и обновляет служебные параметры. При любой ошибке
// изменения не применяются.
func (s *Store) ApplyChanges(upserts []FilePlan, removes []string, meta map[string]string) error {
	tx, err := s.index.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, fp := range upserts {
		if err := insertFile(tx, fp); err != nil {
			return err
		}
	}
	for _, path := range removes {
		if _, err := tx.Exec("DELETE FROM rag_files WHERE path = ?", path); err != nil {
			return err
		}
	}
	if err := setMetaTx(tx, meta); err != nil {
		return err
	}
	return tx.Commit()
}

// insertFile записывает файл и его чанки в рамках транзакции, заменяя прежние
// чанки файла.
func insertFile(tx *sql.Tx, fp FilePlan) error {
	if _, err := tx.Exec(
		`INSERT INTO rag_files(path, sha256) VALUES(?,?)
		 ON CONFLICT(path) DO UPDATE SET sha256=excluded.sha256`,
		fp.Record.Path, fp.Record.SHA256); err != nil {
		return err
	}

	var fileID int64
	if err := tx.QueryRow("SELECT id FROM rag_files WHERE path = ?", fp.Record.Path).Scan(&fileID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM rag_chunks WHERE file_id = ?", fileID); err != nil {
		return err
	}
	for _, ch := range fp.Chunks {
		if _, err := tx.Exec(
			`INSERT INTO rag_chunks(file_id, ordinal, start_line, end_line, content, content_hash)
			 VALUES(?,?,?,?,?,?)`,
			fileID, ch.Ordinal, ch.StartLine, ch.EndLine, ch.Content, hashBytes([]byte(ch.Content))); err != nil {
			return err
		}
	}
	return nil
}

// setMetaTx записывает служебные параметры в рамках транзакции.
func setMetaTx(tx *sql.Tx, meta map[string]string) error {
	for key, value := range meta {
		if _, err := tx.Exec(
			"INSERT INTO rag_meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
			key, value); err != nil {
			return err
		}
	}
	return nil
}

// ChunkRecord — чанк вместе с путём файла: единица результата поиска.
type ChunkRecord struct {
	ID          int64
	Path        string
	StartLine   int
	EndLine     int
	Content     string
	ContentHash string
}

// Chunks возвращает все чанки индекса вместе с путями их файлов.
func (s *Store) Chunks() ([]ChunkRecord, error) {
	rows, err := s.index.Query(
		`SELECT c.id, f.path, c.start_line, c.end_line, c.content, c.content_hash
		 FROM rag_chunks c JOIN rag_files f ON f.id = c.file_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var chunks []ChunkRecord
	for rows.Next() {
		var c ChunkRecord
		if err := rows.Scan(&c.ID, &c.Path, &c.StartLine, &c.EndLine, &c.Content, &c.ContentHash); err != nil {
			return nil, err
		}
		chunks = append(chunks, c)
	}
	return chunks, rows.Err()
}

// Counts возвращает число файлов и чанков в индексе.
func (s *Store) Counts() (int, int, error) {
	var files, chunks int
	if err := s.index.QueryRow("SELECT COUNT(*) FROM rag_files").Scan(&files); err != nil {
		return 0, 0, err
	}
	if err := s.index.QueryRow("SELECT COUNT(*) FROM rag_chunks").Scan(&chunks); err != nil {
		return 0, 0, err
	}
	return files, chunks, nil
}

// GetEmbeddings возвращает векторы для указанных хэшей содержимого.
func (s *Store) GetEmbeddings(model string, hashes []string) (map[string][]float32, error) {
	result := make(map[string][]float32)
	const batch = 500
	for start := 0; start < len(hashes); start += batch {
		end := start + batch
		if end > len(hashes) {
			end = len(hashes)
		}
		part := hashes[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(part)), ",")
		args := make([]any, 0, len(part)+1)
		args = append(args, model)
		for _, h := range part {
			args = append(args, h)
		}
		rows, err := s.emb.Query(
			"SELECT content_hash, vector FROM rag_embeddings WHERE model = ? AND content_hash IN ("+placeholders+")",
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var h string
			var blob []byte
			if err := rows.Scan(&h, &blob); err != nil {
				_ = rows.Close()
				return nil, err
			}
			vec, err := decodeVector(blob)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[h] = vec
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return result, nil
}

// PutEmbeddings сохраняет векторы в кэш.
func (s *Store) PutEmbeddings(model string, dim int, vecs map[string][]float32) error {
	if len(vecs) == 0 {
		return nil
	}
	tx, err := s.emb.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for h, v := range vecs {
		if _, err := tx.Exec(
			`INSERT INTO rag_embeddings(content_hash, model, dim, vector) VALUES(?,?,?,?)
			 ON CONFLICT(content_hash, model) DO UPDATE SET dim=excluded.dim, vector=excluded.vector`,
			h, model, dim, encodeVector(v)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// hashBytes возвращает hex-хэш sha256 для данных.
func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// encodeVector сериализует вектор в little-endian float32.
func encodeVector(v []float32) []byte {
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

// decodeVector читает вектор из little-endian float32.
func decodeVector(b []byte) ([]float32, error) {
	if len(b)%4 != 0 {
		return nil, fmt.Errorf(i18n.T("invalid vector length: %d bytes"), len(b))
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return v, nil
}
