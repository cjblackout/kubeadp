// Copyright Contributors to the kubeadp project

package handlers

// run_answers_test.go records the answers of the run routes (Job, AgentSession,
// their actions, session streams, share and terminal) on this code, mirroring
// object_answers_test.go. The recorded file testdata/run_answers.golden.json is
// written once from the released code and never changed again; the orchestrator
// runs the same test on the released code and on the consolidated code and a
// difference in any answer is a defect.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
)

type runAnswer struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    any               `json:"body,omitempty"`
	RawBody string            `json:"rawBody,omitempty"`
}

type runCase struct {
	name      string
	method    string
	target    string
	body      string
	ct        string
	authOff   bool
	intercept string // "", "forbidden", "invalid", "server"
	seed      func() []client.Object
}

func runErrFor(mode string) error {
	gr := schema.GroupResource{Group: "kubeadp.io", Resource: "things"}
	switch mode {
	case "forbidden":
		return apierrors.NewForbidden(gr, "x", errors.New("denied"))
	case "invalid":
		return apierrors.NewInvalid(schema.GroupKind{Group: "kubeadp.io", Kind: "Thing"}, "x", nil)
	default:
		return apierrors.NewInternalError(errors.New("boom"))
	}
}

func runInterceptor(mode string) interceptor.Funcs {
	if mode == "" {
		return interceptor.Funcs{}
	}
	return interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return runErrFor(mode)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			return runErrFor(mode)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			return runErrFor(mode)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			return runErrFor(mode)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			return runErrFor(mode)
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			return runErrFor(mode)
		},
	}
}

// buildRunAnswersRouter wires exactly the run routes of server.go (job, agent
// session, their actions, session streams, share and terminal) onto one router,
// with the authz middleware replaced by authEnabled (the answers here exercise
// the handlers, not the authz table; "without rights" is exercised separately).
func buildRunAnswersRouter(c client.Client, clientset bool, authEnabled bool) http.Handler {
	r := chi.NewRouter()
	jobH := NewJobHandlerWithClusterDomain(c, "cluster.local")
	jobSessionH := NewJobSessionHandler(c, "cluster.local")
	jobActionH := NewJobActionHandler(c, nil, "cluster.local")
	sessionH := NewAgentSessionHandler(c, nil, "cluster.local")

	// Job
	r.Get("/api/v1/jobs", jobH.ListAll)
	r.Route("/api/v1/namespaces/{namespace}/jobs", func(r chi.Router) {
		r.Get("/", jobH.List)
		r.Post("/", jobH.Create)
		r.Get("/{name}", jobH.Get)
		r.Patch("/{name}", jobH.PatchDisplayName)
		r.Put("/{name}/access", jobH.UpdateAccess)
		r.Delete("/{name}", jobH.Delete)
		r.Post("/{name}/stop", jobH.Stop)
		r.Get("/{name}/session", jobSessionH.GetSession)
		r.Get("/{name}/session/messages", jobSessionH.GetSessionMessages)
		r.Post("/{name}/retry", jobActionH.Retry)
		r.Post("/{name}/kill", jobActionH.Kill)
		r.Post("/{name}/commit", jobActionH.Commit)
		r.Post("/{name}/discard", jobActionH.Discard)
		r.Post("/{name}/clean", jobActionH.Clean)
		r.Post("/{name}/review", jobActionH.Review)
		r.Post("/{name}/message", jobActionH.Message)
		r.Post("/{name}/interrupt", jobActionH.Interrupt)
		r.Post("/{name}/pause", jobActionH.Pause)
		r.Post("/{name}/compact", jobActionH.Compact)
		r.Post("/{name}/fork", jobActionH.Fork)
		r.Post("/{name}/revert", jobActionH.Revert)
		r.Post("/{name}/resume", jobActionH.Resume)
		r.Post("/{name}/unrevert", jobActionH.Unrevert)
		r.Post("/{name}/quota-override", jobActionH.QuotaOverride)
		r.Get("/{name}/quota-override/right", jobActionH.QuotaOverrideRight)
		r.Get("/{name}/export", jobActionH.Export)
		r.Get("/{name}/diff", jobActionH.Diff)
		r.Get("/{name}/files", jobActionH.Files)
		r.Get("/{name}/cat", jobActionH.Cat)
		r.Get("/{name}/job-log", jobActionH.Log)
		r.Get("/{name}/report", jobActionH.Report)
		r.Get("/{name}/events", jobActionH.Events)
		r.Get("/{name}/todo", jobActionH.Todo)
		r.Get("/{name}/permissions", jobActionH.Permissions)
	})

	// AgentSession
	r.Get("/api/v1/agentsessions", sessionH.ListAll)
	r.Route("/api/v1/namespaces/{namespace}/agentsessions", func(r chi.Router) {
		r.Get("/", sessionH.List)
		r.Post("/", sessionH.Create)
		r.Get("/{name}", sessionH.Get)
		r.Patch("/{name}", sessionH.Patch)
		r.Put("/{name}/access", sessionH.UpdateAccess)
		r.Delete("/{name}", sessionH.Delete)
		r.Post("/{name}/start", sessionH.Start)
		r.Post("/{name}/stop", sessionH.Stop)
		r.Post("/{name}/restart", sessionH.Restart)
		r.Get("/{name}/log", sessionH.Log)
		r.Get("/{name}/files", sessionH.Files)
		r.Get("/{name}/cat", sessionH.Cat)
		r.Post("/{name}/message", sessionH.Message)
		r.Get("/{name}/terminal", sessionH.ServeSessionTerminal)
		r.Get("/{name}/share", sessionH.GetShare)
		r.Post("/{name}/share", sessionH.UpdateShare)
		r.Delete("/{name}/share", sessionH.DeleteShare)
	})
	return r
}

func runSeed() []client.Object {
	ts := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	return []client.Object{
		&kubeadpv1alpha1.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.ProjectSpec{DisplayName: "Project One"},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "ag-1", Namespace: "ns-a", Generation: 3, CreationTimestamp: ts},
			Spec: kubeadpv1alpha1.AgentSpec{
				Projects: []kubeadpv1alpha1.ProjectReference{{Name: "proj-1"}},
			},
			Status: kubeadpv1alpha1.AgentStatus{},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      controller.KubeadpSecretNameFor(&kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "ag-1", Namespace: "ns-a"}}),
				Namespace: "ns-a",
			},
			Data: map[string][]byte{controller.KubeadpAPITokenKey: []byte("token-123")},
		},
		&kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec: kubeadpv1alpha1.JobSpec{
				DisplayName: "Job One",
				AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "ag-1"},
				Project:     "proj-1",
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{JobID: "job-1", Worker: &kubeadpv1alpha1.WorkerJobStatus{}},
		},
		&kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "sess-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec: kubeadpv1alpha1.AgentSessionSpec{
				AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "ag-1"},
				Project:  "proj-1",
			},
		},
	}
}

func runAnswerCases() []runCase {
	const (
		jobs = "/api/v1/namespaces/ns-a/jobs"
		sess = "/api/v1/namespaces/ns-a/agentsessions"
	)
	return []runCase{
		// Job CRUD
		{name: "job/list_all/ok", method: "GET", target: "/api/v1/jobs"},
		{name: "job/list_all/server", method: "GET", target: "/api/v1/jobs", intercept: "server"},
		{name: "job/list/ok", method: "GET", target: jobs},
		{name: "job/list/bad_filter", method: "GET", target: jobs + "?limit=abc"},
		{name: "job/get/ok", method: "GET", target: jobs + "/job-1"},
		{name: "job/get/missing", method: "GET", target: jobs + "/nope"},
		{name: "job/get/forbidden", method: "GET", target: jobs + "/job-1", intercept: "forbidden"},
		{name: "job/create/ok", method: "POST", target: jobs, body: `{"description":"d","agentRef":{"name":"ag-1"},"project":"proj-1","displayName":"Job Two","model":"m1"}`},
		{name: "job/create/no_description", method: "POST", target: jobs, body: `{"agentRef":{"name":"ag-1"},"project":"proj-1","displayName":"Job Two","model":"m1"}`},
		{name: "job/create/bad_body", method: "POST", target: jobs, body: `{bad`},
		{name: "job/patch/ok", method: "PATCH", target: jobs + "/job-1", body: `{"spec":{"displayName":"Renamed"}}`},
		{name: "job/patch/finished", method: "PATCH", target: jobs + "/job-1", body: `{"spec":{"displayName":"Renamed"}}`, seed: func() []client.Object {
			o := runSeed()
			o[3].(*kubeadpv1alpha1.Job).Status.Phase = "succeeded"
			return o
		}},
		{name: "job/access/ok", method: "PUT", target: jobs + "/job-1/access", body: `{"generation":2,"access":{"roles":[{"kind":"ClusterRole","name":"view"}]}}`},
		{name: "job/access/conflict", method: "PUT", target: jobs + "/job-1/access", body: `{"generation":1,"access":{"roles":[{"kind":"ClusterRole","name":"view"}]}}`},
		{name: "job/access/missing_generation", method: "PUT", target: jobs + "/job-1/access", body: `{"access":{"roles":[{"kind":"ClusterRole","name":"view"}]}}`},
		{name: "job/delete/ok", method: "DELETE", target: jobs + "/job-1"},
		{name: "job/delete/missing", method: "DELETE", target: jobs + "/nope"},
		{name: "job/stop/ok", method: "POST", target: jobs + "/job-1/stop"},

		// Job actions (worker resolution fails deterministically without a live agent)
		{name: "job/retry/no_worker", method: "POST", target: jobs + "/job-1/retry", body: `{"prompt":"p"}`},
		{name: "job/retry/bad_body", method: "POST", target: jobs + "/job-1/retry", body: `{bad`},
		{name: "job/kill/no_worker", method: "POST", target: jobs + "/job-1/kill"},
		{name: "job/commit/no_worker", method: "POST", target: jobs + "/job-1/commit", body: `{"message":"m"}`},
		{name: "job/discard/no_files", method: "POST", target: jobs + "/job-1/discard", body: `{}`},
		{name: "job/message/no_text", method: "POST", target: jobs + "/job-1/message", body: `{}`},
		{name: "job/pause/resume", method: "POST", target: jobs + "/job-1/pause", body: `{"paused":false}`},
		{name: "job/quota/ok", method: "POST", target: jobs + "/job-1/quota-override"},
		{name: "job/quota_right/anonymous", method: "GET", target: jobs + "/job-1/quota-override/right"},
		{name: "job/todo/no_worker", method: "GET", target: jobs + "/job-1/todo"},
		{name: "job/diff/no_worker", method: "GET", target: jobs + "/job-1/diff"},
		{name: "job/log/no_worker", method: "GET", target: jobs + "/job-1/job-log"},
		{name: "job/export/bad_format", method: "GET", target: jobs + "/job-1/export?format=zip"},
		{name: "job/events/no_worker", method: "GET", target: jobs + "/job-1/events"},

		// Job session
		{name: "job/session/no_worker", method: "GET", target: jobs + "/job-1/session"},
		{name: "job/session/messages", method: "GET", target: jobs + "/job-1/session/messages"},

		// AgentSession CRUD
		{name: "sess/list_all/ok", method: "GET", target: "/api/v1/agentsessions"},
		{name: "sess/list/ok", method: "GET", target: sess},
		{name: "sess/get/ok", method: "GET", target: sess + "/sess-1"},
		{name: "sess/get/missing", method: "GET", target: sess + "/nope"},
		{name: "sess/create/ok", method: "POST", target: sess, body: `{"name":"s2","agentName":"ag-1","project":"proj-1","model":"m1"}`},
		{name: "sess/create/no_name", method: "POST", target: sess, body: `{"agentName":"ag-1","project":"proj-1","model":"m1"}`},
		{name: "sess/create/no_agent", method: "POST", target: sess, body: `{"name":"s3","project":"proj-1","model":"m1"}`},
		{name: "sess/create/bad_body", method: "POST", target: sess, body: `{bad`},
		{name: "sess/patch/ok", method: "PATCH", target: sess + "/sess-1", body: `{"spec":{"model":"m2"}}`},
		{name: "sess/access/ok", method: "PUT", target: sess + "/sess-1/access", body: `{"generation":2,"access":{"roles":[{"kind":"ClusterRole","name":"view"}]}}`},
		{name: "sess/access/conflict", method: "PUT", target: sess + "/sess-1/access", body: `{"generation":1,"access":{"roles":[{"kind":"ClusterRole","name":"view"}]}}`},
		{name: "sess/delete/ok", method: "DELETE", target: sess + "/sess-1"},
		{name: "sess/start/no_worker", method: "POST", target: sess + "/sess-1/start"},
		{name: "sess/message/no_text", method: "POST", target: sess + "/sess-1/message", body: `{}`},
		{name: "sess/log/no_worker", method: "GET", target: sess + "/sess-1/log"},
		{name: "sess/files/no_worker", method: "GET", target: sess + "/sess-1/files"},
		{name: "sess/terminal/bad_mode", method: "GET", target: sess + "/sess-1/terminal?mode=x"},
		{name: "sess/share/get", method: "GET", target: sess + "/sess-1/share"},
		{name: "sess/share/update", method: "POST", target: sess + "/sess-1/share", body: `{"enabled":true}`},
		{name: "sess/share/update_bad_ip", method: "POST", target: sess + "/sess-1/share", body: `{"enabled":true,"allowedIPs":["not-an-ip"]}`},
		{name: "sess/share/delete", method: "DELETE", target: sess + "/sess-1/share"},
	}
}

func recordRunAnswers(t *testing.T) map[string]runAnswer {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	out := map[string]runAnswer{}
	for _, tc := range runAnswerCases() {
		objs := runSeed()
		if tc.seed != nil {
			objs = tc.seed()
		}
		b := clientfake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
		if tc.intercept != "" {
			b = b.WithInterceptorFuncs(runInterceptor(tc.intercept))
		}
		router := buildRunAnswersRouter(b.Build(), false, !tc.authOff)
		req := httptest.NewRequest(tc.method, tc.target, bytes.NewBufferString(tc.body))
		ct := tc.ct
		if ct == "" {
			ct = "application/json"
		}
		req.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		ans := runAnswer{Status: w.Code}
		if hct := w.Header().Get("Content-Type"); hct != "" {
			ans.Headers = map[string]string{"Content-Type": hct}
		}
		raw := strings.TrimSpace(w.Body.String())
		if raw != "" {
			var parsed any
			if json.Unmarshal([]byte(raw), &parsed) == nil {
				ans.Body = canonicalizeActionIDs(parsed)
			} else {
				ans.RawBody = raw
			}
		}
		out[tc.name] = ans
	}
	return out
}

// canonicalizeActionIDs rewrites actionId values of the form "<type>-<unixnano>"
// (used by the run actions to keep each recorded request unique) to "<type>-0"
// so the recorded answers are reproducible. The action type is the meaningful
// part of the answer; the timestamp is wall-clock noise.
func canonicalizeActionIDs(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if k == "actionId" {
				if s, ok := val.(string); ok {
					if i := strings.LastIndexByte(s, '-'); i >= 0 {
						t[k] = s[:i] + "-0"
					}
				}
				continue
			}
			t[k] = canonicalizeActionIDs(val)
		}
		return t
	case []any:
		for i := range t {
			t[i] = canonicalizeActionIDs(t[i])
		}
		return t
	default:
		return v
	}
}

func TestRunAnswersGolden(t *testing.T) {
	got := recordRunAnswers(t)
	goldenPath := filepath.Join("testdata", "run_answers.golden.json")
	if os.Getenv("RECORD_ANSWERS") == "1" {
		data, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		t.Logf("=== GOLDEN_START ===\n%s\n=== GOLDEN_END ===", string(data))
		return
	}
	wantBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		if os.IsNotExist(err) {
			data, _ := json.MarshalIndent(got, "", "  ")
			t.Fatalf("golden file %s missing; record from main:\n=== GOLDEN_START ===\n%s\n=== GOLDEN_END ===", goldenPath, string(data))
		}
		t.Fatalf("read golden: %v", err)
	}
	var want map[string]runAnswer
	if err := json.Unmarshal(wantBytes, &want); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		wb, _ := json.Marshal(want[k])
		gb, _ := json.Marshal(got[k])
		if string(wb) != string(gb) {
			t.Errorf("%s:\n  want: %s\n  got:  %s", k, wb, gb)
		}
	}
}
