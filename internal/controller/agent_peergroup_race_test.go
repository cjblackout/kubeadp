// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestReconcileKubeadpSecretPeerGroupAlreadyExistsAttachesOwnerRef(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}

	agentA := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-a",
			Namespace: "default",
			UID:       types.UID("uid-a"),
		},
		Spec: kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
	}
	agentB := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-b",
			Namespace: "default",
			UID:       types.UID("uid-b"),
		},
		Spec: kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
	}

	secretName := KubeadpSecretNameFor(agentB)
	var getCalls int

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agentA, agentB).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if key.Name == secretName {
					getCalls++
					if getCalls == 1 {
						return apierrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, secretName)
					}
				}
				return cl.Get(ctx, key, obj, opts...)
			},
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetName() == secretName {
					// Simulate agent-a winning the create race right before agent-b's Create.
					winner := &corev1.Secret{
						ObjectMeta: metav1.ObjectMeta{
							Name:      secretName,
							Namespace: "default",
							OwnerReferences: []metav1.OwnerReference{
								{
									APIVersion: kubeadpv1alpha1.GroupVersion.String(),
									Kind:       "Agent",
									Name:       agentA.Name,
									UID:        agentA.UID,
								},
							},
						},
					}
					_ = cl.Create(ctx, winner)
					return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "secrets"}, secretName)
				}
				return cl.Create(ctx, obj, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{Client: c, Scheme: scheme}
	if err := r.reconcileKubeadpSecret(context.Background(), agentB); err != nil {
		t.Fatalf("reconcileKubeadpSecret failed: %v", err)
	}

	var secret corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: secretName}, &secret); err != nil {
		t.Fatalf("failed to get group Secret: %v", err)
	}
	foundB := false
	for _, ref := range secret.OwnerReferences {
		if ref.UID == agentB.UID {
			foundB = true
		}
	}
	if !foundB {
		t.Fatalf("expected agent-b OwnerReference on group Secret after AlreadyExists race, got %+v", secret.OwnerReferences)
	}
}
