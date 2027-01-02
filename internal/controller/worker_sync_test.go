// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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
	unreachSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("unreachable-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, unreachSecret).Build()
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

// countCapabilitiesRequests counts how many times the fake worker's
// capabilities endpoint was hit.
func countCapabilitiesRequests(reqs []fakekubeadp.RequestRecord) int {
	n := 0
	for _, req := range reqs {
		if req.Method == http.MethodGet && req.Path == "/api/v1/capabilities" {
			n++
		}
	}
	return n
}

// newCapabilitiesCacheTest wires up a reconciler against a fake worker that
// reports bootID, with the Agent, its Secret and the server Deployment in the
// fake client. It returns the pieces the cache tests need.
func newCapabilitiesCacheTest(t *testing.T, bootID string) (*AgentReconciler, *kubeadpv1alpha1.Agent, *fakekubeadp.Worker, *appsv1.Deployment) {
	t.Helper()

	fw := fakekubeadp.New("test-token")
	t.Cleanup(fw.Close)

	fw.SetServerInfo(&kubeadp.ServerInfo{
		BootID: bootID,
		Server: map[string]any{"version": "0.1.0"},
	})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "cache-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL()},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("cache-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("test-token")},
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName("cache-agent"), Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "server", Image: "kubeadp:dev"}},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, deployment).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}
	return r, agent, fw, deployment
}

func TestShouldFetchCapabilities(t *testing.T) {
	cases := []struct {
		name      string
		cached    string
		current   string
		wantFetch bool
	}{
		{name: "no cached revision fetches", cached: "", current: "boot-1|abc", wantFetch: true},
		{name: "unchanged revision is cached", cached: "boot-1|abc", current: "boot-1|abc", wantFetch: false},
		{name: "changed revision refetches", cached: "boot-1|abc", current: "boot-2|def", wantFetch: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldFetchCapabilities(tc.cached, tc.current); got != tc.wantFetch {
				t.Errorf("shouldFetchCapabilities(%q, %q) = %v, want %v", tc.cached, tc.current, got, tc.wantFetch)
			}
		})
	}
}

// When neither the worker boot id nor the server Deployment's Pod template
// changes, the capabilities endpoint is fetched once and then served from the
// cached status on every subsequent sync.
func TestSyncAgentWorker_CapabilitiesCachedWhenRevisionUnchanged(t *testing.T) {
	r, agent, fw, _ := newCapabilitiesCacheTest(t, "boot-1")

	for i := 1; i <= 3; i++ {
		if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
			t.Fatalf("syncAgentWorker(%d) failed: %v", i, err)
		}
	}

	if got := countCapabilitiesRequests(fw.Requests()); got != 1 {
		t.Errorf("capabilities fetched %d times, want 1 (cached while revision unchanged)", got)
	}
	if agent.Status.Worker == nil || agent.Status.Worker.CapabilitiesRevision == "" {
		t.Fatalf("expected capabilitiesRevision to be recorded in status")
	}
	if len(agent.Status.Worker.Capabilities) == 0 {
		t.Errorf("expected the cached capabilities matrix to be populated")
	}
}

// A change of the worker boot id invalidates the cache and refetches.
func TestSyncAgentWorker_CapabilitiesRefetchedOnBootIDChange(t *testing.T) {
	r, agent, fw, _ := newCapabilitiesCacheTest(t, "boot-1")

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if got := countCapabilitiesRequests(fw.Requests()); got != 1 {
		t.Fatalf("first sync: capabilities fetched %d times, want 1", got)
	}

	fw.SetServerInfo(&kubeadp.ServerInfo{
		BootID: "boot-2",
		Server: map[string]any{"version": "0.1.0"},
	})
	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}

	if got := countCapabilitiesRequests(fw.Requests()); got != 2 {
		t.Errorf("capabilities fetched %d times after boot id change, want 2", got)
	}
	if agent.Status.Worker == nil || agent.Status.Worker.BootID != "boot-2" {
		t.Errorf("expected boot id to advance to boot-2, got %+v", agent.Status.Worker)
	}
}

// A change of the server Deployment's Pod template invalidates the cache and
// refetches, even when the boot id is unchanged.
func TestSyncAgentWorker_CapabilitiesRefetchedOnPodTemplateChange(t *testing.T) {
	r, agent, fw, _ := newCapabilitiesCacheTest(t, "boot-1")

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if got := countCapabilitiesRequests(fw.Requests()); got != 1 {
		t.Fatalf("first sync: capabilities fetched %d times, want 1", got)
	}

	// Change the server Deployment's Pod template in the cache.
	dep := &appsv1.Deployment{}
	if err := r.Get(context.Background(), types.NamespacedName{Name: ServerDeploymentName("cache-agent"), Namespace: "default"}, dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	dep.Spec.Template.Spec.Containers[0].Image = "kubeadp:next"
	if err := r.Update(context.Background(), dep); err != nil {
		t.Fatalf("update deployment: %v", err)
	}
	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}

	if got := countCapabilitiesRequests(fw.Requests()); got != 2 {
		t.Errorf("capabilities fetched %d times after pod template change, want 2", got)
	}
}

// A failed capabilities fetch must not record a revision, so the next sync
// retries the fetch.
func TestSyncAgentWorker_CapabilitiesRetryAfterFailure(t *testing.T) {
	r, agent, fw, _ := newCapabilitiesCacheTest(t, "boot-1")

	fw.InjectFailure("GET /api/v1/capabilities", fakekubeadp.InjectedFailure{
		Status:  http.StatusInternalServerError,
		Code:    "boom",
		Message: "fail",
	})
	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if agent.Status.Worker == nil || agent.Status.Worker.CapabilitiesRevision != "" {
		t.Fatalf("expected no capabilitiesRevision after a failed fetch, got %+v", agent.Status.Worker)
	}

	fw.ClearFailures()
	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	if agent.Status.Worker == nil || agent.Status.Worker.CapabilitiesRevision == "" {
		t.Fatalf("expected capabilitiesRevision to be recorded after a successful retry")
	}
	if got := countCapabilitiesRequests(fw.Requests()); got != 2 {
		t.Errorf("capabilities fetched %d times across failure and retry, want 2", got)
	}
}

func TestSyncAgentWorker_A2AReadyFromCapabilities(t *testing.T) {
	tests := []struct {
		name        string
		capFeatures []string
		wantStatus  metav1.ConditionStatus
		wantReason  string
	}{
		{
			name:        "a2a.mesh only in capabilities sets A2AReady=True",
			capFeatures: []string{"a2a.mesh", "sessions.apply"},
			wantStatus:  metav1.ConditionTrue,
			wantReason:  "MeshReady",
		},
		{
			name:        "missing a2a.mesh sets A2AReady=False/DaemonTooOld",
			capFeatures: []string{"sessions.apply"},
			wantStatus:  metav1.ConditionFalse,
			wantReason:  "DaemonTooOld",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/info":
					// Real daemon /api/v1/info payload without features field
					_ = json.NewEncoder(w).Encode(map[string]any{
						"boot_id": "boot-a2a",
						"server":  map[string]any{"version": "0.1.0"},
					})
				case "/api/v1/capabilities":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"capabilities": []any{},
						"features":     tt.capFeatures,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer ts.Close()

			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = appsv1.AddToScheme(scheme)
			_ = kubeadpv1alpha1.AddToScheme(scheme)

			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "a2a-agent",
					Namespace: "default",
				},
				Status: kubeadpv1alpha1.AgentStatus{
					URL: ts.URL,
				},
			}
			a2aSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a2a-agent"), Namespace: "default"},
				Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, a2aSecret).Build()
			r := &AgentReconciler{Client: cl, Scheme: scheme}

			if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
				t.Fatalf("syncAgentWorker failed: %v", err)
			}

			var found *metav1.Condition
			for i := range agent.Status.Conditions {
				if agent.Status.Conditions[i].Type == "A2AReady" {
					found = &agent.Status.Conditions[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("expected A2AReady condition, got %+v", agent.Status.Conditions)
			}
			if found.Status != tt.wantStatus || found.Reason != tt.wantReason {
				t.Errorf("A2AReady = %s/%s, want %s/%s", found.Status, found.Reason, tt.wantStatus, tt.wantReason)
			}
		})
	}
}

func TestSyncAgentWorkerSecretReadError(t *testing.T) {
	fw := fakekubeadp.New("test-token")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: fw.URL(),
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("test-token")},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					return errors.New("simulated secret read failure")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{Client: cl, Scheme: scheme}
	_, err := r.syncAgentWorker(context.Background(), agent)
	if err == nil || !strings.Contains(err.Error(), "simulated secret read failure") {
		t.Fatalf("expected the secret read error to be returned, got: %v", err)
	}
	if len(fw.Requests()) != 0 {
		t.Errorf("expected no worker calls after a secret read failure, got %d", len(fw.Requests()))
	}
}

func TestSyncAgentWorkerSecretNotFoundWaits(t *testing.T) {
	fw := fakekubeadp.New("test-token")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: fw.URL(),
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		Build()

	r := &AgentReconciler{Client: cl, Scheme: scheme}
	interval, err := r.syncAgentWorker(context.Background(), agent)
	if err != nil {
		t.Fatalf("expected a wait for a missing secret, got error: %v", err)
	}
	if interval <= 0 {
		t.Errorf("expected a positive requeue interval for a missing secret, got %v", interval)
	}
	if len(fw.Requests()) != 0 {
		t.Errorf("expected no worker calls when the secret is missing, got %d", len(fw.Requests()))
	}
}

// TestSyncAgentWorker_QuotaOKNoProviderQuota: an engine without a provider
// quota (a snapshot without windows) is shown on the Agent as the QuotaOK
// condition False, with a reason that names the agent and the engine instead
// of "cannot be read".
func TestSyncAgentWorker_QuotaOKNoProviderQuota(t *testing.T) {
	fw := fakekubeadp.New("test-token")
	defer fw.Close()
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{{
		Engine:     "opencode",
		AccountKey: "default",
		FetchedAt:  time.Now().UTC().Format(time.RFC3339),
	}}, nil)

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{Enforcement: kubeadpv1alpha1.QuotaEnforcementStrict},
			},
		},
		Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Engine: "opencode"},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("test-token")},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	if _, err := r.syncAgentWorker(context.Background(), agent); err != nil {
		t.Fatalf("syncAgentWorker failed: %v", err)
	}

	cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaOK)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "NoProviderQuota" {
		t.Fatalf("expected QuotaOK=False with reason NoProviderQuota, got %+v", cond)
	}
	for _, want := range []string{"test-agent", "opencode"} {
		if !strings.Contains(cond.Message, want) {
			t.Fatalf("condition message %q must name %s", cond.Message, want)
		}
	}
	if strings.Contains(cond.Message, "cannot be read") {
		t.Fatalf("the condition must not say the quota cannot be read: %q", cond.Message)
	}
}

// TestSetQuotaOKCondition covers every state of the provider quota condition.
func TestSetQuotaOKCondition(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	reading := func(age time.Duration) *kubeadp.QuotaSnapshot {
		return &kubeadp.QuotaSnapshot{
			FetchedAt: now.Add(-age).Format(time.RFC3339),
			Windows:   []kubeadp.QuotaWindow{{Name: "five_hour", UsedPercent: 10, RemainingPercent: 90}},
		}
	}
	tests := []struct {
		name    string
		snap    *kubeadp.QuotaSnapshot
		blocked bool
		status  metav1.ConditionStatus
		reason  string
	}{
		{"no reading", nil, false, metav1.ConditionFalse, "ProviderQuotaUnreadable"},
		{"old reading", reading(10 * time.Hour), false, metav1.ConditionFalse, "ProviderQuotaUnreadable"},
		{"no quota source", &kubeadp.QuotaSnapshot{}, false, metav1.ConditionFalse, "NoProviderQuota"},
		{"over the limit", reading(time.Minute), true, metav1.ConditionFalse, "ProviderQuotaExceeded"},
		{"within the limits", reading(time.Minute), false, metav1.ConditionTrue, "ProviderQuotaOK"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{}
			agent.Name = "worker"
			agent.Status.Quota = &kubeadpv1alpha1.QuotaStatus{Blocked: tt.blocked, BlockedMessage: "over the weekly pace"}
			setQuotaOKCondition(agent, tt.snap, "claude-code", 6*time.Hour, now)
			cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaOK)
			if cond == nil || cond.Status != tt.status || cond.Reason != tt.reason || cond.Message == "" {
				t.Fatalf("got %+v, want %s/%s", cond, tt.status, tt.reason)
			}
		})
	}
}

func TestSyncRepositoriesCondition(t *testing.T) {
	r := &AgentReconciler{}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
	}
	// A stale condition from an earlier state is cleared, then set again.
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    AgentConditionRepositoriesReady,
		Status:  metav1.ConditionFalse,
		Reason:  ReasonRepositoryUnavailable,
		Message: "old/ctx: old reason",
	})
	r.syncRepositoriesCondition(agent, []string{"bad/ctx: cannot clone: authentication failed."})
	cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionRepositoriesReady)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != ReasonRepositoryUnavailable {
		t.Fatalf("want RepositoriesReady=False/%s, got %+v", ReasonRepositoryUnavailable, cond)
	}
	want := "bad/ctx: cannot clone: authentication failed."
	if cond.Message != want {
		t.Fatalf("message: want %q, got %q", want, cond.Message)
	}

	// Once every repository is checked out the condition is removed.
	r.syncRepositoriesCondition(agent, nil)
	if meta.FindStatusCondition(agent.Status.Conditions, AgentConditionRepositoriesReady) != nil {
		t.Fatalf("expected RepositoriesReady to be removed once every repo is checked out")
	}
}
