// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// sessionTerminalFrameLimit bounds the size of a single WebSocket frame in
// both directions of the session terminal bridge.
const sessionTerminalFrameLimit = 64 << 10 // 64 KiB

// resolveSessionTerminalWorker resolves the orchestrator behind a session:
// its typed client (for daemon HTTP calls), the Agent CR (so callers can
// check role and readiness), and the agent bearer token used to dial the
// daemon directly.
func (h *AgentSessionHandler) resolveSessionTerminalWorker(ctx context.Context, k8sClient client.Client, namespace, name string) (*kubeadp.Client, *kubeadpv1alpha1.Agent, string, error) {
	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, clientKey(namespace, name), &session); err != nil {
		return nil, nil, "", err
	}
	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, clientKey(namespace, session.Spec.AgentRef.Name), &agent); err != nil {
		return nil, nil, "", err
	}
	if agent.Status.URL == "" {
		return nil, nil, "", fmt.Errorf("agent %q has no server URL in status", agent.Name)
	}
	if err := validateServerURL(agent.Status.URL, h.clusterDomain); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q has invalid server URL: %w", agent.Name, err)
	}
	var token string
	var secret corev1.Secret
	// The worker token is read with the server's own identity (the caller was authorized for this route).
	if err := h.defaultClient.Get(ctx, clientKey(namespace, controller.KubeadpSecretNameFor(&agent)), &secret); err == nil {
		if tok, ok := secret.Data[controller.KubeadpAPITokenKey]; ok {
			token = strings.TrimSpace(string(tok))
		}
	}
	workerClient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		return nil, nil, "", fmt.Errorf("agent %q: %w", agent.Name, err)
	}
	return workerClient, &agent, token, nil
}

// requireSessionTerminalAccess checks whether the current user may take
// write control (mode=rw) of a session terminal. Read-only attachment is
// authorized by the route authz table (get on the terminal subresource);
// read-write additionally needs update on the terminal subresource.
//
// The handlers package cannot import the server package (import cycle), so
// this mirrors server.CheckSubjectAccessReview for this single check.
func requireSessionTerminalAccess(w http.ResponseWriter, r *http.Request, clientset kubernetes.Interface, namespace string) bool {
	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo == nil {
		// Auth disabled or anonymous allowed.
		return true
	}
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace:   namespace,
				Verb:        "update",
				Group:       "kubeadp.io",
				Resource:    "agentsessions",
				Subresource: "terminal",
			},
		},
	}
	res, err := clientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Authorization check failed", err.Error())
		return false
	}
	if !res.Status.Allowed {
		writeError(w, http.StatusForbidden, "Forbidden",
			fmt.Sprintf("missing permission update on agentsessions/terminal (kubeadp.io) in namespace %s", namespace))
		return false
	}
	return true
}

// ServeSessionTerminal upgrades the request to a WebSocket and bridges it to
// the orchestrator daemon's session attach endpoint, forwarding terminal
// frames in both directions unchanged (binary = terminal I/O, text = control
// and state messages).
//
// mode=ro (default) is authorized by the route authz table (get on the
// terminal subresource). mode=rw additionally requires update on the
// terminal subresource, checked with a SubjectAccessReview here.
//
// Pre-upgrade daemon errors (404/409/429/503) are passed through to the
// caller with their status and JSON body. Idle handling, attachment limits,
// and writer exclusivity are enforced by the daemon.
func (h *AgentSessionHandler) ServeSessionTerminal(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "ro"
	}
	if mode != "ro" && mode != "rw" {
		writeError(w, http.StatusBadRequest, "Invalid mode", "mode must be ro or rw")
		return
	}

	if mode == "rw" {
		// Always run SubjectAccessReview with the server's own clientset, never the
		// caller's impersonated clientset (non-admin users cannot create SARs).
		if !requireSessionTerminalAccess(w, r, h.defaultClientset, namespace) {
			return
		}
	}

	_, agent, token, err := h.resolveSessionTerminalWorker(ctx, k8sClient, namespace, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentSession not found", "")
			return
		}
		writeError(w, http.StatusBadGateway, "Failed to resolve orchestrator", err.Error())
		return
	}
	if !controller.IsOrchestrator(agent) {
		writeError(w, http.StatusConflict, "Not attachable",
			fmt.Sprintf("agent %q is not an orchestrator; session terminals are only available on orchestrator agents", agent.Name))
		return
	}
	if !agent.Status.Ready {
		writeError(w, http.StatusServiceUnavailable, "Not ready",
			fmt.Sprintf("orchestrator %q is not ready yet", agent.Name))
		return
	}

	wsURL := strings.TrimRight(strings.Replace(agent.Status.URL, "http://", "ws://", 1), "/") +
		"/api/v1/sessions/" + url.PathEscape(name) + "/attach?mode=" + mode
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	if userInfo := authmiddleware.GetUserInfo(ctx); userInfo != nil && userInfo.Username != "" {
		hdr.Set("X-Kubeadp-Caller", userInfo.Username)
	}

	daemonConn, resp, err := websocket.DefaultDialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			_ = resp.Body.Close()
			daemonErrorPassthrough(w, resp.StatusCode, body)
			return
		}
		writeError(w, http.StatusBadGateway, "Failed to connect to orchestrator", err.Error())
		return
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	defer func() { _ = daemonConn.Close() }()

	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()

	ws.SetReadLimit(sessionTerminalFrameLimit)
	daemonConn.SetReadLimit(sessionTerminalFrameLimit)

	var (
		wg      sync.WaitGroup
		writeMu sync.Mutex
	)

	// forwardPump relays frames from src to dst. When src ends, it mirrors a
	// clean close frame onto dst (propagating the peer's close code) or a
	// TCP close, then tears down dst so the other pump terminates (no
	// goroutine leaks).
	forwardPump := func(src, dst *websocket.Conn) {
		defer wg.Done()
		msgType, data, err := src.ReadMessage()
		for err == nil {
			if werr := dst.WriteMessage(msgType, data); werr != nil {
				_ = src.Close()
				return
			}
			msgType, data, err = src.ReadMessage()
		}
		var cErr *websocket.CloseError
		if ok := errors.As(err, &cErr); ok {
			if cErr.Code != websocket.CloseNormalClosure &&
				cErr.Code != websocket.CloseInternalServerErr {
				cErr.Code = websocket.CloseInternalServerErr
			}
			writeMu.Lock()
			_ = dst.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(cErr.Code, cErr.Text),
				time.Now().Add(2*time.Second))
			writeMu.Unlock()
		}
		_ = dst.Close()
	}

	// Browser -> daemon: forward frames unchanged (input and resize).
	wg.Add(1)
	go forwardPump(ws, daemonConn)

	// Daemon -> browser: forward frames unchanged (replay, live output,
	// state and error messages all pass through).
	wg.Add(1)
	go forwardPump(daemonConn, ws)

	wg.Wait()
}

// daemonErrorPassthrough forwards a pre-upgrade daemon error to the
// dashboard caller: JSON bodies keep their status and shape, anything else
// becomes a standard error response.
func daemonErrorPassthrough(w http.ResponseWriter, status int, body []byte) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(trimmed)
		return
	}
	msg := string(trimmed)
	if msg == "" {
		msg = http.StatusText(status)
	}
	writeError(w, status, "OrchestratorError", msg)
}
