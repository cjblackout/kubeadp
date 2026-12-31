// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// resolveError is an error from finding the run or its Agent, before the Agent
// was asked for a file.
type resolveError struct{ error }

func (e resolveError) Unwrap() error { return e.error }

func writeFileError(w http.ResponseWriter, err error) {
	var resolve resolveError
	if errors.As(err, &resolve) {
		writeResolveError(w, resolve.error)
		return
	}
	writeWorkerError(w, err)
}

// serveFiles answers ?path=&depth= with the files in the folder of a job or session.
func serveFiles(w http.ResponseWriter, r *http.Request, list func(ctx context.Context, path string, depth *uint32) ([]kubeadp.FileEntry, error)) {
	var depth *uint32
	if s := r.URL.Query().Get("depth"); s != "" {
		d, err := strconv.ParseUint(s, 10, 32)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid depth parameter", "depth must be a non-negative integer")
			return
		}
		d32 := uint32(d)
		depth = &d32
	}
	files, err := list(r.Context(), r.URL.Query().Get("path"), depth)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if files == nil {
		files = []kubeadp.FileEntry{}
	}
	writeJSON(w, http.StatusOK, files)
}

// serveFile answers ?path=&lines=&max_bytes= with the text of one file.
func serveFile(w http.ResponseWriter, r *http.Request, read func(ctx context.Context, path, lines string, maxBytes *uint64) (string, error)) {
	q := r.URL.Query()
	var maxBytes *uint64
	if s := q.Get("max_bytes"); s != "" {
		mb, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid max_bytes parameter", "max_bytes must be a non-negative integer")
			return
		}
		maxBytes = &mb
	}
	content, err := read(r.Context(), q.Get("path"), q.Get("lines"), maxBytes)
	if err != nil {
		writeFileError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, content)
}
