// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestConfigToResponseGoldenJSON(t *testing.T) {
	ttl := int32(3600)
	maxJobs := int32(10)
	created := metav1.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))

	cfg := &kubeadpv1alpha1.KubeadpConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "cluster",
			CreationTimestamp: created,
			Generation:        3,
			Labels:            map[string]string{"env": "prod"},
		},
		Spec: kubeadpv1alpha1.KubeadpConfigSpec{
			SystemImage: &kubeadpv1alpha1.SystemImageConfig{
				Image:           "ghcr.io/cjblackout/kubeadp:v1",
				ImagePullPolicy: corev1.PullIfNotPresent,
			},
			Cleanup: &kubeadpv1alpha1.CleanupConfig{
				TTLSecondsAfterFinished: &ttl,
				MaxRetainedJobs:         &maxJobs,
			},
			Proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy:  "http://proxy:8080",
				HttpsProxy: "https://proxy:8443",
				NoProxy:    "localhost",
			},
		},
	}

	got, err := json.Marshal(configToResponse(cfg))
	if err != nil {
		t.Fatalf("marshal configToResponse: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("unmarshal golden json: %v", err)
	}
	if parsed["name"] != "cluster" {
		t.Errorf("name = %v, want cluster", parsed["name"])
	}
	cleanup, _ := parsed["cleanup"].(map[string]any)
	if cleanup["ttlSecondsAfterFinished"] != float64(3600) || cleanup["maxRetainedJobs"] != float64(10) {
		t.Errorf("cleanup = %v, want ttl=3600 max=10", cleanup)
	}
	proxy, _ := parsed["proxy"].(map[string]any)
	if proxy["httpProxy"] != "http://proxy:8080" || proxy["httpsProxy"] != "https://proxy:8443" || proxy["noProxy"] != "localhost" {
		t.Errorf("proxy = %v, unexpected", proxy)
	}
}
