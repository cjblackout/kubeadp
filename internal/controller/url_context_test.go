// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestURLContextOfAnAgentIsFetchedBeforeTheWorkerStarts(t *testing.T) {
	timeout := int32(60)
	items := []kubeadpv1alpha1.ContextItem{
		{Name: "API Spec", Type: kubeadpv1alpha1.ContextTypeURL, URL: &kubeadpv1alpha1.URLContext{Source: "https://example.com/spec.yaml"}},
		{Type: kubeadpv1alpha1.ContextTypeURL, MountPath: "docs/guide.md", URL: &kubeadpv1alpha1.URLContext{
			Source: "https://example.com/guide.md", Headers: map[string]string{"X-Team": "a"}, Timeout: &timeout,
			SecretRef: &kubeadpv1alpha1.URLSecretReference{Name: "docs"},
		}},
	}
	resolved, dirs, gits, err := processContextItems(contextsReconciler(t).Client, context.Background(), items, "ns", "/workspace")
	if err != nil || len(dirs)+len(gits) != 0 {
		t.Fatalf("dirs=%v gits=%v err=%v", dirs, gits, err)
	}
	data, files := buildContextConfigMapData(resolved, "/workspace")
	if len(files) != 1 || !strings.Contains(data[sanitizeConfigMapKey(files[0].filePath)], "/workspace/.kubeadp/contexts/API-Spec") {
		t.Fatalf("the instructions must name the file without a mountPath: %v %v", files, data)
	}

	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}}
	d := BuildServerDeployment(agent, agentConfig{workspaceDir: "/workspace", contexts: items}, defaultSystemConfig(), nil, nil, nil, nil, nil)
	var fetch []corev1.Container
	for _, c := range d.Spec.Template.Spec.InitContainers {
		if strings.HasPrefix(c.Name, "url-fetch-") {
			fetch = append(fetch, c)
		}
	}
	if len(fetch) != 2 {
		t.Fatalf("init containers: %+v", d.Spec.Template.Spec.InitContainers)
	}
	for name, want := range map[string]string{"URL_SOURCE": "https://example.com/guide.md", "URL_TARGET": "/workspace/docs/guide.md", "URL_TIMEOUT": "60", "URL_HEADERS": `{"X-Team":"a"}`} {
		if got, _ := envValue(fetch[1].Env, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !slices.ContainsFunc(fetch[1].Env, func(e corev1.EnvVar) bool {
		return e.Name == "URL_AUTH_TOKEN" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef.Name == "docs"
	}) {
		t.Errorf("the Secret must be used: %+v", fetch[1].Env)
	}

	items[1].MountPath = "/etc/guide.md"
	if _, _, _, err := processContextItems(contextsReconciler(t).Client, context.Background(), items, "ns", "/workspace"); err == nil {
		t.Error("a path outside the workspace must be refused")
	}
}
