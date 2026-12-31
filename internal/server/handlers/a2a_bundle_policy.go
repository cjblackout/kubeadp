// Copyright Contributors to the kubeadp project

package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/logging"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// A2APolicyHandler serves the deprecated GET /api/v1/a2a/v1/policy bundle endpoint.
type A2APolicyHandler struct {
	dir          *A2ADirectoryHandler
	reader       client.Reader
	store        *a2a.BundleStore
	nowFunc      func() time.Time
	problemMu    sync.Mutex
	seenProblems map[string]struct{}
}

func NewA2APolicyHandler(reader client.Reader, kubeClient client.Client, clientset kubernetes.Interface, authConfig authmiddleware.AuthConfig, store *a2a.BundleStore) *A2APolicyHandler {
	return &A2APolicyHandler{
		dir: NewA2ADirectoryHandler(kubeClient, clientset, "", authConfig), reader: reader,
		store: store, nowFunc: time.Now, seenProblems: map[string]struct{}{},
	}
}

func (h *A2APolicyHandler) GetPolicy(w http.ResponseWriter, r *http.Request) {
	if scope, _, err := h.dir.authenticate(w, r); err != nil || scope == nil {
		return
	}
	bundle, problems, body, err := h.store.Served(r.Context(), h.reader, h.nowFunc())
	if err != nil {
		if isCallerAbort(err) {
			logging.RequestLog(r, logging.LevelDebug, "a2a policy request aborted", err)
			return
		}
		logging.RequestFail(r, logging.LevelError, "a2a policy bundle load", "failed to load a2a policy bundle", err)
		writeK8sError(w, "Failed to compile A2A policy bundle", err)
		return
	}
	current := make(map[string]struct{}, len(problems))
	for _, p := range problems {
		key := "a2a-compile:" + p
		current[key] = struct{}{}
		logging.RequestFail(r, logging.LevelWarn, key, "a2a policy compile problem", errors.New(p), logging.Raw("revision", bundle.Revision))
	}
	h.problemMu.Lock()
	for key := range h.seenProblems {
		if _, ok := current[key]; !ok {
			logging.Succeeded(key)
			delete(h.seenProblems, key)
		}
	}
	for key := range current {
		h.seenProblems[key] = struct{}{}
	}
	h.problemMu.Unlock()
	if sinceRaw := r.URL.Query().Get("since"); sinceRaw != "" {
		if since, err := strconv.ParseInt(sinceRaw, 10, 64); err == nil && since == bundle.Revision {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}
