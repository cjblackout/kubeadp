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
	rootUID := string(starterReview.Status.User.UID)

	// Look up the starter's Job or AgentSession to inherit its lineage root.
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
