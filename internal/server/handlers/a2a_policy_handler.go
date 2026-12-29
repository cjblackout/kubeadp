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

	// logMu guards lastLoggedRev: a compile problem is reported once per bundle
	// revision, not once per request, because the bundle is polled by every agent.
	logMu         sync.Mutex
	lastLoggedRev int64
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
	scope, _, err := h.dir.authenticate(w, r)
	if err != nil || scope == nil {
		// authenticate already wrote the error response.
		return
	}

	bundle, problems, body, err := h.store.Served(r.Context(), h.reader, h.nowFunc())
	if err != nil {
		if isCallerAbort(err) {
			// The caller gave up; nothing to answer and not a fault to log loudly.
			logging.RequestLog(r, logging.LevelDebug, "a2a policy request aborted", err)
			return
		}
		logging.RequestFail(r, logging.LevelError, "a2a policy bundle load", "failed to load a2a policy bundle", err)
		writeK8sError(w, "Failed to compile A2A policy bundle", err)
		return
	}
	h.logProblems(r, bundle.Revision, problems)

	if sinceRaw := r.URL.Query().Get("since"); sinceRaw != "" {
		since, perr := strconv.ParseInt(sinceRaw, 10, 64)
		if perr == nil && since == bundle.Revision {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	// The served body is computed once per rebuild and shared by every request.
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// logProblems reports the bundle's compile problems, once per bundle revision.
// The bundle is polled by every agent, so logging per request floods the log.
func (h *A2APolicyHandler) logProblems(r *http.Request, revision int64, problems []string) {
	if len(problems) == 0 {
		return
	}
	h.logMu.Lock()
	defer h.logMu.Unlock()
	if revision == h.lastLoggedRev {
		return
	}
	h.lastLoggedRev = revision
	for _, p := range problems {
		logging.RequestLog(r, logging.LevelWarn, "a2a policy compile problem", errors.New(p), logging.Raw("revision", revision))
	}
}
