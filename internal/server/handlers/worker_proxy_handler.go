// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// StartWorkerJob proxies a worker job start request to the Agent's worker daemon.
func (h *AgentWorkerHandler) StartWorkerJob(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
		return
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	if !json.Valid(body) {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}

	workerClient, _, err := h.resolveAgentClient(r.Context(), namespace, name)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	status, respBody, err := workerClient.DoRaw(r.Context(), http.MethodPost, "/api/v1/jobs", json.RawMessage(body))
	if err != nil {
		var apiErr *kubeadp.APIError
		if errors.As(err, &apiErr) {
			writeWorkerError(w, err)
			return
		}
		writeError(w, http.StatusBadGateway, "worker_unreachable", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(respBody)
}
