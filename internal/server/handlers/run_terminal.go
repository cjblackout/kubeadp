// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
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
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"

	"github.com/cjblackout/kubeadp/internal/logging"
)

// sessionTerminalFrameLimit bounds the size of a single WebSocket frame in
// both directions of a terminal bridge.
const sessionTerminalFrameLimit = 64 << 10 // 64 KiB

// terminalIdleTimeout is the duration after which an idle exec terminal session is closed.
const terminalIdleTimeout = 30 * time.Minute

// maxExecRetries is the number of times to retry a failed exec session (transient
// failures like exit code 137 immediately after agent resume).
const maxExecRetries = 3

// execRetryDelay is the delay between exec retry attempts.
const execRetryDelay = 2 * time.Second

var termLog = ctrl.Log.WithName("terminal")

// checkSameOrigin returns true if the Origin header matches the Host header (same-origin).
// Non-browser clients (no Origin header) are allowed.
func checkSameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host == r.Host
}

var upgrader = websocket.Upgrader{
	CheckOrigin: checkSameOrigin,
}

// resizeMessage is a terminal resize control message from the browser.
type resizeMessage struct {
	Type string `json:"type"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// terminalSizeQueue implements remotecommand.TerminalSizeQueue.
type terminalSizeQueue struct {
	ch chan *remotecommand.TerminalSize
}

func (q *terminalSizeQueue) Next() *remotecommand.TerminalSize {
	size, ok := <-q.ch
	if !ok {
		return nil
	}
	return size
}

// dialDaemon connects the WebSocket to the orchestrator's session attach endpoint.
func dialDaemon(ctx context.Context, wsURL string, hdr http.Header) (*websocket.Conn, *http.Response, error) {
	return websocket.DefaultDialer.DialContext(ctx, wsURL, hdr)
}

// forwardPump relays frames from src to dst, optionally filtering frames from
// src (used to enforce read-only on share links; nil filter passes all). When
// src ends, it mirrors a clean close frame onto dst (propagating the peer's
// close code) or a TCP close, then tears down dst so the other pump terminates
// (no goroutine leaks). This is the single shared bridge for the session and
// share terminals.
func forwardPump(src, dst *websocket.Conn, filter func(msgType int, data []byte) bool) {
	msgType, data, err := src.ReadMessage()
	for err == nil {
		if filter != nil && !filter(msgType, data) {
			msgType, data, err = src.ReadMessage()
			continue
		}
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
		_ = dst.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(cErr.Code, cErr.Text),
			time.Now().Add(2*time.Second))
	}
	_ = dst.Close()
}

// daemonErrorPassthrough forwards a pre-upgrade daemon error to the caller:
// JSON bodies keep their status and shape, anything else becomes a standard error.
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

// isTransientExecError returns true if the exec error is transient and worth retrying.
// Exit code 137 (SIGKILL) typically occurs when the server process is not yet fully
// initialized after agent resume from standby.
func isTransientExecError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "exit code 137")
}

// wsStdoutWriter writes exec stdout to a WebSocket connection with mutex protection.
type wsStdoutWriter struct {
	ws *websocket.Conn
	mu *sync.Mutex
}

func (w *wsStdoutWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.ws.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// AgentTerminalHandler handles WebSocket exec terminals to agent server pods.
type AgentTerminalHandler struct {
	defaultClient    client.Client
	defaultClientset kubernetes.Interface
	restConfig       *rest.Config
}

// NewAgentTerminalHandler creates a new AgentTerminalHandler.
func NewAgentTerminalHandler(c client.Client, clientset kubernetes.Interface, restConfig *rest.Config) *AgentTerminalHandler {
	return &AgentTerminalHandler{
		defaultClient:    c,
		defaultClientset: clientset,
		restConfig:       restConfig,
	}
}

// ServeTerminal upgrades the HTTP connection to WebSocket and bridges it to a pod exec
// session running an interactive shell in the agent's server pod, with automatic retry
// for transient exec failures (e.g., exit code 137) after agent resume.
func (h *AgentTerminalHandler) ServeTerminal(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	agentName := chi.URLParam(r, "name")

	k8sClient := clientFromContext(r.Context(), h.defaultClient)

	ref, err := controller.ResolveAgentServerPod(r.Context(), k8sClient, namespace, agentName)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "resolve the server pod of the agent:"+namespace+"/"+agentName,
			"resolve the agent server pod", err, logging.Object("Agent", namespace, agentName), logging.Action("gave-up"))
		writeError(w, http.StatusBadRequest, "Cannot resolve agent server pod", err.Error())
		return
	}
	podName := ref.Pod
	containerName := ref.Container

	// Build impersonated rest.Config for exec RBAC enforcement.
	execConfig := rest.CopyConfig(h.restConfig)
	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo != nil {
		execConfig.Impersonate = rest.ImpersonationConfig{
			UserName: userInfo.Username,
			UID:      userInfo.UID,
			Groups:   userInfo.Groups,
		}
		termLog.Info("terminal session starting", "user", userInfo.Username, "agent", agentName, "namespace", namespace, "pod", podName)
	}

	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "upgrade the terminal to a websocket:"+namespace+"/"+agentName,
			"upgrade the terminal to a websocket", err, logging.Object("Agent", namespace, agentName), logging.Action("gave-up"))
		return
	}
	ws.SetReadLimit(sessionTerminalFrameLimit)
	defer func() { _ = ws.Close() }()

	var wsMu sync.Mutex

	// Detach from chi's 60s timeout; use a separate cancellable context so the exec
	// stream and heartbeat stop when the WebSocket disconnects.
	sessionCtx, sessionCancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer sessionCancel()

	// Connection heartbeat to prevent standby auto-suspend while terminal is active.
	go controller.RunConnectionHeartbeat(sessionCtx, h.defaultClient, namespace, agentName, func(err error) {
		logging.Fail(termLog, logging.LevelWarn, "record the terminal heartbeat:"+namespace+"/"+agentName,
			"record the terminal heartbeat", err, logging.Object("Agent", namespace, agentName), logging.Action("retry"),
			logging.Hint("the connection heartbeat keeps an active terminal from auto-suspending; the next beat retries"))
	})

	execClientset, err := kubernetes.NewForConfig(execConfig)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "build the terminal client:"+namespace+"/"+agentName,
			"create the impersonated clientset", err, logging.Object("Agent", namespace, agentName), logging.Action("gave-up"))
		wsMu.Lock()
		_ = ws.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "auth failed"))
		wsMu.Unlock()
		return
	}

	// Single WebSocket reader goroutine that persists across exec retry attempts.
	inputCh := make(chan []byte, 16)
	resizeCh := make(chan *remotecommand.TerminalSize, 1)

	go func() {
		defer sessionCancel()
		defer close(inputCh)
		defer close(resizeCh)
		_ = ws.SetReadDeadline(time.Now().Add(terminalIdleTimeout))
		for {
			msgType, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			_ = ws.SetReadDeadline(time.Now().Add(terminalIdleTimeout))

			if msgType == websocket.TextMessage {
				var msg resizeMessage
				if err := json.Unmarshal(data, &msg); err != nil {
					continue
				}
				if msg.Type == "resize" && msg.Cols > 0 && msg.Rows > 0 {
					select {
					case resizeCh <- &remotecommand.TerminalSize{
						Width:  msg.Cols,
						Height: msg.Rows,
					}:
					default:
					}
				}
			} else {
				select {
				case inputCh <- append([]byte(nil), data...):
				case <-sessionCtx.Done():
					return
				}
			}
		}
	}()

	wsWriter := &wsStdoutWriter{ws: ws, mu: &wsMu}

	// Retry loop for transient exec failures (e.g., exit code 137 after agent resume).
	var lastErr error
	for attempt := 1; attempt <= maxExecRetries; attempt++ {
		if sessionCtx.Err() != nil {
			break
		}

		execReq := execClientset.CoreV1().RESTClient().Post().
			Resource("pods").
			Name(podName).
			Namespace(namespace).
			SubResource("exec").
			VersionedParams(&corev1.PodExecOptions{
				Container: containerName,
				Command:   []string{"/bin/bash"},
				Stdin:     true,
				Stdout:    true,
				TTY:       true,
			}, scheme.ParameterCodec)

		executor, err := remotecommand.NewSPDYExecutor(execConfig, "POST", execReq.URL())
		if err != nil {
			logging.RequestFail(r, logging.LevelError, "exec into the agent server pod:"+namespace+"/"+agentName,
				"create the SPDY executor", err, logging.Object("Agent", namespace, agentName), logging.Action("gave-up"))
			lastErr = err
			break
		}

		pr, pw := io.Pipe()
		sizeQueue := &terminalSizeQueue{ch: make(chan *remotecommand.TerminalSize, 1)}
		attemptCtx, attemptCancel := context.WithCancel(sessionCtx)

		var pumpWg sync.WaitGroup
		pumpWg.Add(1)
		go func() {
			defer pumpWg.Done()
			defer func() { _ = pw.Close() }()
			defer close(sizeQueue.ch)
			for {
				select {
				case data, ok := <-inputCh:
					if !ok {
						return
					}
					if _, err := pw.Write(data); err != nil {
						return
					}
				case size, ok := <-resizeCh:
					if !ok {
						return
					}
					select {
					case sizeQueue.ch <- size:
					default:
					}
				case <-attemptCtx.Done():
					return
				}
			}
		}()

		lastErr = executor.StreamWithContext(attemptCtx, remotecommand.StreamOptions{
			Stdin:             pr,
			Stdout:            wsWriter,
			Tty:               true,
			TerminalSizeQueue: sizeQueue,
		})

		attemptCancel()
		_ = pr.Close()
		pumpWg.Wait()

		if lastErr == nil || !isTransientExecError(lastErr) || attempt == maxExecRetries {
			break
		}

		termLog.Info("transient exec failure, retrying",
			"attempt", attempt, "error", lastErr, "agent", agentName)
		wsMu.Lock()
		retryMsg := fmt.Sprintf("\r\n\x1b[33mConnection interrupted, retrying (%d/%d)...\x1b[0m\r\n",
			attempt, maxExecRetries)
		_ = ws.WriteMessage(websocket.BinaryMessage, []byte(retryMsg))
		wsMu.Unlock()

		select {
		case <-time.After(execRetryDelay):
		case <-sessionCtx.Done():
		}
	}

	if lastErr != nil {
		termLog.Info("exec session ended", "error", lastErr, "agent", agentName)
		errMsg := fmt.Sprintf("\r\n\x1b[31mError: %s\x1b[0m\r\n", lastErr.Error())
		wsMu.Lock()
		_ = ws.WriteMessage(websocket.BinaryMessage, []byte(errMsg))
		_ = ws.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "exec failed"))
		wsMu.Unlock()
	} else {
		wsMu.Lock()
		_ = ws.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		wsMu.Unlock()
	}
}

// resolveSessionTerminalWorker resolves the orchestrator behind a session: its typed
// client (for daemon HTTP calls), the Agent CR (so callers can check role and readiness),
// and the agent bearer token used to dial the daemon directly.
func (h *AgentSessionHandler) resolveSessionTerminalWorker(ctx context.Context, k8sClient client.Client, namespace, name string) (*kubeadp.Client, *kubeadpv1alpha1.Agent, string, error) {
	workerClient, _, agent, token, err := resolveSessionWorker(ctx, k8sClient, h.defaultClient, h.clusterDomain, namespace, name)
	if err != nil {
		return nil, nil, "", err
	}
	return workerClient, agent, token, nil
}

// resolveSessionWorker looks up a session, resolves its orchestrator Agent, and returns
// the worker client, the session, the Agent CR, and the agent bearer token used to dial
// the daemon directly.
func resolveSessionWorker(ctx context.Context, k8sClient client.Client, secretClient client.Client, clusterDomain, namespace, name string) (*kubeadp.Client, *kubeadpv1alpha1.AgentSession, *kubeadpv1alpha1.Agent, string, error) {
	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, clientKey(namespace, name), &session); err != nil {
		return nil, nil, nil, "", err
	}
	var agent kubeadpv1alpha1.Agent
	workerClient, _, token, err := workerClient(ctx, k8sClient, secretClient, clusterDomain, namespace, session.Spec.AgentRef.Name, &agent)
	if err != nil {
		return nil, nil, nil, "", err
	}
	return workerClient, &session, &agent, token, nil
}

// requireSessionTerminalAccess checks whether the current user may take write control
// (mode=rw) of a session terminal. Read-only attachment is authorized by the route authz
// table (get on the terminal subresource); read-write additionally needs update on the
// terminal subresource.
//
// The handlers package cannot import the server package (import cycle), so this mirrors
// server.CheckSubjectAccessReview for this single check.
func requireSessionTerminalAccess(w http.ResponseWriter, r *http.Request, clientset kubernetes.Interface, namespace string) bool {
	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo == nil {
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

// ServeSessionTerminal upgrades the request to a WebSocket and bridges it to the
// orchestrator daemon's session attach endpoint, forwarding terminal frames in both
// directions (binary = terminal I/O, text = control and state messages).
//
// mode=ro (default) is authorized by the route authz table (get on the terminal
// subresource). mode=rw additionally requires update on the terminal subresource.
// Pre-upgrade daemon errors (404/409/429/503) are passed through with their status and
// JSON body. Idle handling, attachment limits, and writer exclusivity are enforced by
// the daemon.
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
		// Always use the server's own clientset, never the caller's impersonated
		// clientset (non-admin users cannot create SARs).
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
			fmt.Sprintf("agent %q does not host sessions; session terminals are only available on agents that host sessions", agent.Name))
		return
	}
	if !agent.Status.Ready {
		writeError(w, http.StatusServiceUnavailable, "Not ready",
			fmt.Sprintf("agent %q is not ready yet", agent.Name))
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

	daemonConn, resp, err := dialDaemon(ctx, wsURL, hdr)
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

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); forwardPump(ws, daemonConn, nil) }()
	go func() { defer wg.Done(); forwardPump(daemonConn, ws, nil) }()
	wg.Wait()
}
