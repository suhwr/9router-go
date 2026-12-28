package db

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

type File struct {
	ID        string `json:"id"`
	APIKeyID  string `json:"-"`
	Filename  string `json:"filename"`
	Bytes     int64  `json:"bytes"`
	Purpose   string `json:"purpose"`
	CreatedAt int64  `json:"created_at"`
	Content   []byte `json:"-"`
}

var (
	ErrFileNotFound  = errors.New("file not found")
	ErrFilesFull     = errors.New("file storage of this key is full")
	ErrBatchNotFound = errors.New("batch not found or not cancellable")
	fileIDSeq        int64
)

// MaxStoredFileBytes is what one gateway key may keep in uploaded files.
const MaxStoredFileBytes = 1 << 30

// SaveFile stores f, or returns ErrFilesFull when its key has no room left.
// Uploads that arrive together can pass the check together, so the limit can be
// exceeded by those few files.
func (r *Repo) SaveFile(ctx context.Context, f *File) error {
	var used int64
	if err := r.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(bytes), 0) FROM files WHERE api_key_id = ?`, f.APIKeyID).Scan(&used); err != nil {
		return fmt.Errorf("measure stored files: %w", err)
	}
	if used+f.Bytes > MaxStoredFileBytes {
		return ErrFilesFull
	}
	const q = `
		INSERT INTO files (id, api_key_id, filename, bytes, purpose, created_at, content)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`
	content, err := r.sealBytes(filePurpose, f.Content)
	if err != nil {
		return fmt.Errorf("save file: %w", err)
	}
	_, err = r.db.ExecContext(ctx, q, f.ID, f.APIKeyID, f.Filename, f.Bytes, f.Purpose, f.CreatedAt, content)
	return err
}

func (r *Repo) GetFile(ctx context.Context, id string) (*File, error) {
	const q = `SELECT id, api_key_id, filename, bytes, purpose, created_at FROM files WHERE id = ?`
	row := r.db.QueryRowContext(ctx, q, id)
	var f File
	err := row.Scan(&f.ID, &f.APIKeyID, &f.Filename, &f.Bytes, &f.Purpose, &f.CreatedAt)
	if isNoRows(err) {
		return nil, ErrFileNotFound
	}
	return &f, err
}

func (r *Repo) GetFileContentForKey(ctx context.Context, id, apiKeyID string) ([]byte, error) {
	const q = `SELECT content FROM files WHERE id = ? AND api_key_id = ?`
	var content []byte
	err := r.db.QueryRowContext(ctx, q, id, apiKeyID).Scan(&content)
	if isNoRows(err) {
		return nil, ErrFileNotFound
	}
	if err != nil {
		return nil, err
	}
	return r.openBytes(filePurpose, content)
}

func (r *Repo) GetFileContent(ctx context.Context, id string) ([]byte, error) {
	const q = `SELECT content FROM files WHERE id = ?`
	var content []byte
	err := r.db.QueryRowContext(ctx, q, id).Scan(&content)
	if isNoRows(err) {
		return nil, ErrFileNotFound
	}
	if err != nil {
		return nil, err
	}
	return r.openBytes(filePurpose, content)
}

func (r *Repo) ListFilesForKey(ctx context.Context, apiKeyID, purpose string) ([]*File, error) {
	var q string
	var args []any
	if purpose != "" {
		q = `SELECT id, api_key_id, filename, bytes, purpose, created_at FROM files WHERE api_key_id = ? AND purpose = ? ORDER BY created_at DESC`
		args = append(args, apiKeyID, purpose)
	} else {
		q = `SELECT id, api_key_id, filename, bytes, purpose, created_at FROM files WHERE api_key_id = ? ORDER BY created_at DESC`
		args = append(args, apiKeyID)
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var files []*File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ID, &f.APIKeyID, &f.Filename, &f.Bytes, &f.Purpose, &f.CreatedAt); err != nil {
			return nil, err
		}
		files = append(files, &f)
	}
	return files, rows.Err()
}

func (r *Repo) ListFiles(ctx context.Context, purpose string) ([]*File, error) {
	var q string
	var args []any
	if purpose != "" {
		q = `SELECT id, api_key_id, filename, bytes, purpose, created_at FROM files WHERE purpose = ? ORDER BY created_at DESC`
		args = append(args, purpose)
	} else {
		q = `SELECT id, api_key_id, filename, bytes, purpose, created_at FROM files ORDER BY created_at DESC`
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var files []*File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ID, &f.APIKeyID, &f.Filename, &f.Bytes, &f.Purpose, &f.CreatedAt); err != nil {
			return nil, err
		}
		files = append(files, &f)
	}
	return files, rows.Err()
}

func (r *Repo) DeleteFileForKey(ctx context.Context, id, apiKeyID string) error {
	const q = `DELETE FROM files WHERE id = ? AND api_key_id = ?`
	res, err := r.db.ExecContext(ctx, q, id, apiKeyID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrFileNotFound
	}
	return nil
}

func (r *Repo) DeleteFile(ctx context.Context, id string) error {
	const q = `DELETE FROM files WHERE id = ?`
	res, err := r.db.ExecContext(ctx, q, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrFileNotFound
	}
	return nil
}

// GenerateFileID mints a unique identifier for uploaded files.
func GenerateFileID() string {
	seq := atomic.AddInt64(&fileIDSeq, 1)
	return fmt.Sprintf("file_%d_%d", time.Now().UnixNano(), seq)
}
