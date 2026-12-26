// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestReconcileServerCAConfigMapCreatesAndUpdates(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "uid-1"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	firstCA := []byte("first-ca-pem")
	if err := r.reconcileServerCAConfigMap(ctx, agent, firstCA); err != nil {
		t.Fatalf("create reconcile: %v", err)
	}

	var cm1 corev1.ConfigMap
	if err := c.Get(ctx, types.NamespacedName{Namespace: "ns", Name: ServerCAConfigMapName("ag")}, &cm1); err != nil {
		t.Fatalf("configmap not created: %v", err)
	}
	if cm1.Data[ServerCAKey] != "first-ca-pem" {
		t.Errorf("unexpected CA data: %q", cm1.Data[ServerCAKey])
	}
	if len(cm1.OwnerReferences) != 1 || cm1.OwnerReferences[0].Name != "ag" || cm1.OwnerReferences[0].Controller == nil || !*cm1.OwnerReferences[0].Controller {
		t.Errorf("configmap must be controlled by the agent: %+v", cm1.OwnerReferences)
	}

	// A changed CA (cert rotation) is picked up on the next reconcile.
	secondCA := []byte("second-ca-pem")
	if err := r.reconcileServerCAConfigMap(ctx, agent, secondCA); err != nil {
		t.Fatalf("update reconcile: %v", err)
	}
	var cm2 corev1.ConfigMap
	if err := c.Get(ctx, types.NamespacedName{Namespace: "ns", Name: ServerCAConfigMapName("ag")}, &cm2); err != nil {
		t.Fatalf("configmap not present after update: %v", err)
	}
	if cm2.Data[ServerCAKey] != "second-ca-pem" {
		t.Errorf("CA data must be refreshed: %q", cm2.Data[ServerCAKey])
	}
}

func TestReconcileServerCAConfigMapRemovesWhenTLSDisabled(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "uid-1"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	if err := r.reconcileServerCAConfigMap(ctx, agent, []byte("ca-pem")); err != nil {
		t.Fatalf("create reconcile: %v", err)
	}
	if err := r.reconcileServerCAConfigMap(ctx, agent, nil); err != nil {
		t.Fatalf("disable reconcile: %v", err)
	}

	var cm corev1.ConfigMap
	err := c.Get(ctx, types.NamespacedName{Namespace: "ns", Name: ServerCAConfigMapName("ag")}, &cm)
	if err == nil {
		t.Fatal("configmap must be removed when TLS is disabled")
	}
	if !apierrors.IsNotFound(err) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestServerCAFromSource(t *testing.T) {
	t.Cleanup(func() { SetServerCA("", "", "") })
	ctx := context.Background()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "server-tls", Namespace: "operator"},
		Data:       map[string][]byte{"ca.crt": []byte("ca-pem")},
	}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns"}}
	c := fake.NewClientBuilder().WithScheme(kubeadpTestScheme(t)).WithObjects(secret, agent).Build()
	r := &AgentReconciler{Client: c}

	for _, tc := range []struct {
		name, secret, key, want string
		wantErr                 bool
		wantAgents              int
	}{
		{name: "TLS is off"},
		{name: "the CA is read", secret: "server-tls", want: "ca-pem", wantAgents: 1},
		{name: "a Secret without the key means system roots", secret: "server-tls", key: "other.crt", wantAgents: 1},
		{name: "a missing Secret is an error", secret: "missing", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetServerCA(tc.secret, tc.key, "operator")
			got, err := serverCAFromSource(ctx, c)
			if (err != nil) != tc.wantErr || string(got) != tc.want {
				t.Errorf("serverCAFromSource() = %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
			if n := len(r.findAgentsForServerCA(ctx, secret)); n != tc.wantAgents {
				t.Errorf("a change of the Secret enqueues %d Agents, want %d", n, tc.wantAgents)
			}
		})
	}
}
