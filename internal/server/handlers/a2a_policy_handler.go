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

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// A2APolicyHandler serves the compiled A2A policy bundle (SPEC §7.9
// GET /a2a/v1/policy, served at /api/v1/a2a/v1/policy). Like the directory,
// it is mounted OUTSIDE the /api/v1 user-auth chain: daemons present a
// kubeadp-mesh ServiceAccount token that the regular TokenReview rejects. The
// handler authenticates mesh tokens itself (reusing the directory handler's
// authentication) and compiles a policy bundle from live cluster state.
//
// The bundle is trusted as-is: the daemon pulls it over the authenticated
// operator channel, so there is no signature (architecture v2 — the operator
// signing key was removed in M1b). The handler still stamps a sha256 content
// hash the daemon can check over the channel.
type A2APolicyHandler struct {
	dir        *A2ADirectoryHandler
	clientset  kubernetes.Interface
	kubeClient client.Reader
	nowFunc    func() time.Time
}

// NewA2APolicyHandler creates a new A2APolicyHandler. The directory handler is
// reused for authentication (mesh token + ServiceAccount -> Agent mapping).
func NewA2APolicyHandler(kubeClient client.Client, clientset kubernetes.Interface, authConfig authmiddleware.AuthConfig) *A2APolicyHandler {
	return &A2APolicyHandler{
		dir:        NewA2ADirectoryHandler(kubeClient, clientset, "", authConfig),
		clientset:  clientset,
		kubeClient: kubeClient,
		nowFunc:    time.Now,
	}
}

// GetPolicy handles GET /api/v1/a2a/v1/policy. It compiles a fresh policy
// bundle from live cluster state and returns it. When the caller passes
// ?since=<revision> and the current bundle revision is not newer, it answers
// 304 Not Modified so a caching daemon can poll cheaply.
func (h *A2APolicyHandler) GetPolicy(w http.ResponseWriter, r *http.Request) {
	scope, err := h.dir.authenticate(w, r)
	if err != nil || scope == nil {
		// authenticate already wrote the error response.
		return
	}

	now := time.Now()
	if h.nowFunc != nil {
		now = h.nowFunc()
	}

	var agents kubeadpv1alpha1.AgentList
	var sessions kubeadpv1alpha1.AgentSessionList
	var jobs kubeadpv1alpha1.JobList
	var teams kubeadpv1alpha1.TeamList
	var policies kubeadpv1alpha1.A2APolicyList
	for _, list := range []client.ObjectList{&agents, &sessions, &jobs, &teams, &policies} {
		if err := h.kubeClient.List(r.Context(), list); err != nil {
			slog.Error("failed to list policy inputs", "error", err)
			writeK8sError(w, "Failed to compile A2A policy bundle", err)
			return
		}
	}

	revision := a2a.BundleInputsRevision(agents.Items, sessions.Items, jobs.Items, teams.Items, policies.Items)

	if sinceRaw := r.URL.Query().Get("since"); sinceRaw != "" {
		since, perr := strconv.ParseInt(sinceRaw, 10, 64)
		if perr == nil && since >= revision {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	bundle, problems := a2a.CompileBundle(agents.Items, sessions.Items, jobs.Items, teams.Items, policies.Items, a2a.BundleCompileOptions{
		Revision: revision,
		IssuedAt: now,
	})
	for _, p := range problems {
		slog.Warn("a2a policy compile problem", "problem", p)
	}
	hash, err := a2a.BundleBodyHash(bundle)
	if err != nil {
		slog.Error("failed to hash a2a policy bundle", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	bundle.SHA256 = hash

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(bundle)
}
