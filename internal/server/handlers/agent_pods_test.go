// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestAgentPodsAndLogs(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-a", Namespace: "default"},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-a-0",
			Namespace: "default",
			Labels:    map[string]string{controller.AgentLabelKey: "agent-a"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "kubeadp-agent"}, {Name: "repo-sync"}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "kubeadp-agent", Ready: true, RestartCount: 2},
			},
		},
	}
	otherPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-b-0",
			Namespace: "default",
			Labels:    map[string]string{controller.AgentLabelKey: "agent-b"},
		},
	}

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, pod, otherPod).Build()
	cs := k8sfake.NewSimpleClientset(pod, otherPod)
	h := NewAgentHandlerWithClientset(k8sClient, cs)

	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/agents/{name}/pods", h.ListPods)
	r.Get("/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs", h.GetPodLogs)

	t.Run("list pods", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/agents/agent-a/pods", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp types.AgentPodListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.Pods) != 1 || resp.Pods[0].Name != "agent-a-0" || !resp.Pods[0].Ready || resp.Pods[0].Restarts != 2 {
			t.Fatalf("unexpected pods response: %+v", resp.Pods)
		}
	})

	t.Run("get pod logs rejects pod of another agent", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/agents/agent-a/pods/agent-b-0/logs", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", rec.Code)
		}
	})

	logContainer := func(t *testing.T, query string, refuse bool) (int, []string) {
		t.Helper()
		cs := k8sfake.NewSimpleClientset(pod)
		var asked []string
		cs.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
			if action.GetSubresource() != "log" {
				return false, nil, nil
			}
			asked = append(asked, action.(k8stesting.GenericAction).GetValue().(*corev1.PodLogOptions).Container)
			if refuse {
				return true, nil, apierrors.NewBadRequest("container is waiting to start: PodInitializing")
			}
			return false, nil, nil
		})
		r := chi.NewRouter()
		r.Get("/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs", NewAgentHandlerWithClientset(k8sClient, cs).GetPodLogs)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/agents/agent-a/pods/agent-a-0/logs"+query, nil))
		if refuse && !strings.Contains(rec.Body.String(), "PodInitializing") {
			t.Errorf("the answer hides the reason: %s", rec.Body.String())
		}
		return rec.Code, asked
	}

	t.Run("without a container the main one is read", func(t *testing.T) {
		if code, asked := logContainer(t, "", false); code != http.StatusOK || !slices.Equal(asked, []string{"kubeadp-agent"}) {
			t.Fatalf("code %d, containers %q", code, asked)
		}
	})

	t.Run("a container that has not started is no gateway error", func(t *testing.T) {
		if code, asked := logContainer(t, "?container=repo-sync", true); code != http.StatusConflict || !slices.Equal(asked, []string{"repo-sync"}) {
			t.Fatalf("code %d, containers %q", code, asked)
		}
	})

	t.Run("get pod logs plain text", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/agents/agent-a/pods/agent-a-0/logs?tail=50", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
