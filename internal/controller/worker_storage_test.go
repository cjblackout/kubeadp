// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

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
		"jobs":        map[string]any{"job-1": 500},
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
	if st.Jobs["job-1"] != 500 {
		t.Errorf("jobs.job-1 = %d, want 500", st.Jobs["job-1"])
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

func TestStorageCondition_OnlyUpdatedAboveFivePercent(t *testing.T) {
	r, agent, _ := newStorageTest(t, map[string]any{
		"measured_at": "2026-12-23T10:00:00Z",
		"volumes": map[string]any{
			"sessions": map[string]any{"used_bytes": 1000000},
		},
	})

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	firstMeasured := agent.Status.Worker.Storage.MeasuredAt
	if firstMeasured == nil {
		t.Fatalf("expected measured_at after first sync")
	}

	// A change below five percent: the stored value must not be replaced.
	r2, agent2, _ := newStorageTest(t, map[string]any{
		"measured_at": "2026-12-23T11:00:00Z",
		"volumes":     map[string]any{"sessions": map[string]any{"used_bytes": 1000049}}, // +0.0049%
	})
	agent2.Status.Worker = agent.Status.Worker.DeepCopy()
	agent2.Status.Conditions = append(agent2.Status.Conditions, agent.Status.Conditions...)

	if _, err := r2.syncAgentWorker(context.Background(), agent2); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if got := agent2.Status.Worker.Storage.MeasuredAt; got == nil || !got.Equal(firstMeasured) {
		t.Errorf("measured_at changed for a sub-5%% report: %v -> %v", firstMeasured, got)
	}
	if got := agent2.Status.Worker.Storage.Sessions.UsedBytes; got != 1000000 {
		t.Errorf("sessions.used_bytes = %d, want the previous 1000000", got)
	}

	// A change above five percent: the stored value must be replaced.
	r3, agent3, _ := newStorageTest(t, map[string]any{
		"measured_at": "2026-12-23T12:00:00Z",
		"volumes":     map[string]any{"sessions": map[string]any{"used_bytes": 1200000}}, // +20%
	})
	agent3.Status.Worker = agent.Status.Worker.DeepCopy()
	agent3.Status.Conditions = append(agent3.Status.Conditions, agent.Status.Conditions...)

	if _, err := r3.syncAgentWorker(context.Background(), agent3); err != nil {
		t.Fatalf("third sync failed: %v", err)
	}
	if got := agent3.Status.Worker.Storage.Sessions.UsedBytes; got != 1200000 {
		t.Errorf("sessions.used_bytes = %d, want the updated 1200000", got)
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

func TestVolumeChanged(t *testing.T) {
	cases := []struct {
		name      string
		prev, cur *kubeadpv1alpha1.WorkerVolumeStorage
		want      bool
	}{
		{"both nil", nil, nil, false},
		{"first report", nil, &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 100}, true},
		{"identical", &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 100}, &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 100}, false},
		{"within five percent", &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 100}, &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 104}, false},
		{"above five percent", &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 100}, &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 106}, true},
		{"shrinking above five percent", &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 100}, &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 94}, true},
		{"zero to nonzero", &kubeadpv1alpha1.WorkerVolumeStorage{}, &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: 1}, true},
		{"both zero", &kubeadpv1alpha1.WorkerVolumeStorage{}, &kubeadpv1alpha1.WorkerVolumeStorage{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := volumeChanged(tc.prev, tc.cur); got != tc.want {
				t.Errorf("volumeChanged(%+v, %+v) = %v, want %v", tc.prev, tc.cur, got, tc.want)
			}
		})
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
	body := `{"boot_id":"b","storage":{"measured_at":"2026-12-23T10:00:00Z","volumes":{"sessions":{"used_bytes":100},"workspace":{"used_bytes":200}},"engines":{"opencode":100},"jobs":{"job-1":50},"total_bytes":300}}`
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
	if got := storageStringMapFromInfo(info.Storage, "engines"); got["opencode"] != 100 {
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
