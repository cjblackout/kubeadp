// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
)

func newTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = kubeadpv1alpha1.AddToScheme(s)
	return s
}

func testSessionShareSecret(name, namespace, sessionName, sessionNamespace, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				controller.LabelShareToken: "true",
			},
			Annotations: map[string]string{
				controller.AnnotationShareSessionName:      sessionName,
				controller.AnnotationShareSessionNamespace: sessionNamespace,
			},
		},
		Data: map[string][]byte{
			controller.ShareTokenKey: []byte(token),
		},
	}
}

func newReadyOrchestrator(name, ns, url string) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
		Status: kubeadpv1alpha1.AgentStatus{
			Ready: true,
			URL:   url,
		},
	}
}

func withTokenParam(r *http.Request, token string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("token", token)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func TestResolveShareToken(t *testing.T) {
	past := metav1.NewTime(time.Now().Add(-time.Hour))
	future := metav1.NewTime(time.Now().Add(time.Hour))
	roFalse := false
	scheme := newTestScheme()

	tests := []struct {
		name         string
		objects      []runtime.Object
		token        string
		wantErr      bool
		wantStatus   int
		wantSession  string
		wantReadOnly bool
	}{
		{
			name: "valid session A token only resolves session A and defaults readOnly true",
			objects: []runtime.Object{
				newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002"),
				&kubeadpv1alpha1.AgentSession{
					ObjectMeta: metav1.ObjectMeta{Name: "session-a", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSessionSpec{
						AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
						Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, ExpiresAt: &future},
					},
					Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
				},
				&kubeadpv1alpha1.AgentSession{
					ObjectMeta: metav1.ObjectMeta{Name: "session-b", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSessionSpec{
						AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
						Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true},
					},
					Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
				},
				testSessionShareSecret("session-a-share", "default", "session-a", "default", "tok-a"),
				testSessionShareSecret("session-b-share", "default", "session-b", "default", "tok-b"),
			},
			token:        "tok-a",
			wantSession:  "session-a",
			wantReadOnly: true,
		},
		{
			name: "explicit readOnly false allows writing",
			objects: []runtime.Object{
				newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002"),
				&kubeadpv1alpha1.AgentSession{
					ObjectMeta: metav1.ObjectMeta{Name: "session-rw", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSessionSpec{
						AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
						Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, ReadOnly: &roFalse},
					},
					Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
				},
				testSessionShareSecret("session-rw-share", "default", "session-rw", "default", "tok-rw"),
			},
			token:        "tok-rw",
			wantSession:  "session-rw",
			wantReadOnly: false,
		},
		{
			name: "expired token rejected",
			objects: []runtime.Object{
				newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002"),
				&kubeadpv1alpha1.AgentSession{
					ObjectMeta: metav1.ObjectMeta{Name: "session-exp", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSessionSpec{
						AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
						Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, ExpiresAt: &past},
					},
					Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
				},
				testSessionShareSecret("session-exp-share", "default", "session-exp", "default", "tok-exp"),
			},
			token:      "tok-exp",
			wantErr:    true,
			wantStatus: http.StatusNotFound,
		},
		{
			name: "deleted session returns 410 gone",
			objects: []runtime.Object{
				testSessionShareSecret("deleted-share", "default", "gone-session", "default", "tok-gone"),
			},
			token:      "tok-gone",
			wantErr:    true,
			wantStatus: http.StatusGone,
		},
		{
			name: "paused session returns 409 conflict",
			objects: []runtime.Object{
				newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002"),
				&kubeadpv1alpha1.AgentSession{
					ObjectMeta: metav1.ObjectMeta{Name: "paused-session", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSessionSpec{
						AgentRef:  kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
						Suspended: true,
						Share:     &kubeadpv1alpha1.ShareConfig{Enabled: true},
					},
					Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseStopped, Paused: true},
				},
				testSessionShareSecret("paused-share", "default", "paused-session", "default", "tok-paused"),
			},
			token:      "tok-paused",
			wantErr:    true,
			wantStatus: http.StatusConflict,
		},
		{
			name: "valid link of an agent that is not ready",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "default"}},
				&kubeadpv1alpha1.AgentSession{
					ObjectMeta: metav1.ObjectMeta{Name: "session-wait", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSessionSpec{
						AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
						Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true},
					},
					Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
				},
				testSessionShareSecret("session-wait-share", "default", "session-wait", "default", "tok-wait"),
			},
			token:      "tok-wait",
			wantErr:    true,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name: "legacy agent share secret without session annotations rejected",
			objects: []runtime.Object{
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "legacy-share",
						Namespace: "default",
						Labels:    map[string]string{controller.LabelShareToken: "true"},
						Annotations: map[string]string{
							"kubeadp.io/agent-name":      "old-agent",
							"kubeadp.io/agent-namespace": "default",
						},
					},
					Data: map[string][]byte{controller.ShareTokenKey: []byte("tok-legacy")},
				},
			},
			token:      "tok-legacy",
			wantErr:    true,
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(tt.objects...).Build()
			h := NewShareHandler(c, nil, nil)
			sc, err := h.resolveShareToken(context.Background(), httptest.NewRequest(http.MethodGet, "/", nil), tt.token)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				status, _ := shareErrorStatusAndMessage(err)
				if status != tt.wantStatus {
					t.Errorf("status = %d, want %d (err=%v)", status, tt.wantStatus, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if sc.session.Name != tt.wantSession {
				t.Errorf("session = %q, want %q", sc.session.Name, tt.wantSession)
			}
			if sc.readOnly != tt.wantReadOnly {
				t.Errorf("readOnly = %v, want %v", sc.readOnly, tt.wantReadOnly)
			}
		})
	}
}

func TestValidateShareIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/s/tok/info", nil)
	req.RemoteAddr = "192.168.1.42:12345"

	if err := validateShareIP(req, []string{"192.168.1.0/24"}); err != nil {
		t.Errorf("expected allowed IP, got %v", err)
	}
	if err := validateShareIP(req, []string{"10.0.0.0/8"}); err == nil {
		t.Errorf("expected denied IP for 10.0.0.0/8")
	}
}

func TestShareTerminalBridgeEnforcesReadOnlyAndIsolation(t *testing.T) {
	type received struct {
		msgType int
		data    string
	}
	runCase := func(t *testing.T, readOnly *bool, wantMode string, wantBinaryForwarded bool) {
		t.Helper()
		var gotPath, gotMode string
		daemonRecv := make(chan received, 10)
		upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

		daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotMode = r.URL.Query().Get("mode")
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			for {
				mt, data, err := conn.ReadMessage()
				if err != nil {
					return
				}
				daemonRecv <- received{msgType: mt, data: string(data)}
			}
		}))
		defer daemon.Close()

		scheme := newTestScheme()
		orch := newReadyOrchestrator("orch-1", "default", daemon.URL)
		sessionA := &kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "session-a", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSessionSpec{
				AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
				Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, ReadOnly: readOnly},
			},
			Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
		}
		orchTokenSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      controller.KubeadpSecretNameFor(orch),
				Namespace: orch.Namespace,
			},
			Data: map[string][]byte{
				controller.KubeadpAPITokenKey: []byte("test-api-token"),
			},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(
			orch,
			orchTokenSecret,
			sessionA,
			testSessionShareSecret("session-a-share", "default", "session-a", "default", "tok-a"),
		).Build()
		h := NewShareHandler(c, nil, nil)

		r := chi.NewRouter()
		r.Get("/s/{token}/terminal", h.ServeShareTerminal)
		srv := httptest.NewServer(r)
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/s/tok-a/terminal"
		clientConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial share terminal: %v", err)
		}
		defer func() { _ = clientConn.Close() }()

		// Send binary terminal typing input (must be dropped when read-only).
		if err := clientConn.WriteMessage(websocket.BinaryMessage, []byte("secret-command\n")); err != nil {
			t.Fatalf("write binary: %v", err)
		}
		// Send non-resize text control frame (must be dropped when read-only).
		if err := clientConn.WriteMessage(websocket.TextMessage, []byte(`{"type":"input","data":"x"}`)); err != nil {
			t.Fatalf("write non-resize text: %v", err)
		}
		// Send resize frame (always allowed).
		resizePayload, _ := json.Marshal(map[string]any{"type": "resize", "cols": 120, "rows": 40})
		if err := clientConn.WriteMessage(websocket.TextMessage, resizePayload); err != nil {
			t.Fatalf("write resize: %v", err)
		}

		deadline := time.After(2 * time.Second)
		var sawBinary, sawResize bool
	loop:
		for {
			select {
			case msg := <-daemonRecv:
				if msg.msgType == websocket.BinaryMessage && msg.data == "secret-command\n" {
					sawBinary = true
				}
				if msg.msgType == websocket.TextMessage && strings.Contains(msg.data, `"resize"`) {
					sawResize = true
					if !wantBinaryForwarded {
						break loop
					}
				}
				if wantBinaryForwarded && sawBinary && sawResize {
					break loop
				}
			case <-deadline:
				break loop
			}
		}

		if gotPath != "/api/v1/sessions/session-a/attach" {
			t.Errorf("daemon path = %q, want /api/v1/sessions/session-a/attach", gotPath)
		}
		if gotMode != wantMode {
			t.Errorf("daemon mode = %q, want %q", gotMode, wantMode)
		}
		if sawBinary != wantBinaryForwarded {
			t.Errorf("sawBinary = %v, want %v", sawBinary, wantBinaryForwarded)
		}
		if !sawResize {
			t.Errorf("expected resize frame to be forwarded")
		}
	}

	t.Run("default read-only drops binary input", func(t *testing.T) {
		runCase(t, nil, "ro", false)
	})
	t.Run("explicit readOnly false forwards binary input", func(t *testing.T) {
		roFalse := false
		runCase(t, &roFalse, "rw", true)
	})
}

func TestShareRevalidateClosesWhenSwitchedToReadOnly(t *testing.T) {
	roTrue := true
	scheme := newTestScheme()
	orch := newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002")
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-rw", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, ReadOnly: &roTrue},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(
		orch,
		session,
		testSessionShareSecret("sess-rw-share", "default", "sess-rw", "default", "tok-rw"),
	).Build()
	h := NewShareHandler(c, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/s/tok-rw/terminal", nil)
	req.RemoteAddr = "127.0.0.1:1234"

	ok, msg := h.shareRevalidate(context.Background(), req, "tok-rw", false)
	if ok {
		t.Fatalf("expected revalidation to close writable connection narrowed to read-only")
	}
	if !strings.Contains(msg, "read-only") {
		t.Errorf("unexpected message %q", msg)
	}
}

func TestShareRevalidateClosesWhenIPRemoved(t *testing.T) {
	scheme := newTestScheme()
	orch := newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002")
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-ip", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, AllowedIPs: []string{"10.0.0.0/8"}},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(
		orch,
		session,
		testSessionShareSecret("sess-ip-share", "default", "sess-ip", "default", "tok-ip"),
	).Build()
	h := NewShareHandler(c, nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/s/tok-ip/terminal", nil)
	req.RemoteAddr = "192.168.1.10:1234"

	ok, msg := h.shareRevalidate(context.Background(), req, "tok-ip", true)
	if ok {
		t.Fatalf("expected revalidation to close connection from disallowed IP")
	}
	if !strings.Contains(msg, "address is not allowed") {
		t.Errorf("unexpected message %q", msg)
	}
}

func TestShareTerminalReturns503WhenAgentTokenSecretMissing(t *testing.T) {
	scheme := newTestScheme()
	orch := newReadyOrchestrator("orch-1", "default", "http://127.0.0.1:8002")
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-no-tok", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(
		orch,
		session,
		testSessionShareSecret("sess-no-tok-share", "default", "sess-no-tok", "default", "tok-no-tok"),
	).Build()
	h := NewShareHandler(c, nil, nil)
	req := withTokenParam(httptest.NewRequest(http.MethodGet, "/s/tok-no-tok/terminal", nil), "tok-no-tok")
	rec := httptest.NewRecorder()
	h.ServeShareTerminal(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body=%q)", rec.Code, rec.Body.String())
	}
}
