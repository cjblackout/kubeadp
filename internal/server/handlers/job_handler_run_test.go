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
	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// runStartObjects seeds the mesh objects an A2APolicy needs to compile a session
// run principal that may start jobs on a worker, plus the worker the created Job
// runs on. grantJobsStart controls whether an allow rule for jobs:start is
// present.
func runStartObjects(grantJobsStart bool) []runtime.Object {
	objs := []runtime.Object{
		&kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "team-o", Namespace: "ns"}},
		&kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "team-w", Namespace: "ns"}},
		// The orchestrator the session runs on.
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-o"},
			},
		},
		// The worker the created Job runs on.
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef:  &kubeadpv1alpha1.TeamReference{Name: "team-w"},
				Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			},
		},
		// The session run that starts the Job.
		&kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "sess", Namespace: "ns"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"}},
		},
		// The presenting pod belongs to the session's hosting Agent.
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "orch-pod",
				Namespace: "ns",
				UID:       "orch-pod-uid",
				Labels:    map[string]string{"kubeadp.io/agent": "orch"},
			},
		},
	}
	if grantJobsStart {
		objs = append(objs, &kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-start", Namespace: "ns"},
			Spec: kubeadpv1alpha1.A2APolicySpec{
				Rules: []kubeadpv1alpha1.A2APolicyRule{
					{
						Name:    "orch-start",
						Effect:  kubeadpv1alpha1.A2APolicyEffectAllow,
						From:    &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-o"},
						To:      &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-w"},
						Actions: []kubeadpv1alpha1.A2APolicyAction{kubeadpv1alpha1.A2APolicyAction(a2a.ActionJobsStart)},
					},
				},
			},
		})
	}
	return objs
}

// newRunStartFixture returns a JobHandler wired like production (mesh clientset
// and policy store) and the underlying fake controller-runtime client used to
// read back created Jobs.
func newRunStartFixture(t *testing.T, grantJobsStart, sarAllowed bool) (*JobHandler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadp scheme: %v", err)
	}
	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(runStartObjects(grantJobsStart)...).Build()

	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status = authzv1.SubjectAccessReviewStatus{Allowed: sarAllowed}
		return true, sar, nil
	})

	store := a2a.NewBundleStore()
	h := NewJobHandlerWithClusterDomain(cr, "cluster.local").WithMesh(cs, store, cr)
	return h, cr
}

// sessionRunPrincipal is the run principal a session "sess" on the orchestrator
// resolves to (see a2a_auth.go resolveMeshRun).
func sessionRunPrincipal() *a2a.Principal {
	return &a2a.Principal{
		Name:           "sess",
		Namespace:      "ns",
		Kind:           a2a.PrincipalKindSession,
		Agent:          "orch",
		Team:           "team-o",
		ServiceAccount: a2a.SessionSAName("sess"),
	}
}

func doRunCreateInNamespace(t *testing.T, h *JobHandler, namespace string, principal *a2a.Principal, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/"+namespace+"/jobs/", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", namespace)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	req = req.WithContext(WithMeshRun(req.Context(), principal))
	rr := httptest.NewRecorder()
	h.Create(rr, req)
	return rr
}

func doRunCreate(t *testing.T, h *JobHandler, principal *a2a.Principal, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doRunCreateInNamespace(t, h, "ns", principal, body)
}

func createdJobs(t *testing.T, cr client.Client) []kubeadpv1alpha1.Job {
	t.Helper()
	var jobs kubeadpv1alpha1.JobList
	if err := cr.List(context.Background(), &jobs); err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	return jobs.Items
}

type apiError struct {
	Error string `json:"error"`
}

func TestCreate_BySession_RecordsStarter(t *testing.T) {
	h, cr := newRunStartFixture(t, true, true)
	rr := doRunCreate(t, h, sessionRunPrincipal(), `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"}}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", rr.Code, rr.Body.String())
	}
	jobs := createdJobs(t, cr)
	if len(jobs) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs))
	}
	got := jobs[0]
	if got.Labels["kubeadp.io/origin"] != "sess" {
		t.Errorf("origin label = %q, want sess", got.Labels["kubeadp.io/origin"])
	}
	if got.Labels["kubeadp.io/origin-session"] != "sess" {
		t.Errorf("origin-session label = %q, want sess", got.Labels["kubeadp.io/origin-session"])
	}
	if got.Spec.AgentRef == nil || got.Spec.AgentRef.Name != "worker" {
		t.Errorf("created job agentRef = %v, want worker", got.Spec.AgentRef)
	}
}

func TestCreate_BySession_MissingPolicyDenied(t *testing.T) {
	h, cr := newRunStartFixture(t, false, true)
	rr := doRunCreate(t, h, sessionRunPrincipal(), `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"}}`)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	var er apiError
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil || !strings.Contains(er.Error, "jobs:start") {
		t.Fatalf("body = %s, want missing jobs:start", rr.Body.String())
	}
	if n := len(createdJobs(t, cr)); n != 0 {
		t.Fatalf("created %d jobs, want 0", n)
	}
}

func TestCreate_BySession_MissingSARDenied(t *testing.T) {
	h, cr := newRunStartFixture(t, true, false)
	rr := doRunCreate(t, h, sessionRunPrincipal(), `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"}}`)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	var er apiError
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil || !strings.Contains(er.Error, "create on jobs") {
		t.Fatalf("body = %s, want missing create on jobs", rr.Body.String())
	}
	if n := len(createdJobs(t, cr)); n != 0 {
		t.Fatalf("created %d jobs, want 0", n)
	}
}

func TestCreate_BySession_ForgedStarterIgnored(t *testing.T) {
	h, cr := newRunStartFixture(t, true, true)
	// The request tries to claim a different origin; the labels must still name
	// the authenticated run.
	rr := doRunCreate(t, h, sessionRunPrincipal(), `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"annotations":{"kubeadp.io/origin":"forged","kubeadp.io/origin-session":"forged"}}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", rr.Code, rr.Body.String())
	}
	jobs := createdJobs(t, cr)
	if len(jobs) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs))
	}
	if jobs[0].Labels["kubeadp.io/origin"] != "sess" {
		t.Errorf("origin label = %q, want sess (forged starter must be ignored)", jobs[0].Labels["kubeadp.io/origin"])
	}
}

func TestStampRunOrigin_InvalidLabelValueRejected(t *testing.T) {
	run := &a2a.Principal{Name: "has/slash", Kind: a2a.PrincipalKindSession}
	job := &kubeadpv1alpha1.Job{}
	rr := httptest.NewRecorder()
	if stampRunOrigin(rr, job, run) {
		t.Fatal("stampRunOrigin returned true for an invalid label value")
	}
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}

func TestResolveMeshRun_ReturnsSessionPrincipal(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(runStartObjects(true)...).Build()

	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		tr.Status = authv1.TokenReviewStatus{
			Authenticated: true,
			User: authv1.UserInfo{
				Username: "system:serviceaccount:ns:" + a2a.SessionSAName("sess"),
				Extra: map[string]authv1.ExtraValue{
					"authentication.kubernetes.io/pod-name": {"orch-pod"},
					"authentication.kubernetes.io/pod-uid":  {"orch-pod-uid"},
				},
			},
			Audiences: []string{a2a.DefaultMeshAudience},
		}
		return true, tr, nil
	})

	store := a2a.NewBundleStore()
	p, status, err := resolveMeshRun(context.Background(), cr, cs, func(ctx context.Context) (*a2a.PolicyBundle, error) {
		bundle, _, _, err := store.Snapshot(ctx, cr, time.Now())
		return bundle, err
	}, "mesh-token")
	if err != nil {
		t.Fatalf("resolveMeshRun: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if p == nil || p.Kind != a2a.PrincipalKindSession || p.Name != "sess" || p.Agent != "orch" {
		t.Fatalf("principal = %+v, want session sess on orch", p)
	}
}

func TestResolveMeshRun_BrokenPolicyStoreAllowsUserToken(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).Build()

	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		// A regular user token fails the mesh-audience TokenReview.
		tr.Status = authv1.TokenReviewStatus{Authenticated: false}
		return true, tr, nil
	})

	snapshotCalled := false
	p, status, err := resolveMeshRun(context.Background(), cr, cs, func(ctx context.Context) (*a2a.PolicyBundle, error) {
		snapshotCalled = true
		return nil, context.DeadlineExceeded
	}, "user-token")
	if err != nil {
		t.Fatalf("resolveMeshRun returned error for user token with broken policy store: %v", err)
	}
	if status != 0 || p != nil {
		t.Fatalf("got (%+v, %d), want (nil, 0)", p, status)
	}
	if snapshotCalled {
		t.Fatal("policy snapshot must not be loaded for a non-mesh token")
	}
}

// The access token inside a run has the audience of the API server. It resolves
// to the run, so the policy and the origin labels apply; any other account goes
// on as a user, and the account of a run that is gone is refused.
func TestResolveMeshRun_AccessTokenOfARun(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(runStartObjects(true)...).Build()
	store := a2a.NewBundleStore()

	for _, tc := range []struct {
		name, account string
		wantStatus    int
		wantRun       string
	}{
		{"session", a2a.SessionSAName("sess"), http.StatusOK, "sess"},
		{"session that is gone", a2a.SessionSAName("gone"), http.StatusForbidden, ""},
		{"any other account", "deployer", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset()
			cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
				tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
				if len(tr.Spec.Audiences) == 0 {
					tr.Status = authv1.TokenReviewStatus{
						Authenticated: true,
						User:          authv1.UserInfo{Username: "system:serviceaccount:ns:" + tc.account},
						Audiences:     []string{"https://kubernetes.default.svc"},
					}
				}
				return true, tr, nil
			})
			p, status, err := resolveMeshRun(context.Background(), cr, cs, func(ctx context.Context) (*a2a.PolicyBundle, error) {
				bundle, _, _, err := store.Snapshot(ctx, cr, time.Now())
				return bundle, err
			}, "access-token")
			if err != nil {
				t.Fatalf("resolveMeshRun: %v", err)
			}
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", status, tc.wantStatus)
			}
			if got := p != nil; got != (tc.wantRun != "") || got && p.Name != tc.wantRun {
				t.Fatalf("principal = %+v, want %q", p, tc.wantRun)
			}
		})
	}
}

func TestCreate_BySession_OtherNamespaceDenied(t *testing.T) {
	h, cr := newRunStartFixture(t, true, true)
	rr := doRunCreateInNamespace(t, h, "other-ns", sessionRunPrincipal(), `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"}}`)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	if n := len(createdJobs(t, cr)); n != 0 {
		t.Fatalf("created %d jobs, want 0", n)
	}
}

func TestCreate_BySession_RestrictedOptionsDenied(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"sandbox off", `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"sandbox":false}`},
		{"addDirs", `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"addDirs":["/etc"]}`},
		{"fromWorktree", `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"fromWorktree":"other-wt"}`},
		{"proxy", `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"proxy":"http://proxy.example.org:8080"}`},
		{"fromPatch configMapKeyRef", `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"fromPatch":{"configMapKeyRef":{"name":"secret-cm","key":"p"}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, cr := newRunStartFixture(t, true, true)
			rr := doRunCreate(t, h, sessionRunPrincipal(), tc.body)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rr.Code, rr.Body.String())
			}
			if n := len(createdJobs(t, cr)); n != 0 {
				t.Fatalf("created %d jobs, want 0", n)
			}
		})
	}
}

func TestCreate_BySession_Contexts(t *testing.T) {
	t.Run("text context allowed", func(t *testing.T) {
		h, cr := newRunStartFixture(t, true, true)
		body := `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"contexts":[{"name":"note","type":"Text","text":"hello"}]}`
		rr := doRunCreate(t, h, sessionRunPrincipal(), body)
		if rr.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body = %s", rr.Code, rr.Body.String())
		}
		if n := len(createdJobs(t, cr)); n != 1 {
			t.Fatalf("created %d jobs, want 1", n)
		}
	})

	for _, tc := range []struct {
		name      string
		wantInErr string
		body      string
	}{
		{
			name:      "configmap context denied without SAR",
			wantInErr: "secret-cm-ctx",
			body:      `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"contexts":[{"name":"secret-cm-ctx","type":"ConfigMap","configMap":{"name":"other-cm"}}]}`,
		},
		{
			name:      "git context with secretRef denied",
			wantInErr: "priv-git-ctx",
			body:      `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"contexts":[{"name":"priv-git-ctx","type":"Git","git":{"repository":"https://example.org/repo.git","secretRef":{"name":"git-cred"}}}]}`,
		},
		{
			name:      "url context denied",
			wantInErr: "ext-url-ctx",
			body:      `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"contexts":[{"name":"ext-url-ctx","type":"URL","url":{"source":"https://example.org/data"}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = kubeadpv1alpha1.AddToScheme(scheme)
			cr := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(runStartObjects(true)...).Build()

			cs := fake.NewSimpleClientset()
			cs.PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
				sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
				// Allow job create; deny configmap get.
				allowed := sar.Spec.ResourceAttributes != nil && sar.Spec.ResourceAttributes.Resource == "jobs"
				sar.Status = authzv1.SubjectAccessReviewStatus{Allowed: allowed}
				return true, sar, nil
			})

			h := NewJobHandlerWithClusterDomain(cr, "cluster.local").WithMesh(cs, a2a.NewBundleStore(), cr)
			rr := doRunCreate(t, h, sessionRunPrincipal(), tc.body)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rr.Code, rr.Body.String())
			}
			var er apiError
			if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil || !strings.Contains(er.Error, tc.wantInErr) {
				t.Fatalf("body = %s, want context name %q", rr.Body.String(), tc.wantInErr)
			}
			if n := len(createdJobs(t, cr)); n != 0 {
				t.Fatalf("created %d jobs, want 0", n)
			}
		})
	}

	t.Run("configmap context allowed when SAR grants get", func(t *testing.T) {
		h, cr := newRunStartFixture(t, true, true)
		body := `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"contexts":[{"name":"allowed-cm","type":"ConfigMap","configMap":{"name":"shared-cm"}}]}`
		rr := doRunCreate(t, h, sessionRunPrincipal(), body)
		if rr.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body = %s", rr.Code, rr.Body.String())
		}
		if n := len(createdJobs(t, cr)); n != 1 {
			t.Fatalf("created %d jobs, want 1", n)
		}
	})

	t.Run("git context matching starter job allowed", func(t *testing.T) {
		scheme := runtime.NewScheme()
		_ = corev1.AddToScheme(scheme)
		_ = kubeadpv1alpha1.AddToScheme(scheme)
		gitCtx := kubeadpv1alpha1.ContextItem{
			Name: "starter-git",
			Type: kubeadpv1alpha1.ContextTypeGit,
			Git: &kubeadpv1alpha1.GitContext{
				Repository: "https://example.org/repo.git",
				SecretRef:  &kubeadpv1alpha1.GitSecretReference{Name: "git-cred"},
			},
		}
		objs := append(runStartObjects(true), &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "ns"},
			Spec: kubeadpv1alpha1.JobSpec{
				AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch"},
				Contexts: []kubeadpv1alpha1.ContextItem{gitCtx},
			},
		})
		cr := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
		cs := fake.NewSimpleClientset()
		cs.PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
			sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
			sar.Status = authzv1.SubjectAccessReviewStatus{Allowed: true}
			return true, sar, nil
		})
		h := NewJobHandlerWithClusterDomain(cr, "cluster.local").WithMesh(cs, a2a.NewBundleStore(), cr)
		principal := &a2a.Principal{
			Name:           "parent-job",
			Namespace:      "ns",
			Kind:           a2a.PrincipalKindJob,
			Agent:          "orch",
			Team:           "team-o",
			ServiceAccount: a2a.JobSAName("parent-job"),
		}
		body := `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"contexts":[{"name":"starter-git","type":"Git","git":{"repository":"https://example.org/repo.git","secretRef":{"name":"git-cred"}}}]}`
		rr := doRunCreate(t, h, principal, body)
		if rr.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body = %s", rr.Code, rr.Body.String())
		}
	})
}

func TestCreate_BySession_RunSettingsOutsideStarterDenied(t *testing.T) {
	// The starter session "sess" of the fixture declares no grants, skills, MCP
	// servers or instructions, so a run may not add them to a new Job.
	h, cr := newRunStartFixture(t, true, true)
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "grants",
			body: `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"grants":{"roPaths":["/etc"]}}`,
			want: "cannot grant paths or environment variables",
		},
		{
			name: "skills",
			body: `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"skills":[{"name":"sk","git":{"repository":"https://example.com/skills.git"}}]}`,
			want: "cannot add a skill its starter did not have",
		},
		{
			name: "mcpServers",
			body: `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"mcpServers":[{"name":"fs","package":"server-filesystem"}]}`,
			want: "cannot add an MCP server its starter did not have",
		},
		{
			name: "instructions",
			body: `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},"instructions":{"name":"cm","key":"instructions.md"}}`,
			want: "instruction ConfigMaps its starter did not have",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			rr := doRunCreate(t, h, sessionRunPrincipal(), tt.body)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rr.Code, rr.Body.String())
			}
			var er apiError
			if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil || !strings.Contains(er.Error, tt.want) {
				t.Fatalf("body = %s, want %q", rr.Body.String(), tt.want)
			}
			if n := len(createdJobs(t, cr)); n != 0 {
				t.Fatalf("created %d jobs, want 0", n)
			}
		})
	}
}

func TestCreate_BySession_RunSettingsWithinStarterAllowed(t *testing.T) {
	// A run may reuse exactly the run settings its starter declared; the new
	// Job stores them.
	h, cr := newRunStartFixture(t, true, true)
	var sess kubeadpv1alpha1.AgentSession
	if err := cr.Get(context.Background(), client.ObjectKey{Namespace: "ns", Name: "sess"}, &sess); err != nil {
		t.Fatalf("get starter session: %v", err)
	}
	sess.Spec.Grants = &kubeadpv1alpha1.SessionGrants{ROPaths: []string{"/opt/tools"}}
	sess.Spec.Skills = []kubeadpv1alpha1.SkillSource{
		{Name: "sk", Git: &kubeadpv1alpha1.GitSkillSource{Repository: "https://example.com/skills.git"}},
	}
	sess.Spec.MCPServers = []kubeadpv1alpha1.MCPServerSpec{
		{Name: "fs", Package: "server-filesystem"},
	}
	sess.Spec.Instructions = &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "cm"}, Key: "instructions.md"}
	if err := cr.Update(context.Background(), &sess); err != nil {
		t.Fatalf("update starter session: %v", err)
	}

	body := `{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"},` +
		`"grants":{"roPaths":["/opt/tools"]},` +
		`"skills":[{"name":"sk","git":{"repository":"https://example.com/skills.git"}}],` +
		`"mcpServers":[{"name":"fs","package":"server-filesystem"}],` +
		`"instructions":{"name":"cm","key":"instructions.md"}}`
	rr := doRunCreate(t, h, sessionRunPrincipal(), body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", rr.Code, rr.Body.String())
	}
	jobs := createdJobs(t, cr)
	if len(jobs) != 1 {
		t.Fatalf("created %d jobs, want 1", len(jobs))
	}
	got := jobs[0]
	if got.Spec.Grants == nil || len(got.Spec.Grants.ROPaths) != 1 || got.Spec.Grants.ROPaths[0] != "/opt/tools" {
		t.Errorf("grants = %v, want the starter grants", got.Spec.Grants)
	}
	if len(got.Spec.Skills) != 1 || got.Spec.Skills[0].Name != "sk" {
		t.Errorf("skills = %v, want the starter skill", got.Spec.Skills)
	}
	if len(got.Spec.MCPServers) != 1 || got.Spec.MCPServers[0].Package != "server-filesystem" {
		t.Errorf("mcpServers = %v, want the starter MCP server", got.Spec.MCPServers)
	}
	if got.Spec.Instructions == nil || got.Spec.Instructions.Name != "cm" || got.Spec.Instructions.Key != "instructions.md" {
		t.Errorf("instructions = %v, want cm/instructions.md", got.Spec.Instructions)
	}
}
