// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestSyncAgentWorker_Success(t *testing.T) {
	fw := fakekubeadp.New("test-token")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: fw.URL(),
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      KubeadpSecretName("test-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey: []byte("test-token"),
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret).Build()
	r := &AgentReconciler{
		Client: cl,
		Scheme: scheme,
	}

	interval, err := r.syncAgentWorker(context.Background(), agent)
	if err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	if interval != 30*time.Second {
		t.Errorf("expected 30s sync interval, got %v", interval)
	}

	if agent.Status.Worker == nil {
		t.Fatalf("expected status.worker to be populated")
	}

	if !agent.Status.Worker.Ready {
		t.Errorf("expected agent.status.worker.ready to be true")
	}

	if agent.Status.Worker.LastSyncTime == nil {
		t.Errorf("expected lastSyncTime to be set")
	}

	cond := agent.Status.Conditions
	foundReachable := false
	for _, c := range cond {
		if c.Type == kubeadpv1alpha1.ConditionTypeWorkerReachable && c.Status == metav1.ConditionTrue {
			foundReachable = true
			break
		}
	}
	if !foundReachable {
		t.Errorf("expected WorkerReachable=True condition")
	}
}

func TestSyncAgentWorker_Unreachable(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	// Create server and close it immediately
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	ts.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "unreachable-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: ts.URL,
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()
	r := &AgentReconciler{
		Client: cl,
		Scheme: scheme,
	}

	interval, err := r.syncAgentWorker(context.Background(), agent)
	if err != nil {
		t.Fatalf("expected nil error on unreachable worker, got %v", err)
	}

	if interval != 5*time.Second {
		t.Errorf("expected 5s backoff interval for unreachable worker, got %v", interval)
	}

	if agent.Status.Worker == nil || agent.Status.Worker.Ready {
		t.Errorf("expected agent.status.worker.ready to be false")
	}

	foundReachableFalse := false
	for _, c := range agent.Status.Conditions {
		if c.Type == kubeadpv1alpha1.ConditionTypeWorkerReachable && c.Status == metav1.ConditionFalse {
			foundReachableFalse = true
			break
		}
	}
	if !foundReachableFalse {
		t.Errorf("expected WorkerReachable=False condition")
	}
}

// The shape is the one GET /api/v1/info of kubeadp-agent returns.
func TestWorkspaceDisk(t *testing.T) {
	var info kubeadp.ServerInfo
	body := `{"disk":{"workspace_root":{"total_bytes":1000,"used_bytes":1000,"available_bytes":0,"used_percent":100},"state_root":{"total_bytes":5,"available_bytes":5}}}`
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := workspaceDisk(info.Disk)
	if got == nil || got.TotalBytes != 1000 || got.FreeBytes != 0 {
		t.Fatalf("workspaceDisk = %+v, want total 1000 free 0", got)
	}
	if got := workspaceDisk(nil); got != nil {
		t.Errorf("workspaceDisk(nil) = %+v, want nil", got)
	}
}
