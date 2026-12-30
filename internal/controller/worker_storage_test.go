// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

// newStorageTest wires up a reconciler against a fake worker reporting the
// given storage snapshot, with the Agent and its Secret in the fake client.
func newStorageTest(t *testing.T, storage map[string]any) (*AgentReconciler, *kubeadpv1alpha1.Agent, *fakekubeadp.Worker) {
	t.Helper()

	fw := fakekubeadp.New("test-token")
	t.Cleanup(fw.Close)

	fw.SetServerInfo(&kubeadp.ServerInfo{
		BootID:  "boot-storage",
		Server:  map[string]any{"version": "0.1.0"},
		Storage: storage,
	})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "storage-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL()},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("storage-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("test-token")},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}
	return r, agent, fw
}

func storageCondition(agent *kubeadpv1alpha1.Agent) *metav1.Condition {
	for i := range agent.Status.Conditions {
		if agent.Status.Conditions[i].Type == kubeadpv1alpha1.ConditionTypeStorageBounded {
			return &agent.Status.Conditions[i]
		}
	}
	return nil
}

func TestStorageCondition_Bounded(t *testing.T) {
	r, agent, _ := newStorageTest(t, map[string]any{
		"measured_at": "2026-12-23T10:00:00Z",
		"volumes": map[string]any{
			"sessions":  map[string]any{"used_bytes": 1000},
			"workspace": map[string]any{"used_bytes": 2000},
		},
		"engines":     map[string]any{"opencode": 800, "antigravity": 200, "base": 0},
		"total_bytes": 3000,
	})

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	st := agent.Status.Worker.Storage
	if st == nil {
		t.Fatalf("expected status.worker.storage to be populated")
	}
	if st.Sessions == nil || st.Sessions.UsedBytes != 1000 {
		t.Errorf("sessions.used_bytes = %+v, want 1000", st.Sessions)
	}
	if st.Sessions == nil || st.Sessions.RequestedBytes != 1073741824 { // 1Gi
		t.Errorf("sessions.requested_bytes = %d, want 1Gi", st.Sessions.RequestedBytes)
	}
	if st.Workspace == nil || st.Workspace.UsedBytes != 2000 {
		t.Errorf("workspace.used_bytes = %+v, want 2000", st.Workspace)
	}
	if st.Workspace == nil || st.Workspace.RequestedBytes != 10737418240 { // 10Gi
		t.Errorf("workspace.requested_bytes = %d, want 10Gi", st.Workspace.RequestedBytes)
	}
	if st.TotalBytes != 3000 {
		t.Errorf("total_bytes = %d, want 3000", st.TotalBytes)
	}
	if st.MeasuredAt == nil {
		t.Errorf("expected measured_at to be set")
	}
	if st.Engines["opencode"] != 800 {
		t.Errorf("engines.opencode = %d, want 800", st.Engines["opencode"])
	}

	cond := storageCondition(agent)
	if cond == nil {
		t.Fatalf("expected StorageBounded condition, got %+v", agent.Status.Conditions)
	}
	if cond.Status != metav1.ConditionTrue || cond.Reason != kubeadpv1alpha1.ReasonStorageBounded {
		t.Errorf("StorageBounded = %s/%s, want True/Bounded", cond.Status, cond.Reason)
	}
}

func TestStorageCondition_Exceeded(t *testing.T) {
	r, agent, _ := newStorageTest(t, map[string]any{
		"volumes": map[string]any{
			"sessions": map[string]any{"used_bytes": 2 * 1024 * 1024 * 1024}, // 2Gi > 1Gi
		},
	})

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	cond := storageCondition(agent)
	if cond == nil {
		t.Fatalf("expected StorageBounded condition")
	}
	if cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonStorageExceeded {
		t.Errorf("StorageBounded = %s/%s, want False/StorageExceeded", cond.Status, cond.Reason)
	}
}

func TestStorageCondition_NotReported(t *testing.T) {
	// An older worker that does not report a storage section.
	r, agent, _ := newStorageTest(t, nil)

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	if agent.Status.Worker != nil && agent.Status.Worker.Storage != nil {
		t.Errorf("expected no storage status for an old worker, got %+v", agent.Status.Worker.Storage)
	}
	cond := storageCondition(agent)
	if cond == nil {
		t.Fatalf("expected StorageBounded condition")
	}
	if cond.Status != metav1.ConditionUnknown {
		t.Errorf("StorageBounded = %s, want Unknown for an old worker", cond.Status)
	}
}

func TestStorageCondition_WorkspaceExceeds(t *testing.T) {
	r, agent, _ := newStorageTest(t, map[string]any{
		"volumes": map[string]any{
			"workspace": map[string]any{"used_bytes": 11 * 1024 * 1024 * 1024}, // 11Gi > 10Gi
		},
	})

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	cond := storageCondition(agent)
	if cond == nil {
		t.Fatalf("expected StorageBounded condition")
	}
	if cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonStorageExceeded {
		t.Errorf("StorageBounded = %s/%s, want False/StorageExceeded", cond.Status, cond.Reason)
	}
}

func TestPvcRequestedBytes(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{}
	if got := pvcRequestedBytes(agent, "sessions"); got != 1073741824 {
		t.Errorf("default sessions = %d, want 1Gi", got)
	}
	if got := pvcRequestedBytes(agent, "workspace"); got != 10737418240 {
		t.Errorf("default workspace = %d, want 10Gi", got)
	}

	agent.Spec.Persistence = &kubeadpv1alpha1.PersistenceConfig{
		Sessions:  &kubeadpv1alpha1.VolumePersistence{Size: "2Gi"},
		Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	if got := pvcRequestedBytes(agent, "sessions"); got != 2*1073741824 {
		t.Errorf("sessions 2Gi = %d, want 2Gi", got)
	}
	if got := pvcRequestedBytes(agent, "workspace"); got != 5*1073741824 {
		t.Errorf("workspace 5Gi = %d, want 5Gi", got)
	}
}

// storageUnmarshal is a guard: the worker's storage section must survive the
// ServerInfo JSON round-trip the client uses.
func TestServerInfoStorageUnmarshal(t *testing.T) {
	body := `{"boot_id":"b","storage":{"measured_at":"2026-12-23T10:00:00Z","volumes":{"sessions":{"used_bytes":100},"workspace":{"used_bytes":200}},"engines":{"opencode":100},"total_bytes":300}}`
	var info kubeadp.ServerInfo
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if info.Storage == nil {
		t.Fatalf("expected storage section to be decoded, got nil")
	}
	if got := storageVolumeFromInfo(info.Storage, "sessions"); got == nil || got.UsedBytes != 100 {
		t.Errorf("sessions = %+v, want used 100", got)
	}
	if got := storageVolumeFromInfo(info.Storage, "workspace"); got == nil || got.UsedBytes != 200 {
		t.Errorf("workspace = %+v, want used 200", got)
	}
	if got := storageMapFromInfo(info.Storage, "engines"); got["opencode"] != 100 {
		t.Errorf("engines.opencode = %v, want 100", got)
	}
}

// A reconciler with a nil Recorder must not panic when it evaluates the
// storage condition.
func TestSyncStorageCondition_NilRecorder(t *testing.T) {
	r := &AgentReconciler{}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "default"}}
	r.syncStorageCondition(context.Background(), agent, map[string]any{
		"volumes": map[string]any{"sessions": map[string]any{"used_bytes": 2 * 1024 * 1024 * 1024}},
	})
	cond := storageCondition(agent)
	if cond == nil || cond.Status != metav1.ConditionFalse {
		t.Errorf("expected StorageBounded=False, got %+v", cond)
	}
}

func TestStorageCondition_UsesClaimRequestOverSpec(t *testing.T) {
	fw := fakekubeadp.New("test-token")
	t.Cleanup(fw.Close)
	fw.SetServerInfo(&kubeadp.ServerInfo{
		BootID: "boot-storage-claim",
		Server: map[string]any{"version": "0.1.0"},
		Storage: map[string]any{
			"volumes": map[string]any{
				"sessions": map[string]any{"used_bytes": 2 * 1024 * 1024 * 1024}, // 2Gi > 1Gi claim, < 5Gi spec
			},
		},
	})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "storage-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
			},
		},
		Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL()},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("storage-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("test-token")},
	}
	// Claim is still 1Gi even though spec asks for 5Gi.
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: ServerSessionPVCName("storage-agent"), Namespace: "default"},
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, pvc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	if got := agent.Status.Worker.Storage.Sessions.RequestedBytes; got != 1073741824 {
		t.Fatalf("sessions.requested_bytes = %d, want 1Gi (claim request, not 5Gi spec)", got)
	}
	cond := storageCondition(agent)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonStorageExceeded {
		t.Fatalf("expected StorageBounded=False/StorageExceeded against 1Gi claim, got %+v", cond)
	}
}

func TestStorageCondition_PrefersClaimCapacityOverRequest(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "cap-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "10Gi"},
			},
		},
	}
	// Request already patched to 10Gi, but actual bound capacity is still 2Gi.
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: ServerSessionPVCName("cap-agent"), Namespace: "default"},
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Gi")},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, pvc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}
	r.syncStorageCondition(context.Background(), agent, map[string]any{
		"volumes": map[string]any{"sessions": map[string]any{"used_bytes": 3 * 1024 * 1024 * 1024}}, // 3Gi > 2Gi capacity
	})

	if got := agent.Status.Worker.Storage.Sessions.RequestedBytes; got != 2*1073741824 {
		t.Fatalf("sessions.requested_bytes = %d, want 2Gi (status.capacity)", got)
	}
	cond := storageCondition(agent)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonStorageExceeded {
		t.Fatalf("expected StorageBounded=False/StorageExceeded against 2Gi capacity, got %+v", cond)
	}
}

func TestStorageCondition_ReadErrorKeepsLastValueAndCondition(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	const lastSize = int64(1073741824) // 1Gi
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "err-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			Conditions: []metav1.Condition{{
				Type:    kubeadpv1alpha1.ConditionTypeStorageBounded,
				Status:  metav1.ConditionFalse,
				Reason:  kubeadpv1alpha1.ReasonStorageExceeded,
				Message: "The sessions volume uses 2.0 GiB, more than the claim size 1.0 GiB",
			}},
			Worker: &kubeadpv1alpha1.WorkerStatus{
				Storage: &kubeadpv1alpha1.WorkerStorageStatus{
					Sessions: &kubeadpv1alpha1.WorkerVolumeStorage{
						UsedBytes:      2 * lastSize,
						RequestedBytes: lastSize,
					},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					return apierrors.NewInternalError(errString("apiserver unreachable"))
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{Client: cl, Scheme: scheme}
	r.syncStorageCondition(context.Background(), agent, map[string]any{
		"volumes": map[string]any{"sessions": map[string]any{"used_bytes": 2 * lastSize}},
	})

	if got := agent.Status.Worker.Storage.Sessions.RequestedBytes; got != lastSize {
		t.Fatalf("sessions.requested_bytes = %d, want preserved last value %d", got, lastSize)
	}
	cond := storageCondition(agent)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonStorageExceeded {
		t.Fatalf("expected StorageBounded=False/StorageExceeded preserved on read error, got %+v", cond)
	}
}
