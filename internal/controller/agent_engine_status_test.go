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
	agy := kubeadpv1alpha1.AgentEngineAntigravity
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
			name:  "falls back to cluster workerDefaults.defaultEngine",
			agent: &kubeadpv1alpha1.Agent{},
			clusterCfg: &kubeadpv1alpha1.KubeadpConfig{
				Spec: kubeadpv1alpha1.KubeadpConfigSpec{
					WorkerDefaults: &kubeadpv1alpha1.WorkerConfig{
						DefaultEngine: &agy,
					},
				},
			},
			want: kubeadpv1alpha1.AgentEngineAntigravity,
		},
		{
			name:  "template engine overrides cluster default",
			agent: &kubeadpv1alpha1.Agent{},
			tmpl: &kubeadpv1alpha1.AgentTemplate{
				Spec: kubeadpv1alpha1.AgentTemplateSpec{Engine: &claude},
			},
			clusterCfg: &kubeadpv1alpha1.KubeadpConfig{
				Spec: kubeadpv1alpha1.KubeadpConfigSpec{
					WorkerDefaults: &kubeadpv1alpha1.WorkerConfig{
						DefaultEngine: &agy,
					},
				},
			},
			want: kubeadpv1alpha1.AgentEngineClaudeCode,
		},
		{
			name: "agent spec.engine overrides template and cluster default",
			agent: &kubeadpv1alpha1.Agent{
				Spec: kubeadpv1alpha1.AgentSpec{Engine: &oc},
			},
			tmpl: &kubeadpv1alpha1.AgentTemplate{
				Spec: kubeadpv1alpha1.AgentTemplateSpec{Engine: &claude},
			},
			clusterCfg: &kubeadpv1alpha1.KubeadpConfig{
				Spec: kubeadpv1alpha1.KubeadpConfigSpec{
					WorkerDefaults: &kubeadpv1alpha1.WorkerConfig{
						DefaultEngine: &agy,
					},
				},
			},
			want: kubeadpv1alpha1.AgentEngineOpenCode,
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
	agy := kubeadpv1alpha1.AgentEngineAntigravity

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
		{
			name: "cluster workerDefaults.defaultEngine recorded when spec.engine omitted",
			agent: &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "agent-cluster-def", Namespace: "default"},
				Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
			},
			clusterCfg: &kubeadpv1alpha1.KubeadpConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
				Spec: kubeadpv1alpha1.KubeadpConfigSpec{
					WorkerDefaults: &kubeadpv1alpha1.WorkerConfig{DefaultEngine: &agy},
				},
			},
			wantEngine: kubeadpv1alpha1.AgentEngineAntigravity,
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
			if err := r.updateAgentStatus(context.Background(), tc.agent); err != nil {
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
