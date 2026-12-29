// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRunPreDeleteRemovesFinalizersOfAllKinds(t *testing.T) {
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: "j", Namespace: "ns", Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer, "other.example.org/keep"},
	}}
	sess := &kubeadpv1alpha1.AgentSession{ObjectMeta: metav1.ObjectMeta{
		Name: "s", Namespace: "ns", Finalizers: []string{kubeadpv1alpha1.AgentSessionFinalizer},
	}}
	team := &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{
		Name: "t", Namespace: "ns", Finalizers: []string{"kubeadp.io/team-members"},
	}}
	c := fake.NewClientBuilder().WithScheme(predeleteScheme).WithObjects(job, sess, team).Build()

	var out bytes.Buffer
	if err := runPreDelete(context.Background(), c, testInitLogger(&out, "pre-delete")); err != nil {
		t.Fatalf("runPreDelete: %v", err)
	}

	ctx := context.Background()
	var gotJob kubeadpv1alpha1.Job
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "j"}, &gotJob); err != nil {
		t.Fatal(err)
	}
	if len(gotJob.Finalizers) != 1 || gotJob.Finalizers[0] != "other.example.org/keep" {
		t.Errorf("job finalizers = %v, want only the foreign one", gotJob.Finalizers)
	}
	var gotSess kubeadpv1alpha1.AgentSession
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "s"}, &gotSess); err != nil {
		t.Fatal(err)
	}
	if len(gotSess.Finalizers) != 0 {
		t.Errorf("session finalizers = %v, want none", gotSess.Finalizers)
	}
	var gotTeam kubeadpv1alpha1.Team
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "t"}, &gotTeam); err != nil {
		t.Fatal(err)
	}
	if len(gotTeam.Finalizers) != 0 {
		t.Errorf("team finalizers = %v, want none", gotTeam.Finalizers)
	}
}
