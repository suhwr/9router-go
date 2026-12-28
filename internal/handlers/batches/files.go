package batches

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
	"9router/proxy/internal/middleware"
)

const (
	maxFilenameLength = 1024
	maxPurposeLength  = 64
)

// FileHandler handles file-related API endpoints for batch processing.
type FileHandler struct {
	repo *db.Repo
}

func NewFileHandler(repo *db.Repo) *FileHandler {
	return &FileHandler{repo: repo}
}

func requestAPIKeyID(r *http.Request) string {
	if k := middleware.GetAuthenticatedApiKey(r); k != nil {
		return k.ID
	}
	return ""
}

func (h *FileHandler) HandleCreateFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	err := r.ParseMultipartForm(32 << 20) // 32 MB max
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Failed to parse multipart form")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, header, err := r.FormFile("file")
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing 'file' field in multipart form")
		return
	}
	defer func() { _ = file.Close() }()

	purpose := r.FormValue("purpose")
	if purpose == "" {
		purpose = "batch"
	}

	if len(header.Filename) > maxFilenameLength || len(purpose) > maxPurposeLength {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "File name or purpose is too long")
		return
	}

	content, err := io.ReadAll(file)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to read file content")
		return
	}

	fileID := db.GenerateFileID()
	now := time.Now().Unix()

	f := &db.File{
		ID:        fileID,
		APIKeyID:  requestAPIKeyID(r),
		Filename:  header.Filename,
		Bytes:     int64(len(content)),
		Purpose:   purpose,
		CreatedAt: now,
		Content:   content,
	}

	err = h.repo.SaveFile(ctx, f)
	if errors.Is(err, db.ErrFilesFull) {
		handlerutil.WriteJSONError(w, http.StatusRequestEntityTooLarge, "This key has used its 1 GiB of file storage. Delete files it no longer needs.")
		return
	}
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to save file")
		return
	}

	response := map[string]any{
		"id":         fileID,
		"object":     "file",
		"bytes":      f.Bytes,
		"created_at": f.CreatedAt,
		"filename":   f.Filename,
		"purpose":    f.Purpose,
	}

	handlerutil.WriteJSON(w, http.StatusCreated, response)
}

func (h *FileHandler) HandleListFiles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	purpose := r.URL.Query().Get("purpose")

	files, err := h.repo.ListFilesForKey(ctx, requestAPIKeyID(r), purpose)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to list files")
		return
	}

	data := make([]map[string]any, len(files))
	for i, f := range files {
		data[i] = map[string]any{
			"id":         f.ID,
			"object":     "file",
			"bytes":      f.Bytes,
			"created_at": f.CreatedAt,
			"filename":   f.Filename,
			"purpose":    f.Purpose,
		}
	}

	response := map[string]any{
		"object": "list",
		"data":   data,
	}

	handlerutil.WriteJSON(w, http.StatusOK, response)
}

func (h *FileHandler) HandleGetFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	fileID := r.PathValue("file_id")
	if fileID == "" {
		fileID = chi.URLParam(r, "file_id")
	}
	if fileID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing file_id")
		return
	}

	f, err := h.repo.GetFile(ctx, fileID)
	if err != nil || (f != nil && f.APIKeyID != requestAPIKeyID(r)) {
		if err == nil || errors.Is(err, db.ErrFileNotFound) {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "File not found")
			return
		}
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to get file")
		return
	}

	response := map[string]any{
		"id":         f.ID,
		"object":     "file",
		"bytes":      f.Bytes,
		"created_at": f.CreatedAt,
		"filename":   f.Filename,
		"purpose":    f.Purpose,
	}

	handlerutil.WriteJSON(w, http.StatusOK, response)
}

func (h *FileHandler) HandleGetFileContent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	fileID := r.PathValue("file_id")
	if fileID == "" {
		fileID = chi.URLParam(r, "file_id")
	}
	if fileID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing file_id")
		return
	}

	content, err := h.repo.GetFileContentForKey(ctx, fileID, requestAPIKeyID(r))
	if err != nil {
		if errors.Is(err, db.ErrFileNotFound) {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "File not found")
			return
		}
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to get file content")
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment")
	_, _ = w.Write(content)
}

func (h *FileHandler) HandleDeleteFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	fileID := r.PathValue("file_id")
	if fileID == "" {
		fileID = chi.URLParam(r, "file_id")
	}
	if fileID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing file_id")
		return
	}

	err := h.repo.DeleteFileForKey(ctx, fileID, requestAPIKeyID(r))
	if err != nil {
		if errors.Is(err, db.ErrFileNotFound) {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "File not found")
			return
		}
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to delete file")
		return
	}

	response := map[string]any{
		"id":      fileID,
		"object":  "file",
		"deleted": true,
	}

	handlerutil.WriteJSON(w, http.StatusOK, response)
}
