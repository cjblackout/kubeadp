// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

const (
	testLogNamespace = "kubeadp-system"
	testLogRelease   = "my-release"
)

func newTestSystemLogPod(name, namespace, component, instance string) *corev1.Pod {
	labels := map[string]string{}
	if component != "" {
		labels[labelComponentKey] = component
	}
	if instance != "" {
		labels[labelInstanceKey] = instance
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "kubeadp"}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "kubeadp", Ready: true, RestartCount: 1},
			},
		},
	}
}

// newTestSystemLogsHandler builds a handler pinned to a known namespace and
// release instance so the tests do not depend on the downward API.
func newTestSystemLogsHandler(objects ...client.Object) *SystemLogsHandler {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	pods := make([]runtime.Object, 0, len(objects))
	for _, o := range objects {
		if p, ok := o.(*corev1.Pod); ok {
			pods = append(pods, p)
		}
	}
	return &SystemLogsHandler{
		defaultClient:    k8sClient,
		defaultClientset: k8sfake.NewSimpleClientset(pods...),
		namespace:        testLogNamespace,
		releaseInstance:  testLogRelease,
	}
}

func TestSystemLogsListSources(t *testing.T) {
	ctrlPod := newTestSystemLogPod("my-release-controller-0", testLogNamespace, componentController, testLogRelease)
	serverPod := newTestSystemLogPod("my-release-server-0", testLogNamespace, componentServer, testLogRelease)
	trackerPod := newTestSystemLogPod("my-release-tracker-0", testLogNamespace, componentTracker, testLogRelease)
	// Must be excluded:
	agentPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "agent-a-0", Namespace: testLogNamespace,
			Labels: map[string]string{controller.AgentLabelKey: "agent-a"},
		},
	}
	otherRelease := newTestSystemLogPod("other-release-server-0", testLogNamespace, componentServer, "other-release")
	otherNS := newTestSystemLogPod("my-release-server-0", "other-namespace", componentServer, testLogRelease)

	h := newTestSystemLogsHandler(ctrlPod, serverPod, trackerPod, agentPod, otherRelease, otherNS)

	r := chi.NewRouter()
	r.Get("/api/v1/system/logs", h.ListSources)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/system/logs", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp types.SystemLogsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Sources) != 3 {
		t.Fatalf("expected 3 sources, got %d: %+v", len(resp.Sources), resp.Sources)
	}
	got := map[string]string{}
	for _, s := range resp.Sources {
		got[s.Component] = s.Pod
	}
	if got[componentController] != "my-release-controller-0" ||
		got[componentServer] != "my-release-server-0" ||
		got[componentTracker] != "my-release-tracker-0" {
		t.Fatalf("unexpected sources: %+v", got)
	}
}

func TestSystemLogsGetPodLogs(t *testing.T) {
	ctrlPod := newTestSystemLogPod("my-release-controller-0", testLogNamespace, componentController, testLogRelease)
	agentPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "agent-a-0", Namespace: testLogNamespace,
			Labels: map[string]string{controller.AgentLabelKey: "agent-a"},
		},
	}
	h := newTestSystemLogsHandler(ctrlPod, agentPod)

	r := chi.NewRouter()
	r.Get("/api/v1/system/logs/{pod}", h.GetPodLogs)

	t.Run("control plane pod streams", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/logs/my-release-controller-0?tail=50", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Fatalf("content type = %q, want plain text", ct)
		}
	})

	t.Run("foreign pod is refused", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/logs/agent-a-0", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for non-control-plane pod, got %d", rec.Code)
		}
	})

	t.Run("unknown pod is refused", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/logs/does-not-exist", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown pod, got %d", rec.Code)
		}
	})
}

func TestClampTailLines(t *testing.T) {
	if got := clampTailLines(nil, 500, 5000); got == nil || *got != 500 {
		t.Fatalf("default: got %v, want 500", got)
	}
	v := int64(7000)
	if got := clampTailLines(&v, 500, 5000); got == nil || *got != 5000 {
		t.Fatalf("cap: got %v, want 5000", got)
	}
	v = int64(100)
	if got := clampTailLines(&v, 500, 5000); got == nil || *got != 100 {
		t.Fatalf("pass-through: got %v, want 100", got)
	}
}

// parseQueryForTest parses the query string of a (path-relative) URL so the
// tail-limit test can exercise the same code path the handler uses.
func parseQueryForTest(rawURL string) url.Values {
	p, err := url.Parse(rawURL)
	if err != nil {
		panic(err)
	}
	return p.Query()
}

// TestSystemLogsTailLimit checks the effective tail the log endpoint applies:
// the raw "tail" query value is parsed then clamped to the system default and
// maximum, so a caller can neither omit it (defaults to 500) nor exceed it
// (capped at 5000).
func TestSystemLogsTailLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		want int64
	}{
		{"default when tail absent", "/logs", systemLogTailDefault},
		{"default when tail invalid", "/logs?tail=abc", systemLogTailDefault},
		{"default when tail zero", "/logs?tail=0", systemLogTailDefault},
		{"within range passes", "/logs?tail=120", 120},
		{"at maximum passes", "/logs?tail=5000", systemLogTailMax},
		{"above maximum is capped", "/logs?tail=999999", systemLogTailMax},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := parseQueryForTest(tc.url)
			got := clampTailLines(parseTailLines(q), systemLogTailDefault, systemLogTailMax)
			if got == nil || *got != tc.want {
				t.Fatalf("tail for %q = %v, want %d", tc.url, got, tc.want)
			}
		})
	}
}
