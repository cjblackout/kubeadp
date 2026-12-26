// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// racingClient lets another writer change the Agent right before the first update.
func racingClient(t *testing.T, race func(*kubeadpv1alpha1.Agent)) (client.Client, *kubeadpv1alpha1.Agent) {
	t.Helper()
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default", Generation: 1}}
	raced := false
	c := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(agent).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if !raced {
				raced = true
				var other kubeadpv1alpha1.Agent
				if err := c.Get(ctx, client.ObjectKeyFromObject(obj), &other); err != nil {
					t.Fatal(err)
				}
				race(&other)
				if err := c.Update(ctx, &other); err != nil {
					t.Fatal(err)
				}
			}
			return c.Update(ctx, obj, opts...)
		},
	}).Build()
	read := &kubeadpv1alpha1.Agent{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(agent), read); err != nil {
		t.Fatal(err)
	}
	return c, read
}

func TestUpdateSurvivesAWriteOfTheController(t *testing.T) {
	for name, update := range map[string]func(context.Context, client.Client, client.Object, func()) error{
		"field": updateField, "spec": updateSpec,
	} {
		t.Run(name, func(t *testing.T) {
			c, agent := racingClient(t, func(a *kubeadpv1alpha1.Agent) { a.Annotations = map[string]string{"controller": "wrote"} })
			if err := update(context.Background(), c, agent, func() { agent.Spec.Suspend = true }); err != nil {
				t.Fatal(err)
			}
			var got kubeadpv1alpha1.Agent
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(agent), &got); err != nil {
				t.Fatal(err)
			}
			if !got.Spec.Suspend || got.Annotations["controller"] != "wrote" {
				t.Fatalf("one of the two writes got lost: suspend %v, annotations %v", got.Spec.Suspend, got.Annotations)
			}
		})
	}
}

func TestUpdateSpecRefusesASpecThatSomebodyElseChanged(t *testing.T) {
	c, agent := racingClient(t, func(a *kubeadpv1alpha1.Agent) { a.Spec.Profile, a.Generation = "other", 2 })
	err := updateSpec(context.Background(), c, agent, func() { agent.Spec.Profile = "mine" })
	if !apierrors.IsConflict(err) {
		t.Fatalf("err = %v, want a conflict", err)
	}
	var got kubeadpv1alpha1.Agent
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(agent), &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Profile != "other" {
		t.Fatalf("the change of the other writer got lost: %q", got.Spec.Profile)
	}
}
