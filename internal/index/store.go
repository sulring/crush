package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/db"
	"github.com/charmbracelet/crush/internal/index/xref"
)

// schemaVersion identifies the database layout. A mismatch drops and
// rebuilds the index, which is only a cache.
const schemaVersion = 3

const schema = `
CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS files (
	id         INTEGER PRIMARY KEY,
	source     TEXT NOT NULL DEFAULT 'code',
	path       TEXT NOT NULL UNIQUE,
	size       INTEGER NOT NULL,
	mtime_ns   INTEGER NOT NULL,
	hash       TEXT NOT NULL,
	priority   INTEGER NOT NULL DEFAULT 0,
	module     TEXT NOT NULL DEFAULT '',
	indexed_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS chunks (
	id           INTEGER PRIMARY KEY,
	file_id      INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
	start_line   INTEGER NOT NULL,
	end_line     INTEGER NOT NULL,
	symbol       TEXT NOT NULL,
	kind         TEXT NOT NULL,
	content_hash TEXT NOT NULL,
	embed_text   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS chunks_file ON chunks(file_id);
CREATE INDEX IF NOT EXISTS chunks_hash ON chunks(content_hash);
CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(path, symbol, body, tokenize = 'unicode61');
CREATE TABLE IF NOT EXISTS xref_facts (
	id      INTEGER PRIMARY KEY,
	file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
	data    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS xref_facts_file ON xref_facts(file_id);
CREATE TABLE IF NOT EXISTS xref_defs (
	id      INTEGER PRIMARY KEY,
	file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
	data    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS xref_defs_file ON xref_defs(file_id);
CREATE TABLE IF NOT EXISTS pages (
	file_id     INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
	kind        TEXT NOT NULL,
	page_id     TEXT NOT NULL,
	title       TEXT NOT NULL,
	breadcrumbs TEXT NOT NULL,
	url         TEXT NOT NULL,
	version     INTEGER NOT NULL,
	updated     TEXT NOT NULL,
	space       TEXT NOT NULL,
	labels      TEXT NOT NULL,
	markdown    TEXT NOT NULL,
	links       TEXT NOT NULL,
	attachments TEXT NOT NULL,
	parent      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS pages_page_id ON pages(page_id);
CREATE INDEX IF NOT EXISTS pages_parent ON pages(parent);
CREATE TABLE IF NOT EXISTS vectors (
	content_hash TEXT PRIMARY KEY,
	vec          BLOB NOT NULL,
	released_at  INTEGER NOT NULL DEFAULT 0
);
`

// Meta keys.
const (
	metaSchema    = "schema_version"
	metaChunker   = "chunker_version"
	metaEmbedding = "embedding"
	metaGen       = "generation"
	metaXref      = "xref_version"
)

type store struct {
	db *sql.DB
	// writeMu serializes this process's write transactions; SQLite's
	// busy timeout handles other processes.
	writeMu sync.Mutex
}

func openStore(ctx context.Context, path string) (*store, error) {
	conn, err := db.OpenFile(path)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(4)
	s := &store{db: conn}
	if err := s.init(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return s, nil
}

func (s *store) init(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create index schema: %w", err)
	}
	v, _ := s.meta(ctx, metaSchema)
	if v == strconv.Itoa(schemaVersion) {
		return nil
	}
	if v != "" {
		for _, t := range []string{"chunks_fts", "chunks", "xref_facts", "xref_defs", "pages", "files", "vectors", "meta"} {
			if _, err := s.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+t); err != nil {
				return fmt.Errorf("drop outdated index: %w", err)
			}
		}
		if _, err := s.db.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("create index schema: %w", err)
		}
	}
	return s.setMeta(ctx, metaSchema, strconv.Itoa(schemaVersion))
}

func (s *store) close() error { return s.db.Close() }

func (s *store) meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *store) setMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// generation is bumped by every write, so other processes know to reload
// their vectors.
func (s *store) generation(ctx context.Context) int64 {
	v, _ := s.meta(ctx, metaGen)
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

func bumpGeneration(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES(?, '1')
		ON CONFLICT(key) DO UPDATE SET value = CAST(value AS INTEGER) + 1`, metaGen)
	return err
}

type fileRow struct {
	ID       int64
	Path     string
	Size     int64
	MtimeNS  int64
	Hash     string
	Priority int
	Module   string
	// Source is "code" or "docs".
	Source string
	// Label is what the full-text index sees as the path: a doc page's
	// breadcrumbs and title. Empty means the path.
	Label string
}

type chunkRow struct {
	StartLine   int
	EndLine     int
	Symbol      string
	Kind        string
	ContentHash string
	EmbedText   string
	// Body is what the full-text index sees: the chunk text and the words
	// of its compound identifiers.
	Body string
}

func (s *store) files(ctx context.Context) (map[string]fileRow, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, path, size, mtime_ns, hash, priority FROM files")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]fileRow{}
	for rows.Next() {
		var f fileRow
		if err := rows.Scan(&f.ID, &f.Path, &f.Size, &f.MtimeNS, &f.Hash, &f.Priority); err != nil {
			return nil, err
		}
		out[f.Path] = f
	}
	return out, rows.Err()
}

func (s *store) file(ctx context.Context, path string) (fileRow, bool, error) {
	var f fileRow
	err := s.db.QueryRowContext(ctx, "SELECT id, path, size, mtime_ns, hash, priority FROM files WHERE path = ?", path).
		Scan(&f.ID, &f.Path, &f.Size, &f.MtimeNS, &f.Hash, &f.Priority)
	if errors.Is(err, sql.ErrNoRows) {
		return f, false, nil
	}
	return f, err == nil, err
}

func (s *store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := bumpGeneration(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// touchFile records a new size and mtime for a file whose content did
// not change.
func (s *store) touchFile(ctx context.Context, f fileRow) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.db.ExecContext(ctx, "UPDATE files SET size = ?, mtime_ns = ?, priority = MAX(priority, ?) WHERE path = ?",
		f.Size, f.MtimeNS, f.Priority, f.Path)
	return err
}

// replaceFile stores a file's new chunks in place of its old ones, with
// its page when it is a documentation page.
func (s *store) replaceFile(ctx context.Context, f fileRow, chunks []chunkRow, refs xref.Result, page *pageRow) error {
	now := time.Now().Unix()
	if f.Source == "" {
		f.Source = sourceCode
	}
	label := f.Label
	if label == "" {
		label = f.Path
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO files(source, path, size, mtime_ns, hash, priority, module, indexed_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(path) DO UPDATE SET source = excluded.source, size = excluded.size, mtime_ns = excluded.mtime_ns,
				hash = excluded.hash, priority = MAX(files.priority, excluded.priority),
				module = excluded.module, indexed_at = excluded.indexed_at
			RETURNING id`, f.Source, f.Path, f.Size, f.MtimeNS, f.Hash, f.Priority, f.Module, now).Scan(&id)
		if err != nil {
			return fmt.Errorf("store file: %w", err)
		}
		if err := deleteChunks(ctx, tx, id, now); err != nil {
			return err
		}
		insChunk, err := tx.PrepareContext(ctx, `INSERT INTO chunks(file_id, start_line, end_line, symbol, kind, content_hash, embed_text)
			VALUES(?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insChunk.Close()
		insFTS, err := tx.PrepareContext(ctx, "INSERT INTO chunks_fts(rowid, path, symbol, body) VALUES(?, ?, ?, ?)")
		if err != nil {
			return err
		}
		defer insFTS.Close()
		for _, c := range chunks {
			res, err := insChunk.ExecContext(ctx, id, c.StartLine, c.EndLine, c.Symbol, c.Kind, c.ContentHash, c.EmbedText)
			if err != nil {
				return fmt.Errorf("store chunk: %w", err)
			}
			cid, _ := res.LastInsertId()
			if _, err := insFTS.ExecContext(ctx, cid, label, c.Symbol, c.Body); err != nil {
				return fmt.Errorf("store chunk text: %w", err)
			}
		}
		if err := storeRefs(ctx, tx, id, refs); err != nil {
			return err
		}
		if page != nil {
			if err := storePage(ctx, tx, id, page); err != nil {
				return err
			}
		}
		// A vector released earlier is in use again.
		_, err = tx.ExecContext(ctx, `UPDATE vectors SET released_at = 0 WHERE released_at != 0
			AND content_hash IN (SELECT content_hash FROM chunks WHERE file_id = ?)`, id)
		return err
	})
}

// storeRefs replaces a file's cross-reference facts and definitions.
func storeRefs(ctx context.Context, tx *sql.Tx, fileID int64, refs xref.Result) error {
	for _, t := range []string{"xref_facts", "xref_defs"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t+" WHERE file_id = ?", fileID); err != nil {
			return err
		}
	}
	for _, f := range refs.Facts {
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO xref_facts(file_id, data) VALUES(?, ?)", fileID, b); err != nil {
			return err
		}
	}
	for _, d := range refs.Defs {
		b, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO xref_defs(file_id, data) VALUES(?, ?)", fileID, b); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) scanXref(ctx context.Context, table string, fn func(id int64, path, module string, data []byte) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT f.id, f.path, f.module, x.data FROM `+table+` x
		JOIN files f ON f.id = x.file_id ORDER BY x.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var path, module string
		var data []byte
		if err := rows.Scan(&id, &path, &module, &data); err != nil {
			return err
		}
		if err := fn(id, path, module, data); err != nil {
			return err
		}
	}
	return rows.Err()
}

// xrefFiles loads every file's cross-reference facts and definitions.
func (s *store) xrefFiles(ctx context.Context) ([]xref.File, error) {
	byID := map[int64]*xref.File{}
	var order []int64
	file := func(id int64, path, module string) *xref.File {
		f, ok := byID[id]
		if !ok {
			f = &xref.File{Path: path, Module: module}
			byID[id] = f
			order = append(order, id)
		}
		return f
	}
	for _, q := range []struct {
		table string
		add   func(*xref.File, []byte) error
	}{
		{"xref_facts", func(f *xref.File, b []byte) error {
			var x xref.Fact
			if err := json.Unmarshal(b, &x); err != nil {
				return err
			}
			f.Facts = append(f.Facts, x)
			return nil
		}},
		{"xref_defs", func(f *xref.File, b []byte) error {
			var x xref.Def
			if err := json.Unmarshal(b, &x); err != nil {
				return err
			}
			f.Defs = append(f.Defs, x)
			return nil
		}},
	} {
		if err := s.scanXref(ctx, q.table, func(id int64, path, module string, data []byte) error {
			return q.add(file(id, path, module), data)
		}); err != nil {
			return nil, err
		}
	}
	out := make([]xref.File, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// deleteChunks removes a file's chunks, marking the vectors they used as
// released so garbage collection can drop them later. A branch switch
// that brings the same code back reuses them in the meantime.
func deleteChunks(ctx context.Context, tx *sql.Tx, fileID, now int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM chunks_fts WHERE rowid IN (SELECT id FROM chunks WHERE file_id = ?)", fileID); err != nil {
		return fmt.Errorf("delete chunk text: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE vectors SET released_at = ?
		WHERE content_hash IN (SELECT content_hash FROM chunks WHERE file_id = ?)`, now, fileID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM chunks WHERE file_id = ?", fileID); err != nil {
		return fmt.Errorf("delete chunks: %w", err)
	}
	for _, t := range []string{"xref_facts", "xref_defs", "pages"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t+" WHERE file_id = ?", fileID); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) deleteFiles(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	now := time.Now().Unix()
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, p := range paths {
			var id int64
			err := tx.QueryRowContext(ctx, "SELECT id FROM files WHERE path = ?", p).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err := deleteChunks(ctx, tx, id, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM files WHERE id = ?", id); err != nil {
				return err
			}
		}
		return nil
	})
}

// gcVectors drops vectors no chunk has used for the grace period.
func (s *store) gcVectors(ctx context.Context, grace time.Duration) (int64, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	cutoff := time.Now().Add(-grace).Unix()
	res, err := s.db.ExecContext(ctx, `DELETE FROM vectors WHERE released_at != 0 AND released_at < ?
		AND content_hash NOT IN (SELECT content_hash FROM chunks)`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *store) clearVectors(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM vectors")
		return err
	})
}

func (s *store) clearAll(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"chunks_fts", "chunks", "xref_facts", "xref_defs", "pages", "files", "vectors"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
				return err
			}
		}
		return nil
	})
}

type embedJob struct {
	Hash string
	Text string
}

// pendingEmbeds returns chunks whose text has no vector yet, those of
// files the agent touched first, then the most recently modified.
func (s *store) pendingEmbeds(ctx context.Context, limit int, skip map[string]bool) ([]embedJob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.content_hash, MIN(c.embed_text)
		FROM chunks c JOIN files f ON f.id = c.file_id
		LEFT JOIN vectors v ON v.content_hash = c.content_hash
		WHERE v.content_hash IS NULL
		GROUP BY c.content_hash
		ORDER BY MAX(f.priority) DESC, MAX(f.mtime_ns) DESC
		LIMIT ?`, limit+len(skip))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []embedJob
	for rows.Next() {
		var j embedJob
		if err := rows.Scan(&j.Hash, &j.Text); err != nil {
			return nil, err
		}
		if skip[j.Hash] {
			continue
		}
		out = append(out, j)
		if len(out) == limit {
			break
		}
	}
	return out, rows.Err()
}

func (s *store) putVectors(ctx context.Context, vecs map[string][]byte) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO vectors(content_hash, vec) VALUES(?, ?)
			ON CONFLICT(content_hash) DO UPDATE SET vec = excluded.vec, released_at = 0`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for h, v := range vecs {
			if _, err := stmt.ExecContext(ctx, h, v); err != nil {
				return err
			}
		}
		return nil
	})
}

// loadVectors calls fn for every stored vector.
func (s *store) loadVectors(ctx context.Context, fn func(hash string, blob []byte)) error {
	rows, err := s.db.QueryContext(ctx, "SELECT content_hash, vec FROM vectors")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		var b []byte
		if err := rows.Scan(&h, &b); err != nil {
			return err
		}
		fn(h, b)
	}
	return rows.Err()
}

type counts struct {
	Files, Chunks, Texts, Embedded int64
}

func (s *store) counts(ctx context.Context) (counts, error) {
	var c counts
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM files),
		(SELECT COUNT(*) FROM chunks),
		(SELECT COUNT(DISTINCT content_hash) FROM chunks),
		(SELECT COUNT(DISTINCT c.content_hash) FROM chunks c JOIN vectors v ON v.content_hash = c.content_hash)`).
		Scan(&c.Files, &c.Chunks, &c.Texts, &c.Embedded)
	return c, err
}

// hit is a chunk found by a search, with where its file stood when it was
// indexed.
type hit struct {
	ChunkID     int64
	Path        string
	StartLine   int
	EndLine     int
	Symbol      string
	ContentHash string
	Size        int64
	MtimeNS     int64
}

const hitColumns = `c.id, f.path, c.start_line, c.end_line, c.symbol, c.content_hash, f.size, f.mtime_ns`

func scanHits(rows *sql.Rows) ([]hit, error) {
	defer rows.Close()
	var out []hit
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.ChunkID, &h.Path, &h.StartLine, &h.EndLine, &h.Symbol, &h.ContentHash, &h.Size, &h.MtimeNS); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// searchText runs a BM25 query over paths, symbols and chunk text,
// weighting symbols highest.
func (s *store) searchText(ctx context.Context, query string, limit int) ([]hit, error) {
	if query == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+hitColumns+`
		FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid JOIN files f ON f.id = c.file_id
		WHERE chunks_fts MATCH ?
		ORDER BY bm25(chunks_fts, 2.0, 4.0, 1.0)
		LIMIT ?`, query, limit)
	if err != nil {
		return nil, fmt.Errorf("full-text search: %w", err)
	}
	return scanHits(rows)
}

// chunksByHash returns the chunks holding any of the given texts.
func (s *store) chunksByHash(ctx context.Context, hashes []string) ([]hit, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	args := make([]any, len(hashes))
	for i, h := range hashes {
		args[i] = h
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+hitColumns+`
		FROM chunks c JOIN files f ON f.id = c.file_id
		WHERE c.content_hash IN (?`+strings.Repeat(", ?", len(hashes)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	return scanHits(rows)
}
