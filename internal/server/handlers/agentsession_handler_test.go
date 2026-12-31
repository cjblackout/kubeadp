// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentSessionCreate(t *testing.T) {
	orchAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	workerAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	defaultRoleAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "default-role", Namespace: "default"},
	}

	c := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(orchAgent, workerAgent, defaultRoleAgent).
		Build()
	h := NewAgentSessionHandler(c, fake.NewSimpleClientset(), "cluster.local")

	tests := []struct {
		name     string
		body     string
		wantCode int
		wantBody string
	}{
		{
			name:     "orchestrator ok",
			body:     `{"name":"s1","agentName":"orch","project":"web","model":"m"}`,
			wantCode: http.StatusCreated,
		},
		{
			name:     "project is required",
			body:     `{"name":"s1","agentName":"orch"}`,
			wantCode: http.StatusBadRequest,
			wantBody: "project is required",
		},
		{
			name:     "project not attached to the agent",
			body:     `{"name":"s1","agentName":"orch","project":"other","model":"m"}`,
			wantCode: http.StatusBadRequest,
			wantBody: "project other is not attached to agent orch; attached projects: web",
		},
		{
			name:     "worker rejected with 422",
			body:     `{"name":"s2","agentName":"worker","project":"web","model":"m"}`,
			wantCode: http.StatusUnprocessableEntity,
			wantBody: "Agent worker does not host sessions",
		},
		{
			name:     "empty hosts treated as both (reaches project check)",
			body:     `{"name":"s3","agentName":"default-role","project":"web","model":"m"}`,
			wantCode: http.StatusBadRequest,
			wantBody: "project web is not attached to agent default-role",
		},
		{
			name:     "missing agent returns 404",
			body:     `{"name":"s4","agentName":"missing","project":"web","model":"m"}`,
			wantCode: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", strings.NewReader(tc.body))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()

			h.Create(w, req)

			if w.Code != tc.wantCode {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.wantCode, w.Body.String())
			}
			if tc.wantBody != "" && !strings.Contains(w.Body.String(), tc.wantBody) {
				t.Fatalf("body %q does not contain %q", w.Body.String(), tc.wantBody)
			}
		})
	}
}

func newSessionTestHandler() *AgentSessionHandler {
	orchAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	c := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(orchAgent).
		Build()
	return NewAgentSessionHandler(c, fake.NewSimpleClientset(), "cluster.local")
}

func postSession(h *AgentSessionHandler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	h.Create(w, req)
	return w
}

func TestAgentSessionCreateFullSpec(t *testing.T) {
	h := newSessionTestHandler()
	body := `{
	  "name": "full",
	  "agentName": "orch",
	  "spec": {
	    "project": "web",
	    "model": "m",
	    "remoteName": "remote-x",
	    "sessionId": "11111111-2222-3333-4444-555555555555",
	    "claudeArgs": ["--flag", "value"],
	    "grants": {"roPaths": ["/ro"], "rwPaths": ["/rw"], "env": ["FOO"]},
	    "hindsight": {"enabled": true, "tag": "tag1", "autoRetain": true, "turnSync": false},
	    "readinessPollSecs": 5,
	    "hangTimeoutSecs": 100,
	    "killGraceSecs": 10,
	    "maxCrashes": 3,
	    "crashWindowSecs": 60,
	    "failedCooldownSecs": 120,
	    "suspended": true
	  }
	}`
	w := postSession(h, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d, want %d: %s", w.Code, http.StatusCreated, w.Body.String())
	}

	var stored kubeadpv1alpha1.AgentSession
	if err := h.defaultClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "full"}, &stored); err != nil {
		t.Fatalf("get stored session: %v", err)
	}
	s := stored.Spec
	if s.RemoteName != "remote-x" {
		t.Errorf("remoteName = %q, want remote-x", s.RemoteName)
	}
	if s.SessionID != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("sessionId = %q", s.SessionID)
	}
	if len(s.ClaudeArgs) != 2 || s.ClaudeArgs[0] != "--flag" || s.ClaudeArgs[1] != "value" {
		t.Errorf("claudeArgs = %v", s.ClaudeArgs)
	}
	if s.Grants == nil || len(s.Grants.ROPaths) != 1 || len(s.Grants.RWPaths) != 1 || len(s.Grants.Env) != 1 {
		t.Errorf("grants = %+v", s.Grants)
	}
	if s.Hindsight == nil || s.Hindsight.Enabled == nil || !*s.Hindsight.Enabled || s.Hindsight.Tag != "tag1" || s.Hindsight.AutoRetain == nil || !*s.Hindsight.AutoRetain || s.Hindsight.TurnSync == nil || *s.Hindsight.TurnSync {
		t.Errorf("hindsight = %+v", s.Hindsight)
	}
	if s.ReadinessPollSecs == nil || *s.ReadinessPollSecs != 5 {
		t.Errorf("readinessPollSecs = %v", s.ReadinessPollSecs)
	}
	if s.MaxCrashes == nil || *s.MaxCrashes != 3 {
		t.Errorf("maxCrashes = %v", s.MaxCrashes)
	}
	if !s.Suspended {
		t.Errorf("suspended = false, want true")
	}
}

func TestAgentSessionCreateShortFieldsMapToSpec(t *testing.T) {
	h := newSessionTestHandler()
	body := `{
	  "name": "short",
	  "agentName": "orch",
	  "project": "web",
	  "model": "m",
	  "sandbox": false,
	  "repoURL": "https://github.com/example/repo.git",
	  "repoRef": "main",
	  "instructionsName": "cm",
	  "instructionsKey": "instructions.md"
	}`
	w := postSession(h, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d, want %d: %s", w.Code, http.StatusCreated, w.Body.String())
	}
	var stored kubeadpv1alpha1.AgentSession
	if err := h.defaultClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "short"}, &stored); err != nil {
		t.Fatalf("get stored session: %v", err)
	}
	s := stored.Spec
	if s.Sandbox == nil || *s.Sandbox != false {
		t.Errorf("sandbox = %v, want false", s.Sandbox)
	}
	if s.Repo == nil || s.Repo.URL != "https://github.com/example/repo.git" || s.Repo.Ref != "main" {
		t.Errorf("repo = %+v", s.Repo)
	}
	if s.Instructions == nil || s.Instructions.Name != "cm" || s.Instructions.Key != "instructions.md" {
		t.Errorf("instructions = %+v", s.Instructions)
	}
}

func TestAgentSessionCreateConflictsRefused(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "sandbox short differs from spec",
			body: `{"name":"c1","agentName":"orch","sandbox":true,"spec":{"sandbox":false}}`,
		},
		{
			name: "repoURL short differs from spec",
			body: `{"name":"c2","agentName":"orch","repoURL":"https://a.git","spec":{"repo":{"url":"https://b.git"}}}`,
		},
		{
			name: "agentName differs from spec agentRef",
			body: `{"name":"c3","agentName":"orch","spec":{"agentRef":{"name":"other"}}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newSessionTestHandler()
			w := postSession(h, tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want %d: %s", w.Code, http.StatusBadRequest, w.Body.String())
			}
		})
	}
}

func TestAgentSessionCreateStrictDecode(t *testing.T) {
	h := newSessionTestHandler()
	w := postSession(h, `{"name":"s","agentName":"orch","engine":"claude-code"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want %d for unknown field: %s", w.Code, http.StatusBadRequest, w.Body.String())
	}
}

// TestAgentSessionPatchProjectValidation validates the project of a patched
// session against its Agent, exactly like a create would.
func TestAgentSessionPatchProjectValidation(t *testing.T) {
	orchAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Project:  "web",
		},
	}
	c := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(orchAgent, session).
		Build()
	h := NewAgentSessionHandler(c, fake.NewSimpleClientset(), "cluster.local")

	// A patch to a project the Agent is not attached to is refused with the
	// same error a create returns (project_not_attached, 400).
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"spec":{"project":"other"}}`))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", "s1")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	h.Patch(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for un-attached project, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "project_not_attached") {
		t.Errorf("expected code project_not_attached in body, got %s", w.Body.String())
	}

	// A patch that keeps a valid project is accepted.
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"spec":{"project":"web"}}`))
	rctx2 := chi.NewRouteContext()
	rctx2.URLParams.Add("namespace", "default")
	rctx2.URLParams.Add("name", "s1")
	r2 = r2.WithContext(context.WithValue(r2.Context(), chi.RouteCtxKey, rctx2))
	h.Patch(w2, r2)

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid patch, got %d: %s", w2.Code, w2.Body.String())
	}
}

// The session's remote-control status (state, name, url, message) is handed
// through in the answer; a session without one leaves the field out.
func TestAgentSessionResponseCarriesRemoteControlStatus(t *testing.T) {
	h := NewAgentSessionHandler(
		crfake.NewClientBuilder().WithScheme(newTestScheme()).Build(),
		fake.NewSimpleClientset(), "cluster.local")

	s := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Project:  "web",
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{
			Phase: kubeadpv1alpha1.AgentSessionPhaseRunning,
			RemoteControl: &kubeadpv1alpha1.AgentSessionRemoteControlStatus{
				State:   kubeadpv1alpha1.RemoteControlStateOn,
				Name:    "my-host",
				URL:     "https://antigravity.example/r/abc12",
				Message: "connected",
			},
		},
	}

	out, err := json.Marshal(h.toResponse(s))
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	want := `"remoteControl":{"state":"On","name":"my-host","url":"https://antigravity.example/r/abc12","message":"connected"}`
	if !strings.Contains(string(out), want) {
		t.Fatalf("remote control status not passed through:\nwant %s\n got %s", want, out)
	}
	if got := h.toResponse(s).Project; got != "web" {
		t.Fatalf("project = %q, want web", got)
	}

	// Without a status the field is omitted from the answer.
	s.Status.RemoteControl = nil
	out, err = json.Marshal(h.toResponse(s))
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if strings.Contains(string(out), "remoteControl") {
		t.Fatalf("remoteControl must be omitted when unset: %s", out)
	}
}
