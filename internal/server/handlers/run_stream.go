// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// rawJobWorker resolves the worker client and job ID behind a Job for a read/stream
// endpoint, answering 4xx/5xx on failure.
func (h *JobActionHandler) rawJobWorker(w http.ResponseWriter, r *http.Request) (*kubeadp.Client, string, bool) {
	c, _, jobID, err := h.resolveJobWorker(r.Context(), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		writeResolveError(w, err)
		return nil, "", false
	}
	return c, jobID, true
}

// diffServeLimit is the largest diff the operator serves over the REST API.
// A larger diff is not a failure of the job or the worker; the 413 answer
// names the limit and the way to see the changes (kubeadp-cli, file list).
const diffServeLimit = 16 << 20 // 16 MiB

// Diff handles GET .../jobs/{name}/diff
func (h *JobActionHandler) Diff(w http.ResponseWriter, r *http.Request) {
	stat := r.URL.Query().Get("stat") == "true"

	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}

	diffStr, err := c.DiffLimited(r.Context(), jobID, stat, diffServeLimit)
	if err != nil {
		var tooLarge *kubeadp.DiffTooLargeError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "DiffTooLarge",
				fmt.Sprintf("the diff of this job is larger than the %d MiB limit served by the operator; inspect the changes in the job's file list, or read the full patch on the Agent with kubeadp-cli job diff <job-id>", diffServeLimit>>20))
			return
		}
		writeWorkerError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(diffStr))
}

// Files handles GET .../jobs/{name}/files
func (h *JobActionHandler) Files(w http.ResponseWriter, r *http.Request) {
	serveFiles(w, r, func(ctx context.Context, path string, depth *uint32) ([]kubeadp.FileEntry, error) {
		c, _, jobID, err := h.resolveJobWorker(ctx, chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		if err != nil {
			return nil, resolveError{err}
		}
		return c.Files(ctx, jobID, path, depth)
	})
}

// Cat handles GET .../jobs/{name}/cat
func (h *JobActionHandler) Cat(w http.ResponseWriter, r *http.Request) {
	serveFile(w, r, func(ctx context.Context, path, lines string, maxBytes *uint64) (string, error) {
		c, _, jobID, err := h.resolveJobWorker(ctx, chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		if err != nil {
			return "", resolveError{err}
		}
		return c.Cat(ctx, jobID, path, lines, maxBytes)
	})
}

// Report handles GET .../jobs/{name}/report: the final response of the engine
// in full (status.worker.result is cut).
func (h *JobActionHandler) Report(w http.ResponseWriter, r *http.Request) {
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}
	result, err := c.Result(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"report": result.Response})
}

// Log handles GET .../jobs/{name}/job-log. With format=json it returns the
// typed entries of the engine session instead of the raw text. An optional
// `limit` bounds the returned portion (bytes, cut at a full line); the response
// carries `has_more`.
func (h *JobActionHandler) Log(w http.ResponseWriter, r *http.Request) {
	offset := uint64(0)
	if offStr := r.URL.Query().Get("offset"); offStr != "" {
		off, err := strconv.ParseUint(offStr, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid offset parameter", "offset must be a non-negative integer")
			return
		}
		offset = off
	}
	limit := uint64(kubeadp.DefaultLogLimit)
	if limStr := r.URL.Query().Get("limit"); limStr != "" {
		lim, err := strconv.ParseUint(limStr, 10, 64)
		if err != nil || lim == 0 {
			writeError(w, http.StatusBadRequest, "Invalid limit parameter", "limit must be a positive integer of bytes")
			return
		}
		limit = lim
	}

	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}

	if r.URL.Query().Get("format") == "json" {
		entries, nextOffset, hasMore, err := c.TranscriptPortion(r.Context(), jobID, offset, limit)
		if err != nil {
			writeWorkerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next_offset": nextOffset, "has_more": hasMore})
		return
	}

	content, nextOffset, hasMore, err := c.LogPortion(r.Context(), jobID, offset, limit)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"log":         content,
		"next_offset": nextOffset,
		"has_more":    hasMore,
	})
}

// Events handles GET .../jobs/{name}/events (SSE)
func (h *JobActionHandler) Events(w http.ResponseWriter, r *http.Request) {
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}

	eventChan, err := c.Events(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	flusher, ok2 := w.(http.Flusher)
	if !ok2 {
		writeError(w, http.StatusInternalServerError, "StreamingUnsupported", "Streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-eventChan:
			if !open {
				return
			}
			data, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Kind, string(data))
			flusher.Flush()
		}
	}
}

// Todo handles GET .../jobs/{name}/todo
func (h *JobActionHandler) Todo(w http.ResponseWriter, r *http.Request) {
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}
	items, err := c.Todo(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// Permissions handles GET .../jobs/{name}/permissions
func (h *JobActionHandler) Permissions(w http.ResponseWriter, r *http.Request) {
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}
	perms, err := c.Permissions(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, perms)
}
