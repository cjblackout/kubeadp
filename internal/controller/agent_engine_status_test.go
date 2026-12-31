// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestResolveEffectiveEngine(t *testing.T) {
	claude := kubeadpv1alpha1.AgentEngineClaudeCode
	oc := kubeadpv1alpha1.AgentEngineOpenCode

	tests := []struct {
		name       string
		agent      *kubeadpv1alpha1.Agent
		tmpl       *kubeadpv1alpha1.AgentTemplate
		clusterCfg *kubeadpv1alpha1.KubeadpConfig
		want       kubeadpv1alpha1.AgentEngine
	}{
		{
			name:  "defaults to opencode when nothing is configured",
			agent: &kubeadpv1alpha1.Agent{},
			want:  kubeadpv1alpha1.AgentEngineOpenCode,
		},
		{
			name: "uses agent spec.engine when set",
			agent: &kubeadpv1alpha1.Agent{
				Spec: kubeadpv1alpha1.AgentSpec{Engine: &claude},
			},
			want: kubeadpv1alpha1.AgentEngineClaudeCode,
		},
		{
			name:  "template engine used when agent engine omitted",
			agent: &kubeadpv1alpha1.Agent{},
			tmpl: &kubeadpv1alpha1.AgentTemplate{
				Spec: kubeadpv1alpha1.AgentTemplateSpec{Engine: &claude},
			},
			want: kubeadpv1alpha1.AgentEngineClaudeCode,
		},
		{
			name: "agent spec.engine overrides template engine",
			agent: &kubeadpv1alpha1.Agent{
				Spec: kubeadpv1alpha1.AgentSpec{Engine: &oc},
			},
			tmpl: &kubeadpv1alpha1.AgentTemplate{
				Spec: kubeadpv1alpha1.AgentTemplateSpec{Engine: &claude},
			},
			want: kubeadpv1alpha1.AgentEngineOpenCode,
		},
		{
			name:  "falls back to cluster agentDefaults.engine",
			agent: &kubeadpv1alpha1.Agent{},
			clusterCfg: &kubeadpv1alpha1.KubeadpConfig{
				Spec: kubeadpv1alpha1.KubeadpConfigSpec{
					AgentDefaults: &kubeadpv1alpha1.AgentDefaultsConfig{Engine: &claude},
				},
			},
			want: kubeadpv1alpha1.AgentEngineClaudeCode,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveEffectiveEngine(tc.agent, tc.tmpl, tc.clusterCfg); got != tc.want {
				t.Fatalf("ResolveEffectiveEngine() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUpdateAgentStatus_RecordsEffectiveEngine(t *testing.T) {
	claude := kubeadpv1alpha1.AgentEngineClaudeCode

	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)

	tests := []struct {
		name       string
		agent      *kubeadpv1alpha1.Agent
		clusterCfg *kubeadpv1alpha1.KubeadpConfig
		wantEngine kubeadpv1alpha1.AgentEngine
	}{
		{
			name: "no spec.engine defaults to opencode",
			agent: &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "agent-default", Namespace: "default"},
				Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
			},
			wantEngine: kubeadpv1alpha1.AgentEngineOpenCode,
		},
		{
			name: "explicit spec.engine recorded in status",
			agent: &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "agent-claude", Namespace: "default"},
				Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace", Engine: &claude},
			},
			wantEngine: kubeadpv1alpha1.AgentEngineClaudeCode,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			objs := []client.Object{tc.agent}
			if tc.clusterCfg != nil {
				objs = append(objs, tc.clusterCfg)
			}
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(objs...).
				WithStatusSubresource(tc.agent).
				Build()
			r := &AgentReconciler{Client: c, Scheme: scheme}
			if err := r.updateAgentStatus(context.Background(), tc.agent, nil); err != nil {
				t.Fatalf("updateAgentStatus() error = %v", err)
			}
			var got kubeadpv1alpha1.Agent
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(tc.agent), &got); err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			if got.Status.Engine != tc.wantEngine {
				t.Fatalf("Status.Engine = %q, want %q", got.Status.Engine, tc.wantEngine)
			}
		})
	}
}

func TestEngineChangedGuard_OldReleaseAgent(t *testing.T) {
	claude := kubeadpv1alpha1.AgentEngineClaudeCode
	oldAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy-claude", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
		Status:     kubeadpv1alpha1.AgentStatus{Engine: claude},
	}

	// Without spec.engine or cluster default, resolves to opencode != status.engine (claude-code).
	changed, msg := engineChangedGuard(oldAgent, nil, nil)
	if !changed {
		t.Fatalf("expected EngineChanged guard to trigger for old-release agent")
	}
	if msg == "" {
		t.Errorf("expected descriptive EngineChanged message")
	}

	// With cluster agentDefaults.engine matching status.engine, guard allows reconcile.
	clusterCfg := &kubeadpv1alpha1.KubeadpConfig{
		Spec: kubeadpv1alpha1.KubeadpConfigSpec{
			AgentDefaults: &kubeadpv1alpha1.AgentDefaultsConfig{Engine: &claude},
		},
	}
	if changed, _ := engineChangedGuard(oldAgent, nil, clusterCfg); changed {
		t.Errorf("expected guard to allow reconcile when agentDefaults.engine matches status.engine")
	}

	// With explicit spec.engine, guard allows switch.
	oc := kubeadpv1alpha1.AgentEngineOpenCode
	explicit := oldAgent.DeepCopy()
	explicit.Spec.Engine = &oc
	if changed, _ := engineChangedGuard(explicit, nil, nil); changed {
		t.Errorf("expected guard to allow reconcile when spec.engine is explicitly set")
	}
}
