// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

func TestAdoptJobA2AIdentity_And_GCOrphans(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	now := time.Now()
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "adopted-1", Namespace: "agents", UID: "job-uid-1"},
	}
	adoptedSAName := a2a.JobSAName("direct-1")
	orphanSAName := a2a.JobSAName("orphan-1")

	objs := []runtime.Object{
		job,
		&corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{
				Name:              adoptedSAName,
				Namespace:         "agents",
				Labels:            map[string]string{unadoptedJobLabel: "direct-1"},
				CreationTimestamp: metav1.NewTime(now),
			},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:              adoptedSAName,
				Namespace:         "agents",
				Labels:            map[string]string{unadoptedJobLabel: "direct-1"},
				CreationTimestamp: metav1.NewTime(now),
			},
		},
		&corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{
				Name:              orphanSAName,
				Namespace:         "agents",
				Labels:            map[string]string{unadoptedJobLabel: "orphan-1"},
				CreationTimestamp: metav1.NewTime(now.Add(-time.Hour)),
			},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:              orphanSAName,
				Namespace:         "agents",
				Labels:            map[string]string{unadoptedJobLabel: "orphan-1"},
				CreationTimestamp: metav1.NewTime(now.Add(-time.Hour)),
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
	ctx := context.Background()

	if err := adoptJobA2AIdentity(ctx, c, scheme, job, "direct-1"); err != nil {
		t.Fatalf("adoptJobA2AIdentity: %v", err)
	}
	var adoptedSA corev1.ServiceAccount
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents", Name: adoptedSAName}, &adoptedSA); err != nil {
		t.Fatalf("get adopted SA: %v", err)
	}
	if len(adoptedSA.OwnerReferences) != 1 || adoptedSA.OwnerReferences[0].UID != job.UID {
		t.Fatalf("expected ownerReference to job, got %+v", adoptedSA.OwnerReferences)
	}

	if err := gcOrphanJobA2AIdentities(ctx, c, "agents", 30*time.Minute, now); err != nil {
		t.Fatalf("gcOrphanJobA2AIdentities: %v", err)
	}
	var orphanSA corev1.ServiceAccount
	err := c.Get(ctx, types.NamespacedName{Namespace: "agents", Name: orphanSAName}, &orphanSA)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected orphan SA to be deleted, got err=%v", err)
	}
}
