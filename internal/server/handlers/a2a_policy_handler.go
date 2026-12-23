// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/a2a"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// A2APolicyHandler serves the compiled A2A policy bundle (SPEC §7.9
// GET /a2a/v1/policy, served at /api/v1/a2a/v1/policy). Like the directory,
// it is mounted OUTSIDE the /api/v1 user-auth chain: daemons present a
// kubeadp-mesh ServiceAccount token that the regular TokenReview rejects. The
// handler authenticates mesh tokens itself (reusing the directory handler's
// authentication) and serves the compiled policy bundle from the shared
// BundleStore.
//
// The bundle is trusted as-is: the daemon pulls it over the authenticated
// operator channel, so there is no signature . The handler still stamps a sha256 content
// hash the daemon can check over the channel.
//
// DEPRECATED: this endpoint is kept for agents of the 2026.12.1 release for
// one release. It now serves the same compiled bundle the server evaluates
// itself; agents no longer need a policy endpoint.
type A2APolicyHandler struct {
	dir     *A2ADirectoryHandler
	reader  client.Reader
	store   *a2a.BundleStore
	nowFunc func() time.Time
}

// NewA2APolicyHandler creates a new A2APolicyHandler. The directory handler is
// reused for authentication (mesh token + ServiceAccount -> Agent mapping);
// store is the one BundleStore shared with the messages handler, so all paths
// compile and serve the same snapshot.
func NewA2APolicyHandler(reader client.Reader, kubeClient client.Client, clientset kubernetes.Interface, authConfig authmiddleware.AuthConfig, store *a2a.BundleStore) *A2APolicyHandler {
	return &A2APolicyHandler{
		dir:     NewA2ADirectoryHandler(kubeClient, clientset, "", authConfig),
		reader:  reader,
		store:   store,
		nowFunc: time.Now,
	}
}

// GetPolicy handles GET /api/v1/a2a/v1/policy. It serves the compiled policy
// bundle from the shared BundleStore, rebuilt only when the mesh inputs change.
// When the caller passes ?since=<revision> and that is the current revision,
// it answers 304 Not Modified so a caching daemon can poll cheaply.
func (h *A2APolicyHandler) GetPolicy(w http.ResponseWriter, r *http.Request) {
	scope, err := h.dir.authenticate(w, r)
	if err != nil || scope == nil {
		// authenticate already wrote the error response.
		return
	}

	bundle, _, problems, err := h.store.Snapshot(r.Context(), h.reader, h.nowFunc())
	if err != nil {
		slog.Error("failed to load a2a policy bundle", "error", err)
		writeK8sError(w, "Failed to compile A2A policy bundle", err)
		return
	}
	for _, p := range problems {
		slog.Warn("a2a policy compile problem", "problem", p)
	}

	if sinceRaw := r.URL.Query().Get("since"); sinceRaw != "" {
		since, perr := strconv.ParseInt(sinceRaw, 10, 64)
		if perr == nil && since == bundle.Revision {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	hash, err := a2a.BundleBodyHash(bundle)
	if err != nil {
		slog.Error("failed to hash a2a policy bundle", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	// The snapshot is shared between requests: stamp a copy.
	stamped := *bundle
	stamped.SHA256 = hash

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(&stamped)
}
