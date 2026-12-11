// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// A2ACredentialsHandler serves the A2A JWKS and credential minting endpoints.
type A2ACredentialsHandler struct {
	clientset         kubernetes.Interface
	kubeClient        client.Reader
	operatorNamespace string
	secretName        string
	nowFunc           func() time.Time
}

// NewA2ACredentialsHandler creates a new A2ACredentialsHandler.
func NewA2ACredentialsHandler(clientset kubernetes.Interface, kubeClient client.Reader) *A2ACredentialsHandler {
	ns := os.Getenv("POD_NAMESPACE")
	if ns == "" {
		ns = "kubeadp-system"
	}
	return &A2ACredentialsHandler{
		clientset:         clientset,
		kubeClient:        kubeClient,
		operatorNamespace: ns,
		secretName:        a2a.DefaultSigningSecretName,
		nowFunc:           time.Now,
	}
}

// MintCredentialRequest is the request body for POST /api/v1/namespaces/{namespace}/a2a/credentials.
// It intentionally contains NO principal/subject field; the principal is derived solely from TokenReview.
type MintCredentialRequest struct {
	Audience   string `json:"audience,omitempty"`
	TTLSeconds int64  `json:"ttlSeconds,omitempty"`
}

// MintCredentialResponse is the response body for a minted A2A credential.
type MintCredentialResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expiresAt"`
	Audience  string `json:"audience"`
	Subject   string `json:"subject"`
}

func (h *A2ACredentialsHandler) loadKeyset(r *http.Request) (*a2a.Keyset, error) {
	sec, err := h.clientset.CoreV1().Secrets(h.operatorNamespace).Get(r.Context(), h.secretName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return a2a.ParseKeyset(sec.Data[a2a.DefaultSigningSecretKey])
}

// GetJWKS handles GET /api/v1/a2a/jwks.json.
func (h *A2ACredentialsHandler) GetJWKS(w http.ResponseWriter, r *http.Request) {
	ks, err := h.loadKeyset(r)
	if err != nil {
		slog.Error("failed to load a2a signing keyset for jwks", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=60")
	_ = json.NewEncoder(w).Encode(ks.JWKS())
}

// MintCredential handles POST /api/v1/namespaces/{namespace}/a2a/credentials.
func (h *A2ACredentialsHandler) MintCredential(w http.ResponseWriter, r *http.Request) {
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

	var req MintCredentialRequest
	if r.Body != nil {
		dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil && err != io.EOF {
			writeJSONError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	audience := req.Audience
	if audience == "" {
		audience = a2a.DefaultMeshAudience
	}
	if !a2a.IsAllowedAudience(audience) {
		writeJSONError(w, http.StatusBadRequest, "invalid audience")
		return
	}

	ttl := a2a.DefaultCredentialTTL
	if req.TTLSeconds < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid ttlSeconds")
		return
	}
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
		if ttl < a2a.MinCredentialTTL {
			ttl = a2a.MinCredentialTTL
		}
		if ttl > a2a.MaxCredentialTTL {
			ttl = a2a.MaxCredentialTTL
		}
	}

	tr := &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     token,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}
	res, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), tr, metav1.CreateOptions{})
	if err != nil {
		slog.Error("tokenreview failed", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !res.Status.Authenticated {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if !slices.Contains(res.Status.Audiences, a2a.DefaultMeshAudience) {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return
	}

	saNS, saName, ok := parseServiceAccountUsername(res.Status.User.Username)
	if !ok || saNS != namespace {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return
	}

	belongs, err := h.serviceAccountBelongsToAgent(r, namespace, saName)
	if err != nil {
		slog.Error("failed to verify serviceaccount agent ownership", "namespace", namespace, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if !belongs {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return
	}

	ks, err := h.loadKeyset(r)
	if err != nil {
		slog.Error("failed to load a2a signing keyset", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	now := time.Now()
	if h.nowFunc != nil {
		now = h.nowFunc()
	}
	signed, exp, err := ks.SignCredential(res.Status.User.Username, saNS, saName, audience, ttl, now)
	if err != nil {
		slog.Error("failed to sign a2a credential", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(MintCredentialResponse{
		Token:     signed,
		ExpiresAt: exp.UTC().Format(time.RFC3339),
		Audience:  audience,
		Subject:   res.Status.User.Username,
	})
}

func (h *A2ACredentialsHandler) serviceAccountBelongsToAgent(r *http.Request, namespace, saName string) (bool, error) {
	var agents kubeadpv1alpha1.AgentList
	if err := h.kubeClient.List(r.Context(), &agents, client.InNamespace(namespace)); err != nil {
		return false, err
	}
	for _, agent := range agents.Items {
		if agent.Spec.ServiceAccountName == saName || (agent.Spec.ServiceAccountName == "" && agent.Name == saName) {
			return true, nil
		}
	}

	var sessions kubeadpv1alpha1.AgentSessionList
	if err := h.kubeClient.List(r.Context(), &sessions, client.InNamespace(namespace)); err != nil {
		return false, err
	}
	for _, sess := range sessions.Items {
		if "kubeadp-session-"+sess.Name == saName {
			return true, nil
		}
	}

	var jobs kubeadpv1alpha1.JobList
	if err := h.kubeClient.List(r.Context(), &jobs, client.InNamespace(namespace)); err != nil {
		return false, err
	}
	for _, job := range jobs.Items {
		if "kubeadp-job-"+job.Name == saName || job.Name == saName {
			return true, nil
		}
	}

	return false, nil
}

func extractBearerToken(authHeader string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(authHeader, prefix))
}

func parseServiceAccountUsername(username string) (string, string, bool) {
	const prefix = "system:serviceaccount:"
	if !strings.HasPrefix(username, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(username, prefix)
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
