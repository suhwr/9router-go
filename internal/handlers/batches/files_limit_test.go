package batches

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"9router/proxy/internal/db"
)

func uploadFile(t *testing.T, h *FileHandler, filename, purpose string) int {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("content"))
	_ = form.WriteField("purpose", purpose)
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, "/v1/files", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	rec := httptest.NewRecorder()
	h.HandleCreateFile(rec, req)
	return rec.Code
}

// One gateway key must not be able to fill the disk of the whole gateway.
func TestUploadsStopAtTheStorageLimitOfTheirKey(t *testing.T) {
	database, err := db.OpenDatabase(filepath.Join(t.TempDir(), "data.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.EnsureCoreSchema(database); err != nil {
		t.Fatal(err)
	}
	repo := db.NewRepo(database)
	h := NewFileHandler(repo)

	// Another key's files do not count.
	other := &db.File{ID: "other", APIKeyID: "other-key", Filename: "a", Bytes: db.MaxStoredFileBytes, Purpose: "batch", Content: []byte("x")}
	if err := repo.SaveFile(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if code := uploadFile(t, h, "a.jsonl", "batch"); code != http.StatusCreated {
		t.Fatalf("below the limit: %d", code)
	}
	full := &db.File{ID: "full", Filename: "b", Bytes: db.MaxStoredFileBytes - 10, Purpose: "batch", Content: []byte("x")}
	if err := repo.SaveFile(context.Background(), full); err != nil {
		t.Fatal(err)
	}
	if code := uploadFile(t, h, "c.jsonl", "batch"); code != http.StatusRequestEntityTooLarge {
		t.Errorf("past the limit: %d, want 413", code)
	}
	if err := repo.DeleteFileForKey(context.Background(), "full", ""); err != nil {
		t.Fatal(err)
	}
	if code := uploadFile(t, h, "c.jsonl", "batch"); code != http.StatusCreated {
		t.Errorf("after deleting: %d, want 201", code)
	}
	// Names are stored too, and are not part of the byte count.
	if code := uploadFile(t, h, strings.Repeat("n", 5000), "batch"); code != http.StatusBadRequest {
		t.Errorf("oversized name: %d, want 400", code)
	}
	if code := uploadFile(t, h, "d.jsonl", strings.Repeat("p", 5000)); code != http.StatusBadRequest {
		t.Errorf("oversized purpose: %d, want 400", code)
	}
}
