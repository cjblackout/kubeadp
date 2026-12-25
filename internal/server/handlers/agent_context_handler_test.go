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
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestRedactAddress(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "https://user:pass@example.com/spec.json", want: "https://example.com/spec.json"},
		{in: "https://user@example.com/spec.json", want: "https://example.com/spec.json"},
		{in: "https://example.com/spec.json", want: "https://example.com/spec.json"},
		{in: "http://example.com:8080/spec", want: "http://example.com:8080/spec"},
		// A Git repository address with embedded credentials is redacted.
		{in: "https://user:token@example.com/org/repo.git", want: "https://example.com/org/repo.git"},
		// Query parameter values are tokens as well and are removed; names are kept.
		{in: "https://example.com/spec.json?token=abc&version=2", want: "https://example.com/spec.json?token=&version="},
		// Both credentials and query values.
		{in: "https://user:pass@example.com/doc.md?api_key=xyz", want: "https://example.com/doc.md?api_key="},
		{in: "git@example.com:org/repo.git", want: "git@example.com:org/repo.git"},
		{in: "https://user:pa%zz@example.com/x", want: "invalid address"},
		// Idempotent: redacting twice is unchanged.
		{in: "https://example.com/doc.md?api_key=", want: "https://example.com/doc.md?api_key="},
	}
	for _, tt := range tests {
		if got := redactAddress(tt.in); got != tt.want {
			t.Errorf("redactAddress(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestContextsToItems(t *testing.T) {
	optional := true
	ctxs := []kubeadpv1alpha1.ContextItem{
		{Name: "text", Type: kubeadpv1alpha1.ContextTypeText, Text: "hello", MountPath: "notes.md"},
		{
			Name: "cm", Type: kubeadpv1alpha1.ContextTypeConfigMap, MountPath: "cm",
			ConfigMap: &kubeadpv1alpha1.ConfigMapContext{Name: "cm-1", Key: "k", Optional: &optional},
		},
		{
			Name: "git", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "repo",
			Git: &kubeadpv1alpha1.GitContext{
				Repository: "https://user:token@example.com/org/repo.git",
				Ref:        "main",
				Path:       "docs",
				SecretRef:  &kubeadpv1alpha1.GitSecretReference{Name: "git-creds"},
			},
		},
		{
			Name: "skill", Type: kubeadpv1alpha1.ContextTypeSkill,
			Skill: &kubeadpv1alpha1.GitSkillSource{
				Repository: "https://user:token@example.com/org/skills.git",
				Ref:        "main",
				Path:       "skills/",
			},
		},
		{
			Name: "url", Type: kubeadpv1alpha1.ContextTypeURL,
			URL: &kubeadpv1alpha1.URLContext{
				Source:    "https://user:secret@example.com/spec.json?api_key=xyz",
				Headers:   map[string]string{"Authorization": "Bearer token"},
				SecretRef: &kubeadpv1alpha1.URLSecretReference{Name: "url-creds"},
			},
		},
		{Name: "runtime", Type: kubeadpv1alpha1.ContextTypeRuntime},
	}

	items := contextsToItems(ctxs)
	if len(items) != 6 {
		t.Fatalf("expected 6 items, got %d", len(items))
	}
	byName := map[string]types.ContextItem{}
	for _, it := range items {
		byName[it.Name] = it
	}

	if byName["text"].Text != "hello" || byName["text"].MountPath != "notes.md" {
		t.Errorf("text item = %+v", byName["text"])
	}
	cm := byName["cm"]
	if cm.ConfigMap == nil || cm.ConfigMap.Name != "cm-1" || cm.ConfigMap.Key != "k" || cm.ConfigMap.Optional == nil || !*cm.ConfigMap.Optional {
		t.Errorf("configMap item = %+v", cm)
	}
	git := byName["git"]
	if git.Git == nil || git.Git.Repository != "https://example.com/org/repo.git" || git.Git.Ref != "main" || git.Git.Path != "docs" || git.Git.SecretName != "git-creds" {
		t.Errorf("git item = %+v", git)
	}
	if strings.Contains(git.Git.Repository, "token") || strings.Contains(git.Git.Repository, "user") {
		t.Errorf("git repository leaks credentials: %q", git.Git.Repository)
	}
	skill := byName["skill"]
	if skill.Skill == nil || skill.Skill.Repository != "https://example.com/org/skills.git" {
		t.Errorf("skill item = %+v", skill)
	}
	if strings.Contains(skill.Skill.Repository, "token") {
		t.Errorf("skill repository leaks credentials: %q", skill.Skill.Repository)
	}
	urlItem := byName["url"]
	if urlItem.URL == nil {
		t.Fatal("url item missing source")
	}
	if urlItem.URL.Source != "https://example.com/spec.json?api_key=" {
		t.Errorf("url source not redacted / query not cleared: %q", urlItem.URL.Source)
	}
	if strings.Contains(urlItem.URL.Source, "secret") || strings.Contains(urlItem.URL.Source, "xyz") {
		t.Errorf("url source leaks credentials: %q", urlItem.URL.Source)
	}
	if urlItem.URL.SecretName != "url-creds" || !urlItem.URL.HasHeaders {
		t.Errorf("url item = %+v", urlItem.URL)
	}
	if byName["runtime"].Type != "Runtime" {
		t.Errorf("runtime item = %+v", byName["runtime"])
	}
}

// ctxReq builds a GET request for a context content route on one of the three
// resource kinds (agents, agenttemplates, projects). id is the stable context id.
func ctxReq(t *testing.T, kind, namespace, name, id string, withCaller bool, caller client.Client) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/"+namespace+"/"+kind+"/"+name+"/contexts/"+id, nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", namespace)
	rctx.URLParams.Add("name", name)
	rctx.URLParams.Add("context", id)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	if withCaller && caller != nil {
		req = req.WithContext(context.WithValue(req.Context(), ClientContextKey{}, caller))
	}
	return req
}

func TestAssignContextIds(t *testing.T) {
	// Duplicate names and unnamed contexts get stable, unique ids.
	items := []types.ContextItem{
		{Name: "notes"},
		{Name: "notes"},
		{Name: ""},
		{Name: ""},
		{Name: "My Repo"},
		{Name: "notes-2"},
	}
	assignContextIds(items)
	ids := []string{items[0].Id, items[1].Id, items[2].Id, items[3].Id, items[4].Id, items[5].Id}
	want := []string{"notes", "notes-2", "context", "context-2", "myrepo", "notes-2-2"}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("id[%d] = %q, want %q", i, ids[i], want[i])
		}
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestAgentHandler_ListPodsForbidden(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"}}
	forbiddingClient := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*corev1.PodList); ok {
					return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", nil)
				}
				return cl.List(ctx, list, opts...)
			},
		}).Build()

	w := httptest.NewRecorder()
	NewAgentHandler(forbiddingClient).ListPods(w, ctxReq(t, "agents", "default", "agent-1", "", true, forbiddingClient))
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
	}
}

func TestProjectHandler_GetContext(t *testing.T) {
	proj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj", Namespace: "default"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{
				{Name: "main", Git: kubeadpv1alpha1.GitContext{Repository: "https://user:token@example.com/org/main.git"}},
			},
			Contexts: []kubeadpv1alpha1.ContextItem{
				{Name: "rules", Type: kubeadpv1alpha1.ContextTypeText, Text: "project text"},
			},
			Skills: []kubeadpv1alpha1.SkillSource{
				{Name: "sk", Git: &kubeadpv1alpha1.GitSkillSource{Repository: "https://user:token@example.com/org/skills.git"}},
			},
		},
	}
	scheme := newTestScheme()
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(proj).Build()
	h := NewProjectHandler(cl, "cluster.local")

	// The repository becomes a Git context; its address is redacted.
	w := httptest.NewRecorder()
	h.GetContext(w, ctxReq(t, "projects", "default", "proj", "main", false, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("repo context: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var repoResp types.ContextContentResponse
	if err := json.NewDecoder(w.Body).Decode(&repoResp); err != nil {
		t.Fatalf("failed to decode: %v", err)
	}
	if repoResp.Source != "https://example.com/org/main.git" {
		t.Errorf("repo source = %q, want redacted", repoResp.Source)
	}

	// A text context returns its content.
	w2 := httptest.NewRecorder()
	h.GetContext(w2, ctxReq(t, "projects", "default", "proj", "rules", false, nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("text context: expected 200, got %d", w2.Code)
	}
	var textResp types.ContextContentResponse
	_ = json.NewDecoder(w2.Body).Decode(&textResp)
	if textResp.Content != "project text" {
		t.Errorf("content = %q", textResp.Content)
	}

	// A skill context returns the redacted source.
	w3 := httptest.NewRecorder()
	h.GetContext(w3, ctxReq(t, "projects", "default", "proj", "sk", false, nil))
	if w3.Code != http.StatusOK {
		t.Fatalf("skill context: expected 200, got %d", w3.Code)
	}
	var skillResp types.ContextContentResponse
	_ = json.NewDecoder(w3.Body).Decode(&skillResp)
	if skillResp.Source != "https://example.com/org/skills.git" {
		t.Errorf("skill source = %q, want redacted", skillResp.Source)
	}

	// Unknown id / missing project.
	w4 := httptest.NewRecorder()
	h.GetContext(w4, ctxReq(t, "projects", "default", "proj", "missing", false, nil))
	if w4.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown context, got %d", w4.Code)
	}
	w5 := httptest.NewRecorder()
	h.GetContext(w5, ctxReq(t, "projects", "default", "nope", "rules", false, nil))
	if w5.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing project, got %d", w5.Code)
	}
}

func TestCutAtUTF8Boundary(t *testing.T) {
	// "é" is two bytes (0xC3 0xA9). Cutting mid-rune must back off to a start.
	s := "\u00e9\u00e9\u00e9\u00e9" // 8 bytes
	if got := cutAtUTF8Boundary(s, 3); got != "\u00e9" {
		t.Errorf("cut(3) = %q, want one é", got)
	}
	if got := cutAtUTF8Boundary(s, 2); got != "\u00e9" {
		t.Errorf("cut(2) = %q, want one é", got)
	}
	if got := cutAtUTF8Boundary("hello", 3); got != "hel" {
		t.Errorf("cut(3) of ascii = %q, want hel", got)
	}
	if got := cutAtUTF8Boundary("hi", 10); got != "hi" {
		t.Errorf("cut beyond length = %q, want hi", got)
	}
}

func TestTruncateToUTF8Limit(t *testing.T) {
	// Below the limit: unchanged.
	short := "abc"
	if got, trunc := truncateToUTF8Limit(short); got != short || trunc {
		t.Errorf("short = %q, %v", got, trunc)
	}
	// Over the limit: cut at a UTF-8 boundary, truncated true.
	big := strings.Repeat("ab", 1<<20) // 2 MiB, well over the 1 MiB limit
	got, trunc := truncateToUTF8Limit(big)
	if !trunc {
		t.Fatal("expected truncated true")
	}
	if len(got) != 1<<20 {
		t.Errorf("len = %d, want %d", len(got), 1<<20)
	}
}

// --- test object builders ---
