// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"strings"

	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// A2AJobsHandler handles attested job registration from worker daemons
// (M4: POST /api/v1/a2a/v1/jobs).
type A2AJobsHandler struct {
	k8sClient client.Client
	clientset kubernetes.Interface
}

// NewA2AJobsHandler constructs an A2AJobsHandler.
func NewA2AJobsHandler(k8sClient client.Client, clientset kubernetes.Interface) *A2AJobsHandler {
	return &A2AJobsHandler{
		k8sClient: k8sClient,
		clientset: clientset,
	}
}

type registerJobRequest struct {
	JobID        string `json:"jobId"`
	Namespace    string `json:"namespace"`
	StarterToken string `json:"starterToken"`
}

type registerJobResponse struct {
	Lineage string `json:"lineage"`
	Starter string `json:"starter"`
}

// RegisterJob verifies the worker's mesh token and the starter's mesh token
// via TokenReview, derives the lineage root, and stamps kubeadp.io/a2a-lineage
// on the Job CR. A worker's own claim about a parent is never trusted.
func (h *A2AJobsHandler) RegisterJob(w http.ResponseWriter, r *http.Request) {
	if h.clientset == nil {
		writeError(w, http.StatusServiceUnavailable, "token review unavailable", "")
		return
	}
	workerToken := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if workerToken == "" {
		writeError(w, http.StatusUnauthorized, "missing bearer token", "")
		return
	}
	workerReview, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     workerToken,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}, metav1.CreateOptions{})
	if err != nil || !workerReview.Status.Authenticated {
		writeError(w, http.StatusUnauthorized, "invalid worker mesh token", "")
		return
	}

	var req registerJobRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", err.Error())
		return
	}
	if req.JobID == "" || req.Namespace == "" || req.StarterToken == "" {
		writeError(w, http.StatusBadRequest, "jobId, namespace, and starterToken are required", "")
		return
	}

	starterReview, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     req.StarterToken,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}, metav1.CreateOptions{})
	if err != nil || !starterReview.Status.Authenticated {
		writeError(w, http.StatusUnauthorized, "invalid starter mesh token", "")
		return
	}

	starterUser := starterReview.Status.User.Username
	rootUID := h.resolveStarterLineage(r, req.Namespace, starterUser, string(starterReview.Status.User.UID))

	// Stamp the derived lineage root on the child Job CR.
	var jobList kubeadpv1alpha1.JobList
	if err := h.k8sClient.List(r.Context(), &jobList, client.InNamespace(req.Namespace)); err == nil {
		for i := range jobList.Items {
			j := &jobList.Items[i]
			if j.Name == req.JobID || j.Status.JobID == req.JobID {
				if j.Labels == nil {
					j.Labels = make(map[string]string)
				}
				j.Labels[a2a.LabelLineage] = rootUID
				_ = h.k8sClient.Update(r.Context(), j)
				break
			}
		}
	}

	writeJSON(w, http.StatusOK, registerJobResponse{
		Lineage: rootUID,
		Starter: starterUser,
	})
}

// resolveStarterLineage derives the lineage root UID from the starter's
// TokenReview identity (system:serviceaccount:<ns>:<sa>). When the starter is
// a Job or AgentSession, the child inherits the starter's kubeadp.io/a2a-lineage
// label (or the starter's own UID if it is a root without the label yet).
func (h *A2AJobsHandler) resolveStarterLineage(r *http.Request, defaultNS, starterUser, fallbackUID string) string {
	const saPrefix = "system:serviceaccount:"
	if !strings.HasPrefix(starterUser, saPrefix) {
		return fallbackUID
	}
	rest := strings.TrimPrefix(starterUser, saPrefix)
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 {
		return fallbackUID
	}
	ns, saName := parts[0], parts[1]
	if ns == "" {
		ns = defaultNS
	}

	switch {
	case strings.HasPrefix(saName, a2a.JobSAPrefix):
		var jobs kubeadpv1alpha1.JobList
		if err := h.k8sClient.List(r.Context(), &jobs, client.InNamespace(ns)); err == nil {
			trimmed := strings.TrimPrefix(saName, a2a.JobSAPrefix)
			for i := range jobs.Items {
				j := &jobs.Items[i]
				if j.Name == trimmed || a2a.JobSAName(j.Name) == saName {
					if l := j.Labels[a2a.LabelLineage]; l != "" {
						return l
					}
					if j.UID != "" {
						return string(j.UID)
					}
				}
			}
		}
	case strings.HasPrefix(saName, a2a.SessionSAPrefix):
		var sessions kubeadpv1alpha1.AgentSessionList
		if err := h.k8sClient.List(r.Context(), &sessions, client.InNamespace(ns)); err == nil {
			trimmed := strings.TrimPrefix(saName, a2a.SessionSAPrefix)
			for i := range sessions.Items {
				s := &sessions.Items[i]
				if s.Name == trimmed || a2a.SessionSAName(s.Name) == saName {
					if l := s.Labels[a2a.LabelLineage]; l != "" {
						return l
					}
					if s.UID != "" {
						return string(s.UID)
					}
				}
			}
		}
	}
	return fallbackUID
}
