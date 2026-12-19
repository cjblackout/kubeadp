// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// A2ARenewHandler handles TokenRequest renewals for per-session and per-job
// ServiceAccounts on behalf of their owning Agent daemon.
type A2ARenewHandler struct {
	clientset  kubernetes.Interface
	kubeClient client.Reader
}

// NewA2ARenewHandler creates a new A2ARenewHandler.
func NewA2ARenewHandler(clientset kubernetes.Interface, kubeClient client.Reader) *A2ARenewHandler {
	return &A2ARenewHandler{
		clientset:  clientset,
		kubeClient: kubeClient,
	}
}

// RenewTokenRequest is the request body for POST /api/v1/namespaces/{namespace}/a2a/tokens/renew.
type RenewTokenRequest struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// RenewTokenResponse is the response body for a renewed A2A mesh token.
type RenewTokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expiresAt"`
	Audience  string `json:"audience"`
	Subject   string `json:"subject"`
}

// RenewToken handles POST /api/v1/namespaces/{namespace}/a2a/tokens/renew.
func (h *A2ARenewHandler) RenewToken(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	if namespace == "" {
		writeJSONError(w, http.StatusBadRequest, "namespace is required")
		return
	}

	token := extractBearerToken(r.Header.Get("Authorization"))
	if token == "" {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req RenewTokenRequest
	if r.Body == nil {
		writeJSONError(w, http.StatusBadRequest, "request body is required")
		return
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name == "" || (req.Kind != "session" && req.Kind != "job") {
		writeJSONError(w, http.StatusBadRequest, "kind (session|job) and name are required")
		return
	}

	if len(validation.IsDNS1123Subdomain(req.Name)) > 0 {
		writeJSONError(w, http.StatusBadRequest, "name is not a valid resource name")
		return
	}

	tr, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     token,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		slog.Error("token review failed for a2a renew", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !tr.Status.Authenticated || !slices.Contains(tr.Status.Audiences, a2a.DefaultMeshAudience) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	saPrefix := "system:serviceaccount:" + namespace + ":"
	if !strings.HasPrefix(tr.Status.User.Username, saPrefix) {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return
	}
	callerSA := strings.TrimPrefix(tr.Status.User.Username, saPrefix)

	var agentList kubeadpv1alpha1.AgentList
	if err := h.kubeClient.List(r.Context(), &agentList, client.InNamespace(namespace)); err != nil {
		slog.Error("failed to list agents for a2a renew", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	var callerAgent *kubeadpv1alpha1.Agent
	for i := range agentList.Items {
		ag := &agentList.Items[i]
		effectiveSA := ag.Spec.ServiceAccountName
		if effectiveSA == "" {
			effectiveSA = a2a.AgentSAName(ag.Name)
		}
		if effectiveSA == callerSA {
			callerAgent = ag
			break
		}
	}
	if callerAgent == nil {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return
	}

	var targetSA string
	switch req.Kind {
	case "session":
		var sess kubeadpv1alpha1.AgentSession
		if err := h.kubeClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: req.Name}, &sess); err != nil {
			if apierrors.IsNotFound(err) {
				writeJSONError(w, http.StatusNotFound, "session not found")
				return
			}
			slog.Error("failed to get session for a2a renew", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if sess.Spec.AgentRef.Name != callerAgent.Name {
			writeJSONError(w, http.StatusForbidden, "forbidden")
			return
		}
		targetSA = a2a.SessionSAName(sess.Name)
	case "job":
		targetSA = a2a.JobSAName(req.Name)
		var job kubeadpv1alpha1.Job
		if err := h.kubeClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: req.Name}, &job); err != nil {
			if !apierrors.IsNotFound(err) {
				slog.Error("failed to get job for a2a renew", "error", err)
				writeJSONError(w, http.StatusInternalServerError, "internal server error")
				return
			}
			// Direct-started job without a Job CR yet: create SA + bound Secret
			// labeled for adoption and orphan GC.
			f := false
			labels := map[string]string{
				"app.kubernetes.io/managed-by": "kubeadp-operator",
				"kubeadp.io/agent":             callerAgent.Name,
				"kubeadp.io/a2a-unadopted-job": req.Name,
			}
			// An existing identity for this job name must belong to the caller's
			// own Agent: another Agent's unadopted job must not be renewable here.
			if existing, getErr := h.clientset.CoreV1().ServiceAccounts(namespace).Get(r.Context(), targetSA, metav1.GetOptions{}); getErr == nil {
				if existing.Labels["kubeadp.io/agent"] != callerAgent.Name {
					writeJSONError(w, http.StatusForbidden, "forbidden")
					return
				}
			} else if !apierrors.IsNotFound(getErr) {
				slog.Error("failed to get unadopted job ServiceAccount", "error", getErr)
				writeJSONError(w, http.StatusInternalServerError, "internal server error")
				return
			}
			if _, err := h.clientset.CoreV1().ServiceAccounts(namespace).Create(r.Context(), &corev1.ServiceAccount{
				ObjectMeta: metav1.ObjectMeta{
					Name:      targetSA,
					Namespace: namespace,
					Labels:    labels,
				},
				AutomountServiceAccountToken: &f,
			}, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				slog.Error("failed to create unadopted job ServiceAccount", "error", err)
				writeJSONError(w, http.StatusInternalServerError, "internal server error")
				return
			}
			if _, err := h.clientset.CoreV1().Secrets(namespace).Create(r.Context(), &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      targetSA,
					Namespace: namespace,
					Labels:    labels,
				},
				Type: corev1.SecretTypeOpaque,
			}, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				slog.Error("failed to create unadopted job bound Secret", "error", err)
				writeJSONError(w, http.StatusInternalServerError, "internal server error")
				return
			}
		} else if job.Spec.AgentRef == nil || job.Spec.AgentRef.Name != callerAgent.Name {
			writeJSONError(w, http.StatusForbidden, "forbidden")
			return
		}
	}

	sec, err := h.clientset.CoreV1().Secrets(namespace).Get(r.Context(), targetSA, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeJSONError(w, http.StatusNotFound, "bound secret not found")
			return
		}
		slog.Error("failed to get bound secret for a2a renew", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	exp := a2a.MeshTokenExpirationSeconds
	treq, err := h.clientset.CoreV1().ServiceAccounts(namespace).CreateToken(r.Context(), targetSA, &authv1.TokenRequest{
		Spec: authv1.TokenRequestSpec{
			Audiences:         []string{a2a.DefaultMeshAudience},
			ExpirationSeconds: &exp,
			BoundObjectRef: &authv1.BoundObjectReference{
				Kind:       "Secret",
				APIVersion: "v1",
				Name:       sec.Name,
				UID:        sec.UID,
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		slog.Error("TokenRequest failed for a2a renew", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(RenewTokenResponse{
		Token:     treq.Status.Token,
		ExpiresAt: treq.Status.ExpirationTimestamp.UTC().Format(time.RFC3339),
		Audience:  a2a.DefaultMeshAudience,
		Subject:   "system:serviceaccount:" + namespace + ":" + targetSA,
	})
}
