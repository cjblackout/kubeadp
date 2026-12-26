// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func makeCRD(name string, withTeamRef bool) *apiextensionsv1.CustomResourceDefinition {
	specProps := map[string]apiextensionsv1.JSONSchemaProps{}
	if withTeamRef {
		specProps["teamRef"] = apiextensionsv1.JSONSchemaProps{Type: "object"}
	}
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{
					Name:   "v1alpha1",
					Served: true,
					Schema: &apiextensionsv1.CustomResourceValidation{
						OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
							Type: "object",
							Properties: map[string]apiextensionsv1.JSONSchemaProps{
								"spec": {
									Type:       "object",
									Properties: specProps,
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestRunPreflight_FreshInstall(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(preflightScheme).Build()
	var buf bytes.Buffer
	if err := runPreflight(context.Background(), c, testInitLogger(&buf, "preflight")); err != nil {
		t.Fatalf("expected fresh install to pass, got: %v", err)
	}
	if !strings.Contains(buf.String(), "fresh install") {
		t.Fatalf("expected fresh install message, got: %q", buf.String())
	}
}

func TestRunPreflight_MissingAndOutdatedCRDs(t *testing.T) {
	c := fake.NewClientBuilder().
		WithScheme(preflightScheme).
		WithObjects(makeCRD("agents.kubeadp.io", false)).
		Build()
	var buf bytes.Buffer
	err := runPreflight(context.Background(), c, testInitLogger(&buf, "preflight"))
	if err == nil {
		t.Fatal("expected preflight to fail on missing/outdated CRDs")
	}
	msg := err.Error()
	for _, want := range []string{"teams.kubeadp.io", "a2apolicies.kubeadp.io", "outdated"} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected error %q to contain %q", msg, want)
		}
	}
}

func TestRunPreflight_AgentTeamRefChecks(t *testing.T) {
	objs := []client.Object{
		makeCRD("agents.kubeadp.io", true),
		makeCRD("teams.kubeadp.io", false),
		makeCRD("a2apolicies.kubeadp.io", false),
		&kubeadpv1alpha1.Team{
			ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "no-ref", Namespace: "default"},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "missing-team", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "ghost"},
			},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "valid", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "alpha"},
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(preflightScheme).WithObjects(objs...).Build()
	var buf bytes.Buffer
	err := runPreflight(context.Background(), c, testInitLogger(&buf, "preflight"))
	if err == nil {
		t.Fatal("expected preflight to fail for invalid Agents")
	}
	msg := err.Error()
	if !strings.Contains(msg, "default/no-ref: missing spec.teamRef") {
		t.Errorf("expected missing teamRef in error, got: %s", msg)
	}
	if !strings.Contains(msg, `default/missing-team: references missing Team "ghost"`) {
		t.Errorf("expected missing Team in error, got: %s", msg)
	}
	if strings.Contains(msg, "default/valid") {
		t.Errorf("did not expect valid agent in error, got: %s", msg)
	}
}

func TestRunPreflight_AllValid(t *testing.T) {
	objs := []client.Object{
		makeCRD("agents.kubeadp.io", true),
		makeCRD("teams.kubeadp.io", false),
		makeCRD("a2apolicies.kubeadp.io", false),
		&kubeadpv1alpha1.Team{
			ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "valid", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "alpha"},
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(preflightScheme).WithObjects(objs...).Build()
	var buf bytes.Buffer
	if err := runPreflight(context.Background(), c, testInitLogger(&buf, "preflight")); err != nil {
		t.Fatalf("expected preflight to pass, got: %v", err)
	}
}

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
