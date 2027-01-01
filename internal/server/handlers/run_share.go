// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"

	"github.com/cjblackout/kubeadp/internal/logging"
)

var shareLog = ctrl.Log.WithName("share")

// shareValidationInterval is how often active share sessions re-check whether the
// share link is still enabled, not expired, and the session is running.
const shareValidationInterval = 15 * time.Second

// shareUpgrader allows cross-origin WebSocket connections since the token itself is the credential.
var shareUpgrader = websocket.Upgrader{
	CheckOrigin: func(_ *http.Request) bool { return true },
}

var (
	errShareInvalid = errors.New("invalid or expired share link")
	errShareDeleted = errors.New("session has been deleted")
	errSharePaused  = errors.New("session is paused")
	errShareWaiting = errors.New("the agent is not running")
	errShareAddress = errors.New("address not allowed")
)

// ShareHandler handles public share link routes (/s/{token}/...).
// These routes are outside the auth middleware and use token-based access.
type ShareHandler struct {
	k8sClient  client.Client
	clientset  kubernetes.Interface
	restConfig *rest.Config
}

// NewShareHandler creates a new ShareHandler.
func NewShareHandler(k8sClient client.Client, clientset kubernetes.Interface, restConfig *rest.Config) *ShareHandler {
	return &ShareHandler{
		k8sClient:  k8sClient,
		clientset:  clientset,
		restConfig: restConfig,
	}
}

// shareContext holds the resolved AgentSession, orchestrator Agent, and read-only setting.
type shareContext struct {
	session  *kubeadpv1alpha1.AgentSession
	agent    *kubeadpv1alpha1.Agent
	readOnly bool
}

// resolveShareToken validates a share token and returns the associated AgentSession
// and its orchestrator Agent. The address of the caller is checked before anything
// about the state of the session is answered.
func (h *ShareHandler) resolveShareToken(ctx context.Context, r *http.Request, token string) (*shareContext, error) {
	if token == "" {
		return nil, errShareInvalid
	}
	var secretList corev1.SecretList
	if err := h.k8sClient.List(ctx, &secretList,
		client.MatchingLabels{controller.LabelShareToken: "true"},
	); err != nil {
		return nil, fmt.Errorf("failed to list share secrets: %w", err)
	}

	for i := range secretList.Items {
		secret := &secretList.Items[i]
		storedToken, ok := secret.Data[controller.ShareTokenKey]
		if !ok {
			continue
		}
		if subtle.ConstantTimeCompare(storedToken, []byte(token)) != 1 {
			continue
		}

		// Only session share Secrets are valid. Legacy Agent share Secrets have
		// no session annotations.
		sessionName := secret.Annotations[controller.AnnotationShareSessionName]
		sessionNamespace := secret.Annotations[controller.AnnotationShareSessionNamespace]
		if sessionName == "" || sessionNamespace == "" {
			return nil, fmt.Errorf("%w: share link belongs to an older agent-level format", errShareInvalid)
		}

		var session kubeadpv1alpha1.AgentSession
		if err := h.k8sClient.Get(ctx, client.ObjectKey{Namespace: sessionNamespace, Name: sessionName}, &session); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("%w: session %s/%s no longer exists", errShareDeleted, sessionNamespace, sessionName)
			}
			return nil, fmt.Errorf("failed to get session %s/%s: %w", sessionNamespace, sessionName, err)
		}

		if session.Spec.Share == nil || !session.Spec.Share.Enabled {
			return nil, fmt.Errorf("share link is disabled for session %q", sessionName)
		}

		if session.Spec.Share.ExpiresAt != nil && time.Now().After(session.Spec.Share.ExpiresAt.Time) {
			return nil, fmt.Errorf("share link for session %q has expired", sessionName)
		}

		if err := validateShareIP(r, session.Spec.Share.AllowedIPs); err != nil {
			return nil, fmt.Errorf("%w: %w", errShareAddress, err)
		}

		if session.Spec.Suspended || session.Status.Paused || session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseStopped {
			return nil, fmt.Errorf("%w: session %q is paused", errSharePaused, sessionName)
		}

		var agent kubeadpv1alpha1.Agent
		if err := h.k8sClient.Get(ctx, client.ObjectKey{Namespace: sessionNamespace, Name: session.Spec.AgentRef.Name}, &agent); err != nil {
			return nil, fmt.Errorf("orchestrator agent %s/%s not found: %w", sessionNamespace, session.Spec.AgentRef.Name, err)
		}

		if !agent.Status.Ready {
			return nil, fmt.Errorf("%w: agent %q is not ready", errShareWaiting, agent.Name)
		}
		if agent.Status.Suspended {
			return nil, fmt.Errorf("%w: agent %q is suspended", errShareWaiting, agent.Name)
		}

		return &shareContext{
			session:  &session,
			agent:    &agent,
			readOnly: session.Spec.Share.IsReadOnly(),
		}, nil
	}

	return nil, errShareInvalid
}

func shareErrorStatusAndMessage(err error) (int, string) {
	switch {
	case errors.Is(err, errShareAddress):
		return http.StatusForbidden, "This address is not allowed to open the share link."
	case errors.Is(err, errShareDeleted):
		return http.StatusGone, "This session has been deleted."
	case errors.Is(err, errSharePaused):
		return http.StatusConflict, "This session is currently paused."
	case errors.Is(err, errShareWaiting):
		return http.StatusServiceUnavailable, "The agent of this session is not running. Try again later."
	default:
		return http.StatusNotFound, "Invalid or expired share link."
	}
}

// validateShareIP checks if the client IP is allowed by the session's share IP allowlist.
func validateShareIP(r *http.Request, allowedIPs []string) error {
	if len(allowedIPs) == 0 {
		return nil
	}

	clientIP := getClientIP(r)
	if clientIP == "" {
		return fmt.Errorf("cannot determine client IP")
	}

	ip := net.ParseIP(clientIP)
	if ip == nil {
		return fmt.Errorf("invalid client IP: %s", clientIP)
	}

	for _, cidr := range allowedIPs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			if allowed := net.ParseIP(cidr); allowed != nil && allowed.Equal(ip) {
				return nil
			}
			continue
		}
		if network.Contains(ip) {
			return nil
		}
	}

	return fmt.Errorf("client IP %s is not in the allowed IP list", clientIP)
}

// getClientIP extracts the client IP from r.RemoteAddr (normalized by chi RealIP middleware).
func getClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ServeShareInfo returns session information for a share token.
// GET /s/{token}/info
func (h *ShareHandler) ServeShareInfo(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	sc, err := h.resolveShareToken(r.Context(), r, token)
	if err != nil {
		shareLog.Info("share info: denied", "error", err)
		status, msg := shareErrorStatusAndMessage(err)
		writeError(w, status, http.StatusText(status), msg)
		return
	}

	resp := types.ShareInfoResponse{
		SessionName: sc.session.Name,
		AgentName:   sc.agent.Name,
		Namespace:   sc.session.Namespace,
		ReadOnly:    sc.readOnly,
	}
	if sc.session.Spec.Share.ExpiresAt != nil {
		t := sc.session.Spec.Share.ExpiresAt.Time.UTC().Format("2006-01-02T15:04:05Z")
		resp.ExpiresAt = &t
	}
	writeJSON(w, http.StatusOK, resp)
}

// isAllowedReadOnlyControlFrame reports whether a client text frame is allowed on a
// read-only share link. Only resize notifications are passed through; all other frames
// (including any input payload) are dropped.
func isAllowedReadOnlyControlFrame(msgType int, data []byte) bool {
	if msgType != websocket.TextMessage {
		return false
	}
	var msg struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return false
	}
	return msg.Type == "resize"
}

// shareRevalidate checks whether an active share connection is still allowed with the
// privileges it was opened with. It rejects connections if the token no longer resolves,
// the client IP is no longer allowed, or a writable link was narrowed to read-only.
func (h *ShareHandler) shareRevalidate(ctx context.Context, r *http.Request, token string, openedReadOnly bool) (bool, string) {
	sc, err := h.resolveShareToken(ctx, r, token)
	if err != nil {
		_, msg := shareErrorStatusAndMessage(err)
		return false, msg
	}
	if !openedReadOnly && sc.readOnly {
		return false, "Share link was changed to read-only."
	}
	return true, ""
}

// ServeShareTerminal bridges a public share WebSocket directly to the shared
// AgentSession's attach endpoint on its orchestrator daemon.
// GET /s/{token}/terminal
func (h *ShareHandler) ServeShareTerminal(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	sc, err := h.resolveShareToken(r.Context(), r, token)
	if err != nil {
		shareLog.Info("share terminal: denied", "error", err)
		status, msg := shareErrorStatusAndMessage(err)
		http.Error(w, msg, status)
		return
	}

	if sc.agent.Status.URL == "" {
		http.Error(w, "Orchestrator server URL not available", http.StatusServiceUnavailable)
		return
	}

	mode := "ro"
	if !sc.readOnly {
		mode = "rw"
	}

	var secret corev1.Secret
	if err := h.k8sClient.Get(r.Context(), client.ObjectKey{
		Namespace: sc.agent.Namespace,
		Name:      controller.KubeadpSecretNameFor(sc.agent),
	}, &secret); err != nil {
		logging.RequestFail(r, logging.LevelError, "read the agent token of the share link:"+sc.session.Namespace+"/"+sc.session.Name,
			"read the agent API token secret", err, logging.Object("AgentSession", sc.session.Namespace, sc.session.Name), logging.Action("gave-up"))
		http.Error(w, "Orchestrator credentials unavailable", http.StatusServiceUnavailable)
		return
	}
	agentToken := strings.TrimSpace(string(secret.Data[controller.KubeadpAPITokenKey]))
	if agentToken == "" {
		shareLog.Info("share terminal: agent API token secret is empty", "agent", sc.agent.Name)
		http.Error(w, "Orchestrator credentials unavailable", http.StatusServiceUnavailable)
		return
	}

	wsURL := strings.TrimRight(strings.Replace(sc.agent.Status.URL, "http://", "ws://", 1), "/") +
		"/api/v1/sessions/" + url.PathEscape(sc.session.Name) + "/attach?mode=" + mode
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+agentToken)
	hdr.Set("X-Kubeadp-Caller", "share:"+sc.session.Name)

	daemonConn, resp, err := dialDaemon(r.Context(), wsURL, hdr)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			daemonErrorPassthrough(w, resp.StatusCode, body)
			return
		}
		http.Error(w, "Failed to connect to orchestrator", http.StatusBadGateway)
		return
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer func() { _ = daemonConn.Close() }()

	ws, err := shareUpgrader.Upgrade(w, r, nil)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "upgrade the shared terminal to a websocket:"+sc.session.Namespace+"/"+sc.session.Name,
			"upgrade the shared terminal to a websocket", err, logging.Object("AgentSession", sc.session.Namespace, sc.session.Name), logging.Action("gave-up"))
		return
	}
	defer func() { _ = ws.Close() }()

	ws.SetReadLimit(sessionTerminalFrameLimit)
	daemonConn.SetReadLimit(sessionTerminalFrameLimit)

	shareLog.Info("share terminal session starting",
		"session", sc.session.Name, "agent", sc.agent.Name, "namespace", sc.session.Namespace,
		"mode", mode, "clientIP", getClientIP(r))

	sessionCtx, sessionCancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer sessionCancel()

	var (
		wsMu      sync.Mutex
		closeOnce sync.Once
		done      = make(chan struct{})
	)
	shutdown := func() {
		closeOnce.Do(func() {
			sessionCancel()
			close(done)
			_ = ws.Close()
			_ = daemonConn.Close()
		})
	}

	// Re-validate share status periodically so revoking, pausing, expiring, or
	// deleting the session disconnects active share viewers promptly.
	go func() {
		ticker := time.NewTicker(shareValidationInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-ticker.C:
				if ok, msg := h.shareRevalidate(sessionCtx, r, token, sc.readOnly); !ok {
					wsMu.Lock()
					_ = ws.WriteMessage(websocket.CloseMessage,
						websocket.FormatCloseMessage(websocket.ClosePolicyViolation, msg))
					wsMu.Unlock()
					shutdown()
					return
				}
			}
		}
	}()

	// Shared pump bridge, with read-only enforcement on the client->daemon leg.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); forwardPump(daemonConn, ws, nil) }()
	go func() {
		defer wg.Done()
		var filter func(int, []byte) bool
		if sc.readOnly {
			filter = isAllowedReadOnlyControlFrame
		}
		forwardPump(ws, daemonConn, filter)
		shutdown()
	}()
	wg.Wait()
}

// GetShare returns the share token and configuration for an AgentSession.
// GET /namespaces/{namespace}/agentsessions/{name}/share
func (h *AgentSessionHandler) GetShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		writeK8sError(w, "Failed to get AgentSession", err)
		return
	}

	resp := types.ShareTokenResponse{
		Enabled:  session.Spec.Share != nil && session.Spec.Share.Enabled,
		ReadOnly: session.Spec.Share.IsReadOnly(),
	}

	if session.Spec.Share != nil {
		resp.AllowedIPs = session.Spec.Share.AllowedIPs
		if session.Spec.Share.ExpiresAt != nil {
			t := session.Spec.Share.ExpiresAt.Time
			resp.ExpiresAt = &t
		}
	}

	if resp.Enabled && session.Status.Share != nil {
		resp.Active = session.Status.Share.Active
	}

	if session.Status.Share != nil && session.Status.Share.SecretName != "" {
		var secret corev1.Secret
		if err := h.defaultClient.Get(ctx, client.ObjectKey{
			Namespace: namespace,
			Name:      session.Status.Share.SecretName,
		}, &secret); err == nil {
			if token, ok := secret.Data[controller.ShareTokenKey]; ok {
				resp.Token = string(token)
				resp.Path = fmt.Sprintf("/s/%s", string(token))
			}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// UpdateShare enables or updates the share configuration for an AgentSession.
// POST /namespaces/{namespace}/agentsessions/{name}/share
func (h *AgentSessionHandler) UpdateShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via agentsessions/share subresource by authzMiddleware.
	k8sClient := h.defaultClient

	var req types.UpdateShareRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentSession not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get AgentSession", err)
		return
	}

	for _, entry := range req.AllowedIPs {
		if _, _, err := net.ParseCIDR(entry); err != nil && net.ParseIP(entry) == nil {
			writeError(w, http.StatusBadRequest, "Invalid allowedIPs entry", fmt.Sprintf("%q is not a valid IP address or CIDR", entry))
			return
		}
	}

	readOnly := true
	if req.ReadOnly != nil {
		readOnly = *req.ReadOnly
	}
	shareConfig := &kubeadpv1alpha1.ShareConfig{
		Enabled:    req.Enabled,
		AllowedIPs: req.AllowedIPs,
		ReadOnly:   &readOnly,
	}

	// Without allowedIPs an enabled link keeps its list, so that another change
	// does not open it to every address; an empty list removes it.
	if req.AllowedIPs == nil && session.Spec.Share != nil && session.Spec.Share.Enabled {
		shareConfig.AllowedIPs = session.Spec.Share.AllowedIPs
	}

	// Without expiresIn an enabled link keeps its expiry, so that changing another
	// setting does not move it; "0" removes the expiry.
	switch req.ExpiresIn {
	case "":
		if session.Spec.Share != nil && session.Spec.Share.Enabled {
			shareConfig.ExpiresAt = session.Spec.Share.ExpiresAt
		}
	case "0":
	default:
		d, err := time.ParseDuration(req.ExpiresIn)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid expiresIn format", "expected a positive Go duration (e.g. 1h, 24h), or 0 for no expiry")
			return
		}
		expiresAt := metav1.NewTime(time.Now().Add(d))
		shareConfig.ExpiresAt = &expiresAt
	}

	if err := updateField(ctx, k8sClient, &session, func() { session.Spec.Share = shareConfig }); err != nil {
		writeK8sError(w, "Failed to update AgentSession share config", err)
		return
	}

	writeJSON(w, http.StatusOK, agentSessionToResponse(&session))
}

// DeleteShare disables the share link for an AgentSession.
// DELETE /namespaces/{namespace}/agentsessions/{name}/share
func (h *AgentSessionHandler) DeleteShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via agentsessions/share subresource by authzMiddleware.
	k8sClient := h.defaultClient

	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentSession not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get AgentSession", err)
		return
	}

	if err := updateField(ctx, k8sClient, &session, func() { session.Spec.Share = nil }); err != nil {
		writeK8sError(w, "Failed to disable share", err)
		return
	}

	writeJSON(w, http.StatusOK, agentSessionToResponse(&session))
}
