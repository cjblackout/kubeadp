// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func newHindsightTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	return s
}

func TestResolveProjectHindsightBankExplicitAndDefault(t *testing.T) {
	s := newHindsightTestScheme(t)
	projExplicit := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj-a", Namespace: "ns"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Hindsight: &kubeadpv1alpha1.ProjectHindsight{Bank: "custom-bank"},
		},
	}
	projDefault := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj-b", Namespace: "ns"},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(projExplicit, projDefault).Build()

	got, _, err := resolveProjectHindsight(context.Background(), c, "ns", "proj-a")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "custom-bank" {
		t.Fatalf("got %q, want %q", got, "custom-bank")
	}

	got, _, err = resolveProjectHindsight(context.Background(), c, "ns", "proj-b")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "proj-b" {
		t.Fatalf("got %q, want %q", got, "proj-b")
	}
}

func TestResolveProjectHindsightBankDoesNotSwallowErrors(t *testing.T) {
	s := newHindsightTestScheme(t)

	// NotFound error must be returned verbatim, never falling back to project name.
	cNotFound := fake.NewClientBuilder().WithScheme(s).Build()
	got, _, err := resolveProjectHindsight(context.Background(), cNotFound, "ns", "missing-proj")
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected NotFound error, got err=%v bank=%q", err, got)
	}
	if got != "" {
		t.Fatalf("expected empty bank on NotFound, got %q", got)
	}

	// Transient API error must be returned verbatim, never falling back to project name.
	boom := errors.New("apiserver unavailable")
	cErr := fake.NewClientBuilder().WithScheme(s).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return boom
		},
	}).Build()
	got, _, err = resolveProjectHindsight(context.Background(), cErr, "ns", "proj-a")
	if !errors.Is(err, boom) {
		t.Fatalf("expected transient error %v, got err=%v bank=%q", boom, err, got)
	}
	if got != "" {
		t.Fatalf("expected empty bank on error, got %q", got)
	}
}

func TestResolveSessionHindsightUsesProjectAndPropagatesErrors(t *testing.T) {
	s := newHindsightTestScheme(t)
	proj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "session-project", Namespace: "ns"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Hindsight: &kubeadpv1alpha1.ProjectHindsight{Bank: "special-bank"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(proj).Build()

	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "ns"
	agent.Spec.Projects = []kubeadpv1alpha1.ProjectReference{{Name: "first-project"}, {Name: "session-project"}}

	sess := &kubeadpv1alpha1.AgentSession{}
	sess.Namespace = "ns"
	sess.Spec.Project = "session-project"

	resolved, err := ResolveSessionHindsight(context.Background(), c, agent, sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resolved.Bank != "special-bank" {
		t.Fatalf("expected special-bank, got %q", resolved.Bank)
	}

	// Error reading Project must propagate, never fall back to project name.
	boom := apierrors.NewInternalError(errors.New("transient"))
	cErr := fake.NewClientBuilder().WithScheme(s).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*kubeadpv1alpha1.Project); ok {
				return boom
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	}).Build()
	resErr, err := ResolveSessionHindsight(context.Background(), cErr, agent, sess)
	if err == nil || resErr.Bank != "" {
		t.Fatalf("expected error and empty bank, got err=%v bank=%q", err, resErr.Bank)
	}

	// Missing project must return NotFound.
	sess.Spec.Project = "does-not-exist"
	cEmpty := fake.NewClientBuilder().WithScheme(s).Build()
	resNF, err := ResolveSessionHindsight(context.Background(), cEmpty, agent, sess)
	if !apierrors.IsNotFound(err) || resNF.Bank != "" {
		_ = schema.GroupResource{}
		t.Fatalf("expected NotFound and empty bank, got err=%v bank=%q", err, resNF.Bank)
	}
}

func TestBuildServerProjectBanksConfigMap(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "ns"},
	}
	banks := map[string]string{
		"proj-a": "bank-alpha",
		"repo-1": "bank-alpha",
		"proj-b": "proj-b",
	}
	cm := BuildServerProjectBanksConfigMap(agent, banks)
	if cm.Name != "my-agent-project-banks" {
		t.Fatalf("unexpected ConfigMap name: %q", cm.Name)
	}
	raw, ok := cm.Data[ProjectBanksFileName]
	if !ok {
		t.Fatalf("missing %s key", ProjectBanksFileName)
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if decoded["proj-a"] != "bank-alpha" || decoded["repo-1"] != "bank-alpha" || decoded["proj-b"] != "proj-b" {
		t.Fatalf("unexpected decoded map: %+v", decoded)
	}
}

func TestBuildServerCompactionConfigMap(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "ns"},
	}
	cm := BuildServerCompactionConfigMap(agent, []byte("[compaction]\nauto = true\n"))
	if cm.Name != "my-agent-compaction" {
		t.Fatalf("unexpected ConfigMap name: %q", cm.Name)
	}
	if cm.Namespace != "ns" {
		t.Fatalf("unexpected ConfigMap namespace: %q", cm.Namespace)
	}
	raw, ok := cm.Data[CompactionFileName]
	if !ok {
		t.Fatalf("missing %s key", CompactionFileName)
	}
	if raw != "[compaction]\nauto = true\n" {
		t.Fatalf("unexpected compaction content: %q", raw)
	}
}

func TestResolveSessionHindsightTurnSyncPrecedenceAndHash(t *testing.T) {
	tests := []struct {
		name    string
		session *kubeadpv1alpha1.SessionHindsight
		project *kubeadpv1alpha1.ProjectHindsight
		worker  *kubeadpv1alpha1.WorkerHindsightConfig
		want    bool
	}{
		{
			name: "default off when nothing set",
			want: false,
		},
		{
			name:   "worker turnSync true enables",
			worker: &kubeadpv1alpha1.WorkerHindsightConfig{TurnSync: boolPtr(true)},
			want:   true,
		},
		{
			name:   "worker enabled false disables turnSync true",
			worker: &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(false), TurnSync: boolPtr(true)},
			want:   false,
		},
		{
			name:    "project turnSync true overrides worker false",
			worker:  &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true), TurnSync: boolPtr(false)},
			project: &kubeadpv1alpha1.ProjectHindsight{TurnSync: boolPtr(true)},
			want:    true,
		},
		{
			name:    "project enabled false disables worker turnSync true",
			worker:  &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false)},
			want:    false,
		},
		{
			name:    "session enabled false overrides project turnSync true",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			session: &kubeadpv1alpha1.SessionHindsight{Enabled: boolPtr(false)},
			want:    false,
		},
		{
			name:    "session turnSync false overrides project and worker true",
			worker:  &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			session: &kubeadpv1alpha1.SessionHindsight{TurnSync: boolPtr(false)},
			want:    false,
		},
		{
			name:    "session enabled true and turnSync true override project enabled false",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false), TurnSync: boolPtr(false)},
			session: &kubeadpv1alpha1.SessionHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			want:    true,
		},
		{
			name:    "session turnSync true inherits project enabled false and stays off",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false)},
			session: &kubeadpv1alpha1.SessionHindsight{TurnSync: boolPtr(true)},
			want:    false,
		},
		{
			name:    "memory enabled defaults turn sync on when turnSync unset",
			session: &kubeadpv1alpha1.SessionHindsight{Enabled: boolPtr(true)},
			want:    true,
		},
		{
			name:    "project memory enabled defaults session turn sync on",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(true)},
			want:    true,
		},
		{
			name:   "worker memory enabled defaults session turn sync on",
			worker: &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true)},
			want:   true,
		},
		{
			name:    "memory enabled but explicit turnSync false stays off",
			session: &kubeadpv1alpha1.SessionHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(false)},
			want:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveSessionHindsightTurnSync(tc.session, tc.project, tc.worker)
			if got != tc.want {
				t.Fatalf("resolveSessionHindsightTurnSync() = %v, want %v", got, tc.want)
			}
		})
	}

	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "ns"
	s := &kubeadpv1alpha1.AgentSession{}
	s.Name = "sess-a"
	s.Namespace = "ns"
	hashOff := SessionConfigHashWithHindsight(agent, s, "/workspace", "proj-a", false)
	hashOn := SessionConfigHashWithHindsight(agent, s, "/workspace", "proj-a", true)
	if hashOff == hashOn {
		t.Fatalf("expected config hash to change when turnSync toggles, both were %s", hashOff)
	}
	s.Spec.Hindsight = &kubeadpv1alpha1.SessionHindsight{TurnSync: boolPtr(false)}
	renderedOff := renderSupervisorSessionWithHindsight(agent, s, "/workspace", "proj-a", false)
	if _, present := renderedOff.Env["AGENT_RUN_HINDSIGHT_TURN_SYNC"]; present {
		t.Fatalf("expected AGENT_RUN_HINDSIGHT_TURN_SYNC to be omitted when turnSync is false, got %+v", renderedOff.Env)
	}
}

func TestProjectSwitchesTheMemoryOfItsRuns(t *testing.T) {
	on, off := true, false
	c := fake.NewClientBuilder().WithScheme(newHindsightTestScheme(t)).WithObjects(&kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "quiet", Namespace: "ns"},
		Spec:       kubeadpv1alpha1.ProjectSpec{Hindsight: &kubeadpv1alpha1.ProjectHindsight{Enabled: &off}},
	}).Build()
	for _, tc := range []struct {
		name       string
		own        *bool
		mode, bank string
	}{
		{"the project decides", nil, "off", ""},
		{"the run wins", &on, "on", "quiet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := &kubeadpv1alpha1.AgentSession{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "ns"}}
			session.Spec.Project = "quiet"
			job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "ns"}}
			if tc.own != nil {
				session.Spec.Hindsight = &kubeadpv1alpha1.SessionHindsight{Enabled: tc.own}
				job.Spec.Hindsight = &kubeadpv1alpha1.JobHindsight{Enabled: tc.own}
			}
			got, err := ResolveSessionHindsight(context.Background(), c, nil, session)
			if err != nil || got.Bank != tc.bank {
				t.Fatalf("session bank = %q, %v; want %q", got.Bank, err, tc.bank)
			}
			_, memory, err := resolveProjectHindsight(context.Background(), c, "ns", "quiet")
			if err != nil {
				t.Fatal(err)
			}
			req := kubeadp.StartRequest{HindsightQuery: "q", HindsightBank: "quiet"}
			applyProjectHindsight(&req, job, memory)
			if req.Hindsight != tc.mode || req.HindsightBank != tc.bank || (req.HindsightQuery == "") != (tc.mode == "off") {
				t.Fatalf("request = %q bank %q query %q", req.Hindsight, req.HindsightBank, req.HindsightQuery)
			}
		})
	}
}
