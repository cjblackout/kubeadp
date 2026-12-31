// Copyright Contributors to the kubeadp project

package handlers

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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

type recordedAnswer struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    any               `json:"body,omitempty"`
	RawBody string            `json:"rawBody,omitempty"`
}

type answerCase struct {
	name      string
	method    string
	target    string
	body      string
	ct        string
	authOff   bool
	intercept string // "", "forbidden", "invalid", "server"
	seed      func() []client.Object
}

func makeInterceptor(mode string) interceptor.Funcs {
	if mode == "" {
		return interceptor.Funcs{}
	}
	errFor := func() error {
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
	return interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return errFor()
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			return errFor()
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			return errFor()
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			return errFor()
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			return errFor()
		},
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			return errFor()
		},
	}
}

func buildAnswersRouter(c client.Client, authEnabled bool) http.Handler {
	agentH := NewAgentHandler(c)
	tmplH := NewAgentTemplateHandler(c)
	cronH := NewCronJobHandler(c)
	projH := NewProjectHandler(c, "cluster.local")
	teamH := NewTeamHandler(c)
	a2aH := NewA2APoliciesHandler(c, authEnabled)
	cfgH := NewConfigHandler(c)

	r := chi.NewRouter()
	r.Get("/api/v1/agents", agentH.ListAll)
	r.Route("/api/v1/namespaces/{namespace}/agents", func(r chi.Router) {
		r.Get("/", agentH.List)
		r.Post("/", agentH.Create)
		r.Get("/{name}", agentH.Get)
		r.Put("/{name}", agentH.Update)
		r.Patch("/{name}", agentH.Patch)
		r.Delete("/{name}", agentH.Delete)
		r.Post("/{name}/suspend", agentH.Suspend)
		r.Post("/{name}/resume", agentH.Resume)
	})

	r.Get("/api/v1/agenttemplates", tmplH.ListAll)
	r.Route("/api/v1/namespaces/{namespace}/agenttemplates", func(r chi.Router) {
		r.Get("/", tmplH.List)
		r.Post("/", tmplH.Create)
		r.Get("/{name}", tmplH.Get)
		r.Put("/{name}", tmplH.Update)
		r.Patch("/{name}", tmplH.Patch)
		r.Delete("/{name}", tmplH.Delete)
	})

	r.Get("/api/v1/cronjobs", cronH.ListAll)
	r.Route("/api/v1/namespaces/{namespace}/cronjobs", func(r chi.Router) {
		r.Get("/", cronH.List)
		r.Post("/", cronH.Create)
		r.Get("/{name}", cronH.Get)
		r.Put("/{name}", cronH.Update)
		r.Patch("/{name}", cronH.Patch)
		r.Delete("/{name}", cronH.Delete)
		r.Post("/{name}/suspend", cronH.Suspend)
		r.Post("/{name}/resume", cronH.Resume)
	})

	r.Route("/api/v1/namespaces/{namespace}/projects", func(r chi.Router) {
		r.Get("/", projH.List)
		r.Post("/", projH.Create)
		r.Get("/{name}", projH.Get)
		r.Put("/{name}", projH.Update)
		r.Patch("/{name}", projH.Patch)
		r.Delete("/{name}", projH.Delete)
	})

	r.Route("/api/v1/namespaces/{namespace}/teams", func(r chi.Router) {
		r.Get("/", teamH.List)
		r.Post("/", teamH.Create)
		r.Get("/{group}", teamH.Get)
		r.Put("/{group}", teamH.Update)
		r.Delete("/{group}", teamH.Delete)
	})

	r.Route("/api/v1/namespaces/{namespace}/a2apolicies", func(r chi.Router) {
		r.Get("/", a2aH.List)
		r.Post("/", a2aH.Create)
		r.Get("/{name}", a2aH.Get)
		r.Put("/{name}", a2aH.Update)
		r.Delete("/{name}", a2aH.Delete)
	})

	r.Get("/api/v1/config", cfgH.Get)
	r.Put("/api/v1/config", cfgH.Update)
	r.Patch("/api/v1/config", cfgH.Patch)
	return r
}

func baseSeed() []client.Object {
	ts := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	suspendFalse := false
	return []client.Object{
		&kubeadpv1alpha1.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.ProjectSpec{DisplayName: "Project One"},
		},
		&kubeadpv1alpha1.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj-free", Namespace: "ns-a", Generation: 1, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.ProjectSpec{DisplayName: "Free Project"},
		},
		&kubeadpv1alpha1.Team{
			ObjectMeta: metav1.ObjectMeta{Name: "team-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.TeamSpec{DisplayName: "Team One"},
		},
		&kubeadpv1alpha1.Team{
			ObjectMeta: metav1.ObjectMeta{Name: "team-free", Namespace: "ns-a", Generation: 1, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.TeamSpec{DisplayName: "Free Team"},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "ag-1", Namespace: "ns-a", Generation: 3, CreationTimestamp: ts},
			Spec: kubeadpv1alpha1.AgentSpec{
				Projects: []kubeadpv1alpha1.ProjectReference{{Name: "proj-1"}},
				TeamRef:  &kubeadpv1alpha1.TeamReference{Name: "team-1"},
			},
		},
		&kubeadpv1alpha1.AgentTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: "tmpl-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.AgentTemplateSpec{WorkspaceDir: "/ws"},
		},
		&kubeadpv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{Name: "cj-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec: kubeadpv1alpha1.CronJobSpec{
				Schedule: "*/5 * * * *",
				Suspend:  &suspendFalse,
				JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "ag-1"},
						Project:  "proj-1",
					},
				},
			},
		},
		&kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "pol-1", Namespace: "ns-a", Generation: 2, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.A2APolicySpec{},
		},
		&kubeadpv1alpha1.KubeadpConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster", Generation: 2, CreationTimestamp: ts},
			Spec:       kubeadpv1alpha1.KubeadpConfigSpec{},
		},
	}
}

func objectAnswerCases() []answerCase {
	const (
		nsAgents = "/api/v1/namespaces/ns-a/agents"
		nsTmpl   = "/api/v1/namespaces/ns-a/agenttemplates"
		nsCron   = "/api/v1/namespaces/ns-a/cronjobs"
		nsProj   = "/api/v1/namespaces/ns-a/projects"
		nsTeam   = "/api/v1/namespaces/ns-a/teams"
		nsPol    = "/api/v1/namespaces/ns-a/a2apolicies"
		cfgURL   = "/api/v1/config"
	)
	return []answerCase{
		// Agent
		{name: "agent/list_all/ok", method: "GET", target: "/api/v1/agents"},
		{name: "agent/list_all/forbidden", method: "GET", target: "/api/v1/agents", intercept: "forbidden"},
		{name: "agent/list_all/server", method: "GET", target: "/api/v1/agents", intercept: "server"},
		{name: "agent/list/ok", method: "GET", target: nsAgents},
		{name: "agent/list/bad_filter", method: "GET", target: nsAgents + "?limit=abc"},
		{name: "agent/get/ok", method: "GET", target: nsAgents + "/ag-1"},
		{name: "agent/get/missing", method: "GET", target: nsAgents + "/nope"},
		{name: "agent/get/forbidden", method: "GET", target: nsAgents + "/ag-1", intercept: "forbidden"},
		{name: "agent/create/ok", method: "POST", target: nsAgents, body: `{"metadata":{"name":"ag-2"},"spec":{"projects":[{"name":"proj-1"}]}}`},
		{name: "agent/create/exists", method: "POST", target: nsAgents, body: `{"metadata":{"name":"ag-1"},"spec":{"projects":[{"name":"proj-1"}]}}`},
		{name: "agent/create/bad_body", method: "POST", target: nsAgents, body: `{bad`},
		{name: "agent/create/no_name", method: "POST", target: nsAgents, body: `{"spec":{"projects":[{"name":"proj-1"}]}}`},
		{name: "agent/create/no_project", method: "POST", target: nsAgents, body: `{"metadata":{"name":"ag-3"},"spec":{}}`},
		{name: "agent/create/invalid", method: "POST", target: nsAgents, body: `{"metadata":{"name":"ag-4"},"spec":{"projects":[{"name":"proj-1"}]}}`, intercept: "invalid"},
		{name: "agent/update/ok", method: "PUT", target: nsAgents + "/ag-1", body: `{"metadata":{"name":"ag-1","generation":3},"spec":{"projects":[{"name":"proj-1"}]}}`},
		{name: "agent/update/missing", method: "PUT", target: nsAgents + "/nope", body: `{"metadata":{"name":"nope"},"spec":{"projects":[{"name":"proj-1"}]}}`},
		{name: "agent/update/conflict", method: "PUT", target: nsAgents + "/ag-1", body: `{"metadata":{"name":"ag-1","generation":1},"spec":{"projects":[{"name":"proj-1"}]}}`},
		{name: "agent/update/bad_body", method: "PUT", target: nsAgents + "/ag-1", body: `{bad`},
		{name: "agent/patch/ok", method: "PATCH", target: nsAgents + "/ag-1", body: `{"spec":{"workspaceDir":"/new"}}`},
		{name: "agent/patch/missing", method: "PATCH", target: nsAgents + "/nope", body: `{"spec":{"workspaceDir":"/new"}}`},
		{name: "agent/patch/conflict", method: "PATCH", target: nsAgents + "/ag-1", body: `{"generation":1,"spec":{"workspaceDir":"/new"}}`},
		{name: "agent/delete/ok", method: "DELETE", target: nsAgents + "/ag-1"},
		{name: "agent/delete/missing", method: "DELETE", target: nsAgents + "/nope"},
		{name: "agent/suspend/ok", method: "POST", target: nsAgents + "/ag-1/suspend"},
		{name: "agent/resume/ok", method: "POST", target: nsAgents + "/ag-1/resume"},
		{name: "agent/suspend/missing", method: "POST", target: nsAgents + "/nope/suspend"},

		// AgentTemplate
		{name: "tmpl/list_all/ok", method: "GET", target: "/api/v1/agenttemplates"},
		{name: "tmpl/list_all/server", method: "GET", target: "/api/v1/agenttemplates", intercept: "server"},
		{name: "tmpl/list/ok", method: "GET", target: nsTmpl},
		{name: "tmpl/get/ok", method: "GET", target: nsTmpl + "/tmpl-1"},
		{name: "tmpl/get/missing", method: "GET", target: nsTmpl + "/nope"},
		{name: "tmpl/create/ok", method: "POST", target: nsTmpl, body: `{"metadata":{"name":"tmpl-2"},"spec":{"workspaceDir":"/ws"}}`},
		{name: "tmpl/create/exists", method: "POST", target: nsTmpl, body: `{"metadata":{"name":"tmpl-1"},"spec":{"workspaceDir":"/ws"}}`},
		{name: "tmpl/create/no_name", method: "POST", target: nsTmpl, body: `{"spec":{}}`},
		{name: "tmpl/create/bad_body", method: "POST", target: nsTmpl, body: `{bad`},
		{name: "tmpl/update/ok", method: "PUT", target: nsTmpl + "/tmpl-1", body: `{"metadata":{"name":"tmpl-1"},"spec":{"workspaceDir":"/ws2"}}`},
		{name: "tmpl/update/missing", method: "PUT", target: nsTmpl + "/nope", body: `{"metadata":{"name":"nope"},"spec":{}}`},
		{name: "tmpl/patch/ok", method: "PATCH", target: nsTmpl + "/tmpl-1", body: `{"spec":{"workspaceDir":"/p"}}`},
		{name: "tmpl/patch/missing", method: "PATCH", target: nsTmpl + "/nope", body: `{"spec":{"workspaceDir":"/p"}}`},
		{name: "tmpl/patch/conflict", method: "PATCH", target: nsTmpl + "/tmpl-1", body: `{"generation":1,"spec":{"workspaceDir":"/p"}}`},
		{name: "tmpl/delete/ok", method: "DELETE", target: nsTmpl + "/tmpl-1"},
		{name: "tmpl/delete/missing", method: "DELETE", target: nsTmpl + "/nope"},

		// CronJob
		{name: "cron/list_all/ok", method: "GET", target: "/api/v1/cronjobs"},
		{name: "cron/list_all/forbidden", method: "GET", target: "/api/v1/cronjobs", intercept: "forbidden"},
		{name: "cron/list/ok", method: "GET", target: nsCron},
		{name: "cron/get/ok", method: "GET", target: nsCron + "/cj-1"},
		{name: "cron/get/missing", method: "GET", target: nsCron + "/nope"},
		{name: "cron/create/ok", method: "POST", target: nsCron, body: `{"name":"cj-2","schedule":"*/5 * * * *","agentRef":{"name":"ag-1"},"project":"proj-1","model":"m1"}`},
		{name: "cron/create/exists", method: "POST", target: nsCron, body: `{"name":"cj-1","schedule":"*/5 * * * *","agentRef":{"name":"ag-1"},"project":"proj-1","model":"m1"}`},
		{name: "cron/create/bad_body", method: "POST", target: nsCron, body: `{bad`},
		{name: "cron/create/no_schedule", method: "POST", target: nsCron, body: `{"name":"cj-3","agentRef":{"name":"ag-1"},"project":"proj-1","model":"m1"}`},
		{name: "cron/update/json_ok", method: "PUT", target: nsCron + "/cj-1", body: `{"schedule":"0 * * * *"}`},
		{name: "cron/update/json_conflict", method: "PUT", target: nsCron + "/cj-1", body: `{"generation":1,"schedule":"0 * * * *"}`},
		{name: "cron/update/missing", method: "PUT", target: nsCron + "/nope", body: `{"schedule":"0 * * * *"}`},
		{name: "cron/update/bad_body", method: "PUT", target: nsCron + "/cj-1", body: `{bad`},
		{name: "cron/patch/ok", method: "PATCH", target: nsCron + "/cj-1", body: `{"spec":{"schedule":"0 * * * *"}}`},
		{name: "cron/patch/missing", method: "PATCH", target: nsCron + "/nope", body: `{"spec":{"schedule":"0 * * * *"}}`},
		{name: "cron/delete/ok", method: "DELETE", target: nsCron + "/cj-1"},
		{name: "cron/delete/missing", method: "DELETE", target: nsCron + "/nope"},
		{name: "cron/suspend/ok", method: "POST", target: nsCron + "/cj-1/suspend"},
		{name: "cron/resume/ok", method: "POST", target: nsCron + "/cj-1/resume"},
		{name: "cron/suspend/missing", method: "POST", target: nsCron + "/nope/suspend"},

		// Project
		{name: "proj/list/ok", method: "GET", target: nsProj},
		{name: "proj/list/forbidden", method: "GET", target: nsProj, intercept: "forbidden"},
		{name: "proj/get/ok", method: "GET", target: nsProj + "/proj-1"},
		{name: "proj/get/missing", method: "GET", target: nsProj + "/nope"},
		{name: "proj/create/ok", method: "POST", target: nsProj, body: `{"name":"proj-2","displayName":"Two"}`},
		{name: "proj/create/exists", method: "POST", target: nsProj, body: `{"name":"proj-1","displayName":"Dup"}`},
		{name: "proj/create/no_name", method: "POST", target: nsProj, body: `{"displayName":"NoName"}`},
		{name: "proj/create/bad_body", method: "POST", target: nsProj, body: `{bad`},
		{name: "proj/update/ok", method: "PUT", target: nsProj + "/proj-1", body: `{"displayName":"Updated"}`},
		{name: "proj/update/missing", method: "PUT", target: nsProj + "/nope", body: `{"displayName":"Updated"}`},
		{name: "proj/update/bad_body", method: "PUT", target: nsProj + "/proj-1", body: `{bad`},
		{name: "proj/patch/ok", method: "PATCH", target: nsProj + "/proj-1", body: `{"spec":{"displayName":"Patched"}}`},
		{name: "proj/patch/missing", method: "PATCH", target: nsProj + "/nope", body: `{"spec":{"displayName":"Patched"}}`},
		{name: "proj/delete/ok", method: "DELETE", target: nsProj + "/proj-free"},
		{name: "proj/delete/in_use", method: "DELETE", target: nsProj + "/proj-1"},
		{name: "proj/delete/missing", method: "DELETE", target: nsProj + "/nope"},

		// Team
		{name: "team/list/ok", method: "GET", target: nsTeam},
		{name: "team/list/server", method: "GET", target: nsTeam, intercept: "server"},
		{name: "team/get/ok", method: "GET", target: nsTeam + "/team-1"},
		{name: "team/get/missing", method: "GET", target: nsTeam + "/nope"},
		{name: "team/create/ok", method: "POST", target: nsTeam, body: `{"name":"team-2","displayName":"Two"}`},
		{name: "team/create/exists", method: "POST", target: nsTeam, body: `{"name":"team-1","displayName":"Dup"}`},
		{name: "team/create/no_name", method: "POST", target: nsTeam, body: `{"displayName":"NoName"}`},
		{name: "team/create/bad_body", method: "POST", target: nsTeam, body: `{bad`},
		{name: "team/update/ok", method: "PUT", target: nsTeam + "/team-1", body: `{"displayName":"Updated"}`},
		{name: "team/update/missing", method: "PUT", target: nsTeam + "/nope", body: `{"displayName":"Updated"}`},
		{name: "team/update/bad_body", method: "PUT", target: nsTeam + "/team-1", body: `{bad`},
		{name: "team/delete/ok", method: "DELETE", target: nsTeam + "/team-free"},
		{name: "team/delete/has_members", method: "DELETE", target: nsTeam + "/team-1"},
		{name: "team/delete/missing", method: "DELETE", target: nsTeam + "/nope"},

		// A2APolicy
		{name: "pol/list/ok", method: "GET", target: nsPol},
		{name: "pol/list/forbidden", method: "GET", target: nsPol, intercept: "forbidden"},
		{name: "pol/get/ok", method: "GET", target: nsPol + "/pol-1"},
		{name: "pol/get/missing", method: "GET", target: nsPol + "/nope"},
		{name: "pol/create/ok", method: "POST", target: nsPol, body: `{"name":"pol-2","spec":{}}`},
		{name: "pol/create/exists", method: "POST", target: nsPol, body: `{"name":"pol-1","spec":{}}`},
		{name: "pol/create/no_name", method: "POST", target: nsPol, body: `{"spec":{}}`},
		{name: "pol/create/bad_body", method: "POST", target: nsPol, body: `{bad`},
		{name: "pol/create/auth_off", method: "POST", target: nsPol, body: `{"name":"pol-3","spec":{}}`, authOff: true},
		{name: "pol/update/ok", method: "PUT", target: nsPol + "/pol-1", body: `{"generation":2,"spec":{}}`},
		{name: "pol/update/conflict", method: "PUT", target: nsPol + "/pol-1", body: `{"generation":1,"spec":{}}`},
		{name: "pol/update/missing", method: "PUT", target: nsPol + "/nope", body: `{"spec":{}}`},
		{name: "pol/update/bad_body", method: "PUT", target: nsPol + "/pol-1", body: `{bad`},
		{name: "pol/delete/ok", method: "DELETE", target: nsPol + "/pol-1"},
		{name: "pol/delete/missing", method: "DELETE", target: nsPol + "/nope"},
		{name: "pol/delete/auth_off", method: "DELETE", target: nsPol + "/pol-1", authOff: true},

		// Config
		{name: "cfg/get/ok", method: "GET", target: cfgURL},
		{name: "cfg/get/missing", method: "GET", target: cfgURL, seed: func() []client.Object { return nil }},
		{name: "cfg/get/server", method: "GET", target: cfgURL, intercept: "server"},
		{name: "cfg/update/ok", method: "PUT", target: cfgURL, body: "metadata:\n  name: cluster\nspec: {}\n", ct: "application/yaml"},
		{name: "cfg/update/missing", method: "PUT", target: cfgURL, body: "metadata:\n  name: cluster\nspec: {}\n", ct: "application/yaml", seed: func() []client.Object { return nil }},
		{name: "cfg/update/bad_body", method: "PUT", target: cfgURL, body: ":\n\t: [bad", ct: "application/yaml"},
		{name: "cfg/update/server", method: "PUT", target: cfgURL, body: "metadata:\n  name: cluster\nspec: {}\n", ct: "application/yaml", intercept: "server"},
		{name: "cfg/patch/ok", method: "PATCH", target: cfgURL, body: `{"spec":{}}`},
		{name: "cfg/patch/missing", method: "PATCH", target: cfgURL, body: `{"spec":{}}`, seed: func() []client.Object { return nil }},
		{name: "cfg/patch/conflict", method: "PATCH", target: cfgURL, body: `{"generation":1,"spec":{}}`},
	}
}

func recordAnswers(t *testing.T) map[string]recordedAnswer {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	out := map[string]recordedAnswer{}
	for _, tc := range objectAnswerCases() {
		objs := baseSeed()
		if tc.seed != nil {
			objs = tc.seed()
		}
		b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
		if tc.intercept != "" {
			b = b.WithInterceptorFuncs(makeInterceptor(tc.intercept))
		}
		router := buildAnswersRouter(b.Build(), !tc.authOff)
		req := httptest.NewRequest(tc.method, tc.target, bytes.NewBufferString(tc.body))
		ct := tc.ct
		if ct == "" {
			ct = "application/json"
		}
		req.Header.Set("Content-Type", ct)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		ans := recordedAnswer{Status: w.Code}
		if hct := w.Header().Get("Content-Type"); hct != "" {
			ans.Headers = map[string]string{"Content-Type": hct}
		}
		raw := strings.TrimSpace(w.Body.String())
		if raw != "" {
			var parsed any
			if json.Unmarshal([]byte(raw), &parsed) == nil {
				ans.Body = parsed
			} else {
				ans.RawBody = raw
			}
		}
		out[tc.name] = ans
	}
	return out
}

func TestObjectAnswersGolden(t *testing.T) {
	got := recordAnswers(t)
	goldenPath := filepath.Join("testdata", "object_answers.golden.json")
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
	var want map[string]recordedAnswer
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
