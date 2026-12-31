// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type testDirectoryReactors struct {
	meshUsername  string
	meshAudiences []string
	meshAuthed    bool
	userAuthed    bool
	userUsername  string
	sarAllowed    bool
	// meshPodName/meshPodUID populate the TokenReview user extra exactly as
	// the Kubernetes API server does for a pod-bound projected token
	// (authentication.kubernetes.io/pod-name / pod-uid).
	meshPodName string
	meshPodUID  string
	// AllowAnonymous mirrors the server's auth-allow-anonymous flag: when
	// true, requests carrying no token are admitted with cluster scope.
	AllowAnonymous bool
}

func newTestDirectoryHandler(t *testing.T, reactors testDirectoryReactors, objs ...runtime.Object) (*A2ADirectoryHandler, *chi.Mux) {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	k8sClient := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()

	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		user := reactors.userUsername
		authed := reactors.userAuthed
		audiences := []string{"kubernetes.default.svc"}
		extra := map[string]authv1.ExtraValue{}
		if len(tr.Spec.Audiences) > 0 {
			user = reactors.meshUsername
			authed = reactors.meshAuthed
			audiences = reactors.meshAudiences
			if reactors.meshPodName != "" {
				extra["authentication.kubernetes.io/pod-name"] = authv1.ExtraValue{reactors.meshPodName}
			}
			if reactors.meshPodUID != "" {
				extra["authentication.kubernetes.io/pod-uid"] = authv1.ExtraValue{reactors.meshPodUID}
			}
		}
		tr.Status = authv1.TokenReviewStatus{
			Authenticated: authed,
			User:          authv1.UserInfo{Username: user, Extra: extra},
			Audiences:     audiences,
		}
		return true, tr, nil
	})
	cs.PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview).DeepCopy()
		sar.Status.Allowed = reactors.sarAllowed
		return true, sar, nil
	})

	h := NewA2ADirectoryHandler(k8sClient, cs, "cluster.local", authmiddleware.AuthConfig{Enabled: true, AllowAnonymous: reactors.AllowAnonymous})

	r := chi.NewRouter()
	r.Get("/api/v1/a2a/v1/directory", h.GetDirectory)
	return h, r
}

func TestGetDirectory_ListsAgentsSessionsJobs(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "mesh"},
			Port:    5000,
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Ready:       true,
			ServiceName: "worker-1",
			URL:         "http://worker-1.team-a.svc.cluster.local:5000",
		},
	}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "worker-1"},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{
			Phase: kubeadpv1alpha1.AgentSessionPhaseRunning,
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-1"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
		},
	}

	_, r := newTestDirectoryHandler(t, testDirectoryReactors{AllowAnonymous: true}, agent, session, job)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.Total != 3 {
		t.Fatalf("expected 3 entries, got %d: %v", resp.Total, resp.Entries)
	}

	byName := map[string]types.DirectoryEntry{}
	for _, e := range resp.Entries {
		byName[e.Name] = e
	}

	agentEntry := byName["worker-1"]
	if agentEntry.Kind != "agent" || !slices.Contains(agentEntry.Hosts, "jobs") || agentEntry.State != "ready" || agentEntry.URL != "http://worker-1.team-a.svc.cluster.local:5000" || agentEntry.Team != "mesh" || agentEntry.ServiceAccountName != a2a.AgentSAName("worker-1") {
		t.Fatalf("unexpected agent entry: %+v", agentEntry)
	}

	sessionEntry := byName["sess-1"]
	if sessionEntry.Kind != "session" || sessionEntry.State != "running" || sessionEntry.URL != "http://worker-1.team-a.svc.cluster.local:5000" || sessionEntry.ServiceAccountName != "kubeadp-session-sess-1" {
		t.Fatalf("unexpected session entry: %+v", sessionEntry)
	}

	jobEntry := byName["job-1"]
	if jobEntry.Kind != "job" || jobEntry.State != "running" || jobEntry.URL != "http://worker-1.team-a.svc.cluster.local:5000" || jobEntry.ServiceAccountName != "kubeadp-job-job-1" {
		t.Fatalf("unexpected job entry: %+v", jobEntry)
	}
}

func TestGetDirectory_Filters(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
		},
		Status: kubeadpv1alpha1.AgentStatus{Suspended: true},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-2", Namespace: "team-b"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-2.team-b.svc.cluster.local:4096"},
	}

	_, r := newTestDirectoryHandler(t, testDirectoryReactors{AllowAnonymous: true}, agent, worker)

	// Filter by kind=agent
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?kind=agent", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 2 {
		t.Fatalf("kind=agent expected 2, got %d", resp.Total)
	}

	// Filter by role=orchestrator
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?role=orchestrator", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	resp = types.A2ADirectoryResponse{}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || resp.Entries[0].Name != "orch-1" {
		t.Fatalf("role=orchestrator expected 1 orch-1, got %d %v", resp.Total, resp.Entries)
	}

	// Filter by state=suspended
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?state=suspended", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	resp = types.A2ADirectoryResponse{}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || resp.Entries[0].Name != "orch-1" {
		t.Fatalf("state=suspended expected 1 orch-1, got %d %v", resp.Total, resp.Entries)
	}

	// Filter by namespace
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?namespace=team-b", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	resp = types.A2ADirectoryResponse{}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || resp.Entries[0].Name != "worker-2" {
		t.Fatalf("namespace=team-b expected 1 worker-2, got %d %v", resp.Total, resp.Entries)
	}
}

func TestGetDirectory_WatchStreamsSSE(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}

	_, r := newTestDirectoryHandler(t, testDirectoryReactors{AllowAnonymous: true}, agent)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?watch=1", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		r.ServeHTTP(rec, req)
		close(done)
	}()

	deadline := time.After(3 * time.Second)
	for {
		select {
		case <-done:
			t.Fatal("watch handler returned before cancellation")
		case <-deadline:
			t.Fatal("timed out waiting for SSE snapshot event")
		default:
			body := rec.Body.String()
			if strings.Contains(body, "data: ") && strings.Contains(body, `"kind":"agent"`) {
				if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
					t.Fatalf("expected text/event-stream content type, got %q", ct)
				}
				cancel()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("watch handler did not stop after cancellation")
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// testJWT builds an unverified JWT (header.payload.signature) carrying the
// given exp claim. The TokenReview reactor does not inspect the token content.
func testJWT(t *testing.T, exp time.Time) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, exp.Unix())))
	return header + "." + payload + ".signature"
}

func TestGetDirectory_WatchEndsWhenTokenExpires(t *testing.T) {
	// The presenting token expires two seconds into the stream; the stream
	// must end on its own (the client reconnects with a fresh token) instead
	// of outliving the token.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
		Status:     kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{userAuthed: true, userUsername: "test-user", sarAllowed: true}, agent)

	token := testJWT(t, time.Now().Add(2*time.Second))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?watch=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		r.ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-done:
		// The stream ended by itself because the token expired.
	case <-time.After(8 * time.Second):
		t.Fatal("watch stream did not end when the presenting token expired")
	}
	if body := rec.Body.String(); !strings.Contains(body, `"kind":"agent"`) {
		t.Fatalf("expected a snapshot before the stream ended, got %q", body)
	}
}

func TestGetDirectory_MeshTokenAuth(t *testing.T) {
	// A daemon (an Agent server pod) in team-a owns worker-1. The projected
	// mesh token is bound to the pod; the handler resolves it to the Agent via
	// the kubeadp.io/agent label. No RBAC is involved.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1-abcde",
			Namespace: "team-a",
			Labels:    map[string]string{"kubeadp.io/agent": "worker-1"},
			UID:       "pod-uid-1",
		},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		meshAuthed:     true,
		meshUsername:   "system:serviceaccount:team-a:kubeadp-agent-worker-1",
		meshAudiences:  []string{a2a.DefaultMeshAudience},
		meshPodName:    "worker-1-abcde",
		meshPodUID:     "pod-uid-1",
	}, agent, pod)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for mesh token, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || resp.Entries[0].Name != "worker-1" {
		t.Fatalf("expected worker-1 only, got %+v", resp.Entries)
	}
}

func TestGetDirectory_MeshTokenNotOwned(t *testing.T) {
	// A valid mesh token bound to a pod that is not an Agent pod (no
	// kubeadp.io/agent label, not a session/job ServiceAccount) is rejected.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "some-other-workload",
			Namespace: "team-a",
			Labels:    map[string]string{"app": "not-kubeadp"},
			UID:       "pod-uid-x",
		},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		meshAuthed:     true,
		meshUsername:   "system:serviceaccount:team-a:kubeadp-agent-worker-1",
		meshAudiences:  []string{a2a.DefaultMeshAudience},
		meshPodName:    "some-other-workload",
		meshPodUID:     "pod-uid-x",
	}, agent, pod)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer not-owned")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-agent pod mesh token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGetDirectory_ForeignServiceAccountRejected(t *testing.T) {
	// The pod's label alone must not grant an Agent identity: a mesh token
	// bound to a pod that does NOT run as the Agent's operator-managed
	// ServiceAccount (here the namespace default) is rejected, even though the
	// pod carries the kubeadp.io/agent label.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a-mesh"},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1-abcde",
			Namespace: "team-a",
			Labels:    map[string]string{"kubeadp.io/agent": "worker-1"},
			UID:       "pod-uid-default",
		},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		meshAuthed:     true,
		meshUsername:   "system:serviceaccount:team-a:default",
		meshAudiences:  []string{a2a.DefaultMeshAudience},
		meshPodName:    "worker-1-abcde",
		meshPodUID:     "pod-uid-default",
	}, agent, pod)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a foreign ServiceAccount on a labeled pod, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGetDirectory_MeshTokenPodUIDMismatch(t *testing.T) {
	// The token's pod-uid extra does not match the live Pod: reject.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1-abcde",
			Namespace: "team-a",
			Labels:    map[string]string{"kubeadp.io/agent": "worker-1"},
			UID:       "pod-uid-real",
		},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		meshAuthed:     true,
		meshUsername:   "system:serviceaccount:team-a:kubeadp-agent-worker-1",
		meshAudiences:  []string{a2a.DefaultMeshAudience},
		meshPodName:    "worker-1-abcde",
		meshPodUID:     "pod-uid-stale",
	}, agent, pod)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for pod-uid mismatch, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGetDirectory_MeshTokenRejectedAndUserPath(t *testing.T) {
	// A non-mesh token (no kubeadp-mesh audience) falls through to the user
	// path. Here the user is authorized with a SubjectAccessReview.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
		Status:     kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{AllowAnonymous: false, userAuthed: true, userUsername: "alice@example.com", sarAllowed: true}, agent)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized user, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 {
		t.Fatalf("expected 1 entry, got %d: %+v", resp.Total, resp.Entries)
	}
}

func TestGetDirectory_UserWithoutAgentsListDenied(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{AllowAnonymous: false, userAuthed: true, userUsername: "alice@example.com", sarAllowed: false}, agent)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for user without agents list, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGetDirectory_ScopeExcludesOtherNamespaces(t *testing.T) {
	// A daemon of worker-1 (team-a, peer group "team-a-mesh") must not see the
	// Agent of another namespace nor an Agent of another peer group.
	own := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a-mesh"},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}
	otherNS := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-2", Namespace: "team-b"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
		Status:     kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-2.team-b.svc.cluster.local:4096"},
	}
	otherPeer := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-3", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "other-mesh"},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-3.team-a.svc.cluster.local:4096"},
	}
	ownPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1-abcde",
			Namespace: "team-a",
			Labels:    map[string]string{"kubeadp.io/agent": "worker-1"},
			UID:       "pod-uid-1",
		},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		meshAuthed:     true,
		meshUsername:   "system:serviceaccount:team-a:kubeadp-agent-worker-1",
		meshAudiences:  []string{a2a.DefaultMeshAudience},
		meshPodName:    "worker-1-abcde",
		meshPodUID:     "pod-uid-1",
	}, own, otherNS, otherPeer, ownPod)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// The caller sees its own namespace (as Service-label discovery did) and
	// never another namespace without a shared peer group.
	names := map[string]bool{}
	for _, e := range resp.Entries {
		names[e.Name] = true
	}
	if resp.Total != 2 || !names["worker-1"] || !names["worker-3"] || names["worker-2"] {
		t.Fatalf("expected worker-1 and worker-3 only, got %d: %+v", resp.Total, resp.Entries)
	}
}

func TestGetDirectory_ScopeIncludesSameTeamAcrossNamespace(t *testing.T) {
	// A peer group membership is shared across namespaces: worker-2 in team-b
	// shares the peer group, so the daemon sees it even though it is in another
	// namespace.
	own := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "shared-mesh"},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-1.team-a.svc.cluster.local:4096"},
	}
	samePeer := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-2", Namespace: "team-b"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "shared-mesh"},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: "http://worker-2.team-b.svc.cluster.local:4096"},
	}
	ownPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1-abcde",
			Namespace: "team-a",
			Labels:    map[string]string{"kubeadp.io/agent": "worker-1"},
			UID:       "pod-uid-1",
		},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		meshAuthed:     true,
		meshUsername:   "system:serviceaccount:team-a:kubeadp-agent-worker-1",
		meshAudiences:  []string{a2a.DefaultMeshAudience},
		meshPodName:    "worker-1-abcde",
		meshPodUID:     "pod-uid-1",
	}, own, samePeer, ownPod)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 2 {
		t.Fatalf("expected 2 entries (own + same peer group), got %d: %+v", resp.Total, resp.Entries)
	}
}

func TestGetDirectory_MissingTokenDenied(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	_, r := newTestDirectoryHandler(t, testDirectoryReactors{AllowAnonymous: false}, agent)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token when anonymous is off, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGetDirectory_NamespacedUserAuthz(t *testing.T) {
	agentA := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-a", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	agentB := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-b", Namespace: "team-b"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	h, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		userAuthed:     true,
		userUsername:   "viewer@example.com",
	}, agentA, agentB)
	h.clientset.(*fake.Clientset).PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		allowed := sar.Spec.ResourceAttributes != nil && sar.Spec.ResourceAttributes.Namespace == "team-a"
		return true, &authzv1.SubjectAccessReview{Status: authzv1.SubjectAccessReviewStatus{Allowed: allowed}}, nil
	})

	// Cluster-wide request without ?namespace= is forbidden for a namespaced viewer.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without ?namespace=, got %d: %s", rec.Code, rec.Body.String())
	}

	// Namespaced request with ?namespace=team-a succeeds and returns only team-a.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory?namespace=team-a", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with ?namespace=team-a, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2ADirectoryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || resp.Entries[0].Name != "worker-a" {
		t.Fatalf("expected only worker-a, got %+v", resp.Entries)
	}
}

type fakeDirectoryOIDC struct {
	cookieToken string
	username    string
	groups      []string
	err         error
}

func (f *fakeDirectoryOIDC) CookieToken(r *http.Request) (string, bool) {
	c, err := r.Cookie("kubeadp_session")
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}

func (f *fakeDirectoryOIDC) Handles(token string) bool {
	return token == f.cookieToken
}

func (f *fakeDirectoryOIDC) Authenticate(_ context.Context, _ string) (*oidc.Identity, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &oidc.Identity{Username: f.username, Groups: f.groups}, nil
}

func TestGetDirectory_OIDCSessionCookie(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	h, r := newTestDirectoryHandler(t, testDirectoryReactors{
		AllowAnonymous: false,
		sarAllowed:     true,
	}, agent)
	h.authConfig.OIDC = &fakeDirectoryOIDC{
		cookieToken: "oidc-id-token",
		username:    "oidc:alice@example.org",
		groups:      []string{"oidc:admins"},
	}

	// Allowed OIDC user via session cookie gets 200.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.AddCookie(&http.Cookie{Name: "kubeadp_session", Value: "oidc-id-token"})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for OIDC session cookie, got %d: %s", rec.Code, rec.Body.String())
	}

	// Denied OIDC user gets 403 (not 401).
	h.clientset.(*fake.Clientset).PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		return true, &authzv1.SubjectAccessReview{Status: authzv1.SubjectAccessReviewStatus{Allowed: false}}, nil
	})
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/directory", nil)
	req.AddCookie(&http.Cookie{Name: "kubeadp_session", Value: "oidc-id-token"})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for denied OIDC user, got %d: %s", rec.Code, rec.Body.String())
	}
}
