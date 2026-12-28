package batches

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"9router/proxy/internal/db"
	"9router/proxy/internal/handlerutil"
)

// BatchHandler handles batch-related API endpoints.
type BatchHandler struct {
	repo *db.Repo
}

func NewBatchHandler(repo *db.Repo) *BatchHandler {
	return &BatchHandler{repo: repo}
}

// CreateBatchRequest represents the request body for creating a batch.
type CreateBatchRequest struct {
	InputFileID      string          `json:"input_file_id"`
	Endpoint         string          `json:"endpoint"`
	CompletionWindow string          `json:"completion_window"`
	Metadata         json.RawMessage `json:"metadata,omitempty"`
}

func (h *BatchHandler) HandleCreateBatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req CreateBatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Invalid JSON body")
		return
	}

	if req.InputFileID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing required field: input_file_id")
		return
	}
	if req.Endpoint == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing required field: endpoint")
		return
	}
	if req.CompletionWindow == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing required field: completion_window")
		return
	}
	apiKeyID := requestAPIKeyID(r)
	f, err := h.repo.GetFile(ctx, req.InputFileID)
	if err != nil || f == nil || f.APIKeyID != apiKeyID {
		if err == nil || errors.Is(err, db.ErrFileNotFound) {
			handlerutil.WriteJSONError(w, http.StatusBadRequest, "Invalid file_id: file not found")
			return
		}
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to validate input file")
		return
	}

	batch, err := h.repo.CreateBatchForKey(ctx, apiKeyID, req.InputFileID, req.Endpoint, req.CompletionWindow, req.Metadata)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to create batch")
		return
	}

	response := batchToResponse(batch)
	handlerutil.WriteJSON(w, http.StatusCreated, response)
}

func (h *BatchHandler) HandleListBatches(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = min(n, 100)
		}
	}

	after := r.URL.Query().Get("after")
	status := r.URL.Query().Get("status")

	filter := db.BatchFilter{
		Limit:    limit,
		After:    after,
		Status:   status,
		APIKeyID: requestAPIKeyID(r),
		ScopeKey: true,
	}

	batches, err := h.repo.ListBatches(ctx, filter)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to list batches")
		return
	}

	data := make([]map[string]any, len(batches))
	for i, b := range batches {
		data[i] = batchToResponse(b)
	}

	response := map[string]any{
		"object": "list",
		"data":   data,
	}

	handlerutil.WriteJSON(w, http.StatusOK, response)
}

func (h *BatchHandler) HandleGetBatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	batchID := r.PathValue("batch_id")
	if batchID == "" {
		batchID = chi.URLParam(r, "batch_id")
	}
	if batchID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing batch_id")
		return
	}

	batch, err := h.repo.GetBatch(ctx, batchID)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to get batch")
		return
	}
	if batch == nil || batch.APIKeyID != requestAPIKeyID(r) {
		handlerutil.WriteJSONError(w, http.StatusNotFound, "Batch not found")
		return
	}

	response := batchToResponse(batch)
	handlerutil.WriteJSON(w, http.StatusOK, response)
}

func (h *BatchHandler) HandleCancelBatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	batchID := r.PathValue("batch_id")
	if batchID == "" {
		batchID = chi.URLParam(r, "batch_id")
	}
	if batchID == "" {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "Missing batch_id")
		return
	}

	apiKeyID := requestAPIKeyID(r)
	err := h.repo.CancelBatchForKey(ctx, batchID, apiKeyID)
	if err != nil {
		if errors.Is(err, db.ErrBatchNotFound) {
			handlerutil.WriteJSONError(w, http.StatusNotFound, "Batch not found or not cancellable")
			return
		}
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to cancel batch")
		return
	}

	// Return the updated batch
	batch, err := h.repo.GetBatch(ctx, batchID)
	if err != nil || batch == nil || batch.APIKeyID != apiKeyID {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "Failed to get batch after cancellation")
		return
	}

	response := batchToResponse(batch)
	handlerutil.WriteJSON(w, http.StatusOK, response)
}

func batchToResponse(b *db.Batch) map[string]any {
	resp := map[string]any{
		"id":                b.ID,
		"object":            "batch",
		"input_file_id":     b.InputFileID,
		"endpoint":          b.Endpoint,
		"completion_window": b.CompletionWindow,
		"status":            b.Status,
		"created_at":        b.CreatedAt,
	}

	if b.OutputFileID.Valid {
		resp["output_file_id"] = b.OutputFileID.String
	}
	if b.ErrorFileID.Valid {
		resp["error_file_id"] = b.ErrorFileID.String
	}
	if b.CompletedAt.Valid {
		resp["completed_at"] = b.CompletedAt.Int64
	}
	if b.CancelledAt.Valid {
		resp["cancelled_at"] = b.CancelledAt.Int64
	}
	if b.Metadata != nil && len(*b.Metadata) > 0 {
		resp["metadata"] = json.RawMessage(*b.Metadata)
	}

	return resp
}
