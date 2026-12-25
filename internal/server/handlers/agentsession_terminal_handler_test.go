// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// fakeDaemon stands in for the orchestrator daemon's session attach
// endpoint: upgrades to WebSocket, records the request, refuses pre-upgrade
// when configured, sends a fixed replay (state text + binary), optionally
// echoes frames, and supports closing the connection on test instruction.
type fakeDaemon struct {
	srv *httptest.Server

	preStatus int
	preBody   string

	mu      sync.Mutex
	auth    string
	caller  string
	mode    string
	session string

	echo bool

	// wsMu serialises every write to the upgraded connection: the close
	// goroutine and the read/echo loop both write, and the websocket
	// connection panics on concurrent writes.
	wsMu sync.Mutex

	closeOnce  sync.Once
	closed     chan struct{}
	goneOnce   sync.Once
	clientGone chan struct{}
}

func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	d := &fakeDaemon{
		closed:     make(chan struct{}),
		clientGone: make(chan struct{}),
	}
	up := websocket.Upgrader{} // no origin check: the dialer sends no Origin
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/sessions/") {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		if d.preStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(d.preStatus)
			_, _ = w.Write([]byte(d.preBody))
			return
		}
		d.mu.Lock()
		d.auth = r.Header.Get("Authorization")
		d.caller = r.Header.Get("X-Kubeadp-Caller")
		d.mode = r.URL.Query().Get("mode")
		d.session = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/"), "/attach")
		d.mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/attach") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"session_not_found"}`))
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()

		state, _ := json.Marshal(map[string]any{
			"type":          "state",
			"status":        "running",
			"pid":           4242,
			"restart_count": 0,
			"uptime_secs":   120,
		})
		d.wsMu.Lock()
		_ = ws.WriteMessage(websocket.TextMessage, state)
		_ = ws.WriteMessage(websocket.BinaryMessage, []byte("replay:hello\r\n"))
		d.wsMu.Unlock()

		// Daemon-initiated close (test instruction).
		go func() {
			<-d.closed
			d.wsMu.Lock()
			_ = ws.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			d.wsMu.Unlock()
		}()

		for {
			msgType, data, err := ws.ReadMessage()
			if err != nil {
				// Client gone: unblock both the browser-close test and any
				// pending daemon-close wait.
				d.goneOnce.Do(func() { close(d.clientGone) })
				d.closeOnce.Do(func() { close(d.closed) })
				return
			}
			if d.echo {
				d.wsMu.Lock()
				_ = ws.WriteMessage(msgType, data)
				d.wsMu.Unlock()
			}
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *fakeDaemon) closeConn() {
	d.closeOnce.Do(func() { close(d.closed) })
}

func (d *fakeDaemon) got(mode, session, auth, caller string) (bool, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ok := d.mode == mode && d.session == session && d.auth == auth && d.caller == caller
	return ok, fmt.Sprintf("mode=%q session=%q auth=%q caller=%q", d.mode, d.session, d.auth, d.caller)
}

// newTestObjects builds the session, orchestrator agent, and token secret a
// terminal request needs.
func newTestObjects(agentName, sessionName string) (*kubeadpv1alpha1.AgentSession, *kubeadpv1alpha1.Agent, *corev1.Secret) {
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:              sessionName,
			Namespace:         "default",
			CreationTimestamp: metav1.Now(),
		},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: agentName},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{
			Phase:      "Running",
			ConfigHash: "cfg-1",
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: agentName, Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
		Status:     kubeadpv1alpha1.AgentStatus{Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      controller.KubeadpSecretName(agentName),
			Namespace: "default",
		},
		Data: map[string][]byte{controller.KubeadpAPITokenKey: []byte("tok-123")},
	}
	return session, agent, secret
}

// userMiddleware mimics the server auth middleware: it stamps a user into
// the request context.
func userMiddleware(user *authmiddleware.UserInfo) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if user != nil {
				r = r.WithContext(context.WithValue(r.Context(), authmiddleware.UserInfoKey, user))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// newTerminalServer runs the handler behind a real chi router + HTTP server
// so tests can dial the browser side with a real WebSocket client.
func newTerminalServer(t *testing.T, h *AgentSessionHandler, user *authmiddleware.UserInfo) *httptest.Server {
	t.Helper()
	router := chi.NewRouter()
	router.Use(userMiddleware(user))
	router.Get("/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal", h.ServeSessionTerminal)
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return ts
}

func wsURLFor(ts *httptest.Server, name, mode string) string {
	url := ts.URL + "/api/v1/namespaces/default/agentsessions/" + name + "/terminal"
	if mode != "" {
		url += "?mode=" + mode
	}
	return url
}

// dialBrowser connects a browser-side WebSocket and returns the conn plus a
// helper that reads one frame (with a timeout).
func dialBrowser(t *testing.T, url string) (*websocket.Conn, func() (int, []byte, error)) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(url, "http")
	conn, _, err := websocket.DefaultDialer.DialContext(context.Background(), wsURL, nil)
	if err != nil {
		t.Fatalf("browser dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	read := func() (int, []byte, error) {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		return conn.ReadMessage()
	}
	return conn, read
}

func sarAllowedFor(clientset *fake.Clientset, subresource string, allowed bool) *fake.Clientset {
	clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status.Allowed = allowed && sar.Spec.ResourceAttributes.Subresource == subresource
		return true, sar, nil
	})
	return clientset
}

func TestSessionTerminalBridgeFrames(t *testing.T) {
	d := newFakeDaemon(t)
	d.echo = true
	session, agent, secret := newTestObjects("orch", "s1")
	agent.Status.URL = d.srv.URL

	k8sClient := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(session, agent, secret).
		Build()
	h := NewAgentSessionHandler(k8sClient, fake.NewSimpleClientset(), "cluster.local")
	ts := newTerminalServer(t, h, &authmiddleware.UserInfo{Username: "alice"})

	conn, read := dialBrowser(t, wsURLFor(ts, "s1", "ro"))

	// 1. Replay: state text frame, then binary.
	msgType, data, err := read()
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if msgType != websocket.TextMessage {
		t.Fatalf("first frame type = %d, want text", msgType)
	}
	var st map[string]any
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("state frame not JSON: %v: %s", err, data)
	}
	if st["type"] != "state" || st["status"] != "running" {
		t.Fatalf("state frame = %v", st)
	}

	msgType, data, err = read()
	if err != nil {
		t.Fatalf("read replay: %v", err)
	}
	if msgType != websocket.BinaryMessage || string(data) != "replay:hello\r\n" {
		t.Fatalf("replay frame type=%d data=%q", msgType, data)
	}

	// 2. Browser input is forwarded to the daemon (echoed back).
	if err := conn.WriteMessage(websocket.BinaryMessage, []byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	msgType, data, err = read()
	if err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if msgType != websocket.BinaryMessage || string(data) != "ls\r" {
		t.Fatalf("echo frame type=%d data=%q", msgType, data)
	}

	// 3. Browser resize text is forwarded to the daemon (echoed back).
	resize, _ := json.Marshal(map[string]any{"type": "resize", "cols": 100, "rows": 40})
	if err := conn.WriteMessage(websocket.TextMessage, resize); err != nil {
		t.Fatal(err)
	}
	msgType, data, err = read()
	if err != nil {
		t.Fatalf("read resize echo: %v", err)
	}
	if msgType != websocket.TextMessage || !bytesEqual(data, resize) {
		t.Fatalf("resize echo type=%d data=%q", msgType, data)
	}

	// 4. Daemon-side request had the right credentials and mode.
	if ok, got := d.got("ro", "s1", "Bearer tok-123", "alice"); !ok {
		t.Fatalf("daemon saw %s", got)
	}

	// 5. Daemon-initiated close propagates to the browser.
	d.closeConn()
	for {
		_, _, err = read()
		if err != nil {
			break
		}
	}
	nerr, ok := err.(*websocket.CloseError)
	if !ok {
		t.Fatalf("browser close error = %v, want *websocket.CloseError", err)
	}
	if nerr.Code != websocket.CloseNormalClosure {
		t.Fatalf("close code = %d, want 1000", nerr.Code)
	}
}

func TestSessionTerminalRWMode(t *testing.T) {
	for name, tc := range map[string]struct {
		allowed    bool
		wantStatus int
	}{
		"update allowed": {allowed: true, wantStatus: http.StatusSwitchingProtocols},
		"update denied":  {allowed: false, wantStatus: http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			d := newFakeDaemon(t)
			d.echo = true
			session, agent, secret := newTestObjects("orch", "s1")
			agent.Status.URL = d.srv.URL

			k8sClient := crfake.NewClientBuilder().
				WithScheme(newTestScheme()).
				WithObjects(session, agent, secret).
				Build()
			clientset := sarAllowedFor(fake.NewSimpleClientset(), "terminal", tc.allowed)
			h := NewAgentSessionHandler(k8sClient, clientset, "cluster.local")
			ts := newTerminalServer(t, h, &authmiddleware.UserInfo{Username: "alice"})

			if tc.wantStatus != http.StatusSwitchingProtocols {
				resp, err := http.Get(wsURLFor(ts, "s1", "rw"))
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				if resp.StatusCode != tc.wantStatus {
					t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tc.wantStatus, body)
				}
				return
			}
			conn, read := dialBrowser(t, wsURLFor(ts, "s1", "rw"))
			// Drain the replay (state + binary) to confirm the bridge is up.
			if _, _, err := read(); err != nil {
				t.Fatalf("read state: %v", err)
			}
			if _, _, err := read(); err != nil {
				t.Fatalf("read replay: %v", err)
			}
			_ = conn
			if ok, got := d.got("rw", "s1", "Bearer tok-123", "alice"); !ok {
				t.Fatalf("daemon saw %s", got)
			}
		})
	}
}

func TestSessionTerminalPreUpgradeErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate     func(session *kubeadpv1alpha1.AgentSession, agent *kubeadpv1alpha1.Agent, d *fakeDaemon)
		mode       string
		wantStatus int
		wantBody   string
	}{
		"invalid mode": {
			mode:       "both",
			wantStatus: http.StatusBadRequest,
		},
		"session not found": {
			mutate: func(s *kubeadpv1alpha1.AgentSession, a *kubeadpv1alpha1.Agent, d *fakeDaemon) {
				s.Name = "gone"
			},
			wantStatus: http.StatusNotFound,
		},
		"worker agent not attachable": {
			mutate: func(s *kubeadpv1alpha1.AgentSession, a *kubeadpv1alpha1.Agent, d *fakeDaemon) {
				a.Spec.Hosts = []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}
			},
			wantStatus: http.StatusConflict,
		},
		"orchestrator not ready": {
			mutate: func(s *kubeadpv1alpha1.AgentSession, a *kubeadpv1alpha1.Agent, d *fakeDaemon) {
				a.Status.Ready = false
			},
			wantStatus: http.StatusServiceUnavailable,
		},
		"daemon 409 writer busy": {
			mutate: func(s *kubeadpv1alpha1.AgentSession, a *kubeadpv1alpha1.Agent, d *fakeDaemon) {
				d.preStatus = http.StatusConflict
				d.preBody = `{"code":"writer_busy","error":"another writer attached"}`
			},
			wantStatus: http.StatusConflict,
			wantBody:   `"code":"writer_busy"`,
		},
		"daemon 429 too many attachments": {
			mutate: func(s *kubeadpv1alpha1.AgentSession, a *kubeadpv1alpha1.Agent, d *fakeDaemon) {
				d.preStatus = http.StatusTooManyRequests
				d.preBody = `{"code":"too_many_attachments"}`
			},
			wantStatus: http.StatusTooManyRequests,
			wantBody:   `"code":"too_many_attachments"`,
		},
		"daemon 404 unknown session": {
			mutate: func(s *kubeadpv1alpha1.AgentSession, a *kubeadpv1alpha1.Agent, d *fakeDaemon) {
				d.preStatus = http.StatusNotFound
				d.preBody = `{"code":"session_not_found"}`
			},
			wantStatus: http.StatusNotFound,
			wantBody:   `"code":"session_not_found"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newFakeDaemon(t)
			session, agent, secret := newTestObjects("orch", "s1")
			agent.Status.URL = d.srv.URL
			if tc.mutate != nil {
				tc.mutate(session, agent, d)
			}

			k8sClient := crfake.NewClientBuilder().
				WithScheme(newTestScheme()).
				WithObjects(session, agent, secret).
				Build()
			h := NewAgentSessionHandler(k8sClient, fake.NewSimpleClientset(), "cluster.local")
			ts := newTerminalServer(t, h, nil)

			mode := tc.mode
			if mode == "" {
				mode = "ro"
			}
			resp, err := http.Get(wsURLFor(ts, "s1", mode))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tc.wantStatus, body)
			}
			if tc.wantBody != "" && !strings.Contains(string(body), tc.wantBody) {
				t.Fatalf("body = %s, want to contain %s", body, tc.wantBody)
			}
		})
	}
}

// TestSessionTerminalBrowserCloseTearsDown verifies that when the browser
// goes away, the daemon side is closed too (no goroutine leaks).
func TestSessionTerminalBrowserCloseTearsDown(t *testing.T) {
	d := newFakeDaemon(t)
	session, agent, secret := newTestObjects("orch", "s1")
	agent.Status.URL = d.srv.URL

	k8sClient := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(session, agent, secret).
		Build()
	h := NewAgentSessionHandler(k8sClient, fake.NewSimpleClientset(), "cluster.local")
	ts := newTerminalServer(t, h, nil)

	conn, read := dialBrowser(t, wsURLFor(ts, "s1", "ro"))
	for i := 0; i < 2; i++ {
		if _, _, err := read(); err != nil {
			t.Fatalf("read replay: %v", err)
		}
	}
	_ = conn.Close()

	select {
	case <-d.clientGone:
	case <-time.After(3 * time.Second):
		t.Fatal("daemon side was not closed after browser disconnect")
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
