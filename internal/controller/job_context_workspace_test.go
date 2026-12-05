// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"encoding/json"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestProcessAllContexts_NonDefaultWorkspaceDir_FileMappingsMatchConfigMap(t *testing.T) {
	tests := []struct {
		name         string
		workspaceDir string
	}{
		{
			name:         "custom short workspaceDir",
			workspaceDir: "/ws",
		},
		{
			name:         "nested workspaceDir",
			workspaceDir: "/data/agent/ws",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &JobReconciler{}
			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job",
					Namespace: "default",
				},
				Spec: kubeadpv1alpha1.JobSpec{
					Description: ptr.To("Run task in custom workspace"),
					Contexts: []kubeadpv1alpha1.ContextItem{
						{
							Name: "inline-notes",
							Type: kubeadpv1alpha1.ContextTypeText,
							Text: "General context",
						},
						{
							Name:      "mounted-notes",
							Type:      kubeadpv1alpha1.ContextTypeText,
							Text:      "Mounted context",
							MountPath: "notes/info.md",
						},
					},
				},
			}
			cfg := agentConfig{
				workspaceDir: tt.workspaceDir,
			}

			cm, fileMounts, dirMounts, _, err := r.processAllContexts(context.Background(), job, cfg)
			if err != nil {
				t.Fatalf("processAllContexts() error = %v", err)
			}

			initContainer := buildContextInitContainer(cfg.workspaceDir, fileMounts, dirMounts, defaultSystemConfig())

			var fileMappingsJSON string
			for _, env := range initContainer.Env {
				if env.Name == "FILE_MAPPINGS" {
					fileMappingsJSON = env.Value
					break
				}
			}
			if fileMappingsJSON == "" {
				t.Fatalf("FILE_MAPPINGS env var not found in context-init container")
			}

			var mappings []struct {
				Key        string `json:"key"`
				TargetPath string `json:"targetPath"`
			}
			if err := json.Unmarshal([]byte(fileMappingsJSON), &mappings); err != nil {
				t.Fatalf("failed to unmarshal FILE_MAPPINGS: %v", err)
			}
			if len(mappings) == 0 {
				t.Fatalf("expected non-empty FILE_MAPPINGS")
			}

			for _, m := range mappings {
				if _, ok := cm.Data[m.Key]; !ok {
					t.Errorf("FILE_MAPPINGS key %q (targetPath=%q) missing from ConfigMap data", m.Key, m.TargetPath)
				}
			}
		})
	}
}
