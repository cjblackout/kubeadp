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

	// problemMu guards seenProblems: the compile problems of the last served
	// bundle, keyed by compileProblemKey. A problem that disappears between
	// two bundles closes its failure episode with a closing line.
	problemMu    sync.Mutex
	seenProblems map[string]struct{}
}

// NewA2APolicyHandler creates a new A2APolicyHandler. The directory handler is
// reused for authentication (mesh token + ServiceAccount -> Agent mapping);
// store is the one BundleStore shared with the messages handler, so all paths
// compile and serve the same snapshot.
func NewA2APolicyHandler(reader client.Reader, kubeClient client.Client, clientset kubernetes.Interface, authConfig authmiddleware.AuthConfig, store *a2a.BundleStore) *A2APolicyHandler {
	return &A2APolicyHandler{
		dir:          NewA2ADirectoryHandler(kubeClient, clientset, "", authConfig),
		reader:       reader,
		store:        store,
		nowFunc:      time.Now,
		seenProblems: make(map[string]struct{}),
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

// logProblems reports the bundle's compile problems with the repetition
// control of the logging package: the first report of a problem is written at
// once and stays limited until the problem changes, and a problem that
// disappears from the bundle closes its episode with a closing line. The
// bundle is polled by every agent, so per-request logging is never used.
// Finished Jobs of a deleted Agent do not reach this method: the bundle
// compiler leaves them out without a problem.
func (h *A2APolicyHandler) logProblems(r *http.Request, revision int64, problems []string) {
	current := make(map[string]struct{}, len(problems))
	for _, p := range problems {
		key := compileProblemKey(p)
		current[key] = struct{}{}
		logging.RequestFail(r, logging.LevelWarn, key, "a2a policy compile problem", errors.New(p), logging.Raw("revision", revision))
	}
	h.problemMu.Lock()
	defer h.problemMu.Unlock()
	for key := range h.seenProblems {
		if _, ok := current[key]; ok {
			continue
		}
		logging.Succeeded(key)
		delete(h.seenProblems, key)
	}
	for key := range current {
		h.seenProblems[key] = struct{}{}
	}
}

// compileProblemKey is the repetition-control key of one compile problem. The
// problem text names the object that causes it, so the key identifies the
// failing operation and changes exactly when the problem changes; it carries
// no revision or other changing part.
func compileProblemKey(problem string) string { return "a2a-compile:" + problem }
