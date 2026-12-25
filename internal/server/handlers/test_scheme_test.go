// Copyright Contributors to the kubeadp project

package handlers

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// newTestScheme creates a runtime.Scheme with core and kubeadp types registered.
func newTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = kubeadpv1alpha1.AddToScheme(s)
	return s
}

// containsSubstring reports whether substr occurs in s without using the
// strings package, so test expectations do not depend on import order.
func containsSubstring(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
