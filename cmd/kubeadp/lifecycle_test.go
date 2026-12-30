// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRunPreDelete_IdempotentAndPreservesNonKubeadp(t *testing.T) {
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "j1",
			Namespace:  "default",
			Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer, "example.org/keep-me"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(predeleteScheme).WithObjects(job).Build()

	var buf bytes.Buffer
	if err := runPreDelete(context.Background(), c, testInitLogger(&buf, "pre-delete")); err != nil {
		t.Fatalf("first runPreDelete failed: %v", err)
	}

	var updated kubeadpv1alpha1.Job
	if err := c.Get(context.Background(), client.ObjectKey{Name: "j1", Namespace: "default"}, &updated); err != nil {
		t.Fatalf("expected Job to still exist: %v", err)
	}
	if len(updated.Finalizers) != 1 || updated.Finalizers[0] != "example.org/keep-me" {
		t.Fatalf("unexpected finalizers after pre-delete: %v", updated.Finalizers)
	}

	buf.Reset()
	if err := runPreDelete(context.Background(), c, testInitLogger(&buf, "pre-delete")); err != nil {
		t.Fatalf("second (idempotent) runPreDelete failed: %v", err)
	}
	if !strings.Contains(buf.String(), "nothing to do") {
		t.Fatalf("expected idempotent message, got: %q", buf.String())
	}
}
