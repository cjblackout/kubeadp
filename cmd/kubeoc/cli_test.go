// Copyright Contributors to the KubeOpenCode project

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func TestJobLogsContainerFlag(t *testing.T) {
	cmd := newJobLogsCmd()
	f := cmd.Flags().Lookup("container")
	if f == nil {
		t.Fatal("expected --container flag on job logs command")
	}
	if f.Shorthand != "c" {
		t.Fatalf("expected shorthand -c, got %q", f.Shorthand)
	}
	if f.DefValue != "" {
		t.Fatalf("expected default container \"\", got %q", f.DefValue)
	}
}

func TestCheckActiveJobsForSuspend(t *testing.T) {
	runningJob := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-running", Namespace: "prod"},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "dev-agent"},
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{Phase: kubeopenv1alpha1.JobPhaseRunning},
	}
	completedJob := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-done", Namespace: "prod"},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "dev-agent"},
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{Phase: kubeopenv1alpha1.JobPhaseCompleted},
	}

	cWithActive := fake.NewClientBuilder().WithScheme(scheme).WithObjects(runningJob, completedJob).Build()
	if err := checkActiveJobsForSuspend(context.Background(), cWithActive, "prod", "dev-agent"); err == nil {
		t.Fatal("expected error when agent has active jobs")
	} else if !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected --force hint in error, got: %v", err)
	}

	cOnlyCompleted := fake.NewClientBuilder().WithScheme(scheme).WithObjects(completedJob).Build()
	if err := checkActiveJobsForSuspend(context.Background(), cOnlyCompleted, "prod", "dev-agent"); err != nil {
		t.Fatalf("expected no error when only completed jobs exist, got: %v", err)
	}

	suspendCmd := newAgentSuspendCmd()
	if suspendCmd.Flags().Lookup("force") == nil {
		t.Fatal("expected --force flag on agent suspend command")
	}
}

func TestResolveNamespaceFromKubeconfig(t *testing.T) {
	if got := resolveNamespace("explicit-ns"); got != "explicit-ns" {
		t.Fatalf("expected explicit-ns, got %q", got)
	}

	dir := t.TempDir()
	kcPath := filepath.Join(dir, "kubeconfig")
	kc := `apiVersion: v1
kind: Config
current-context: test-ctx
contexts:
- name: test-ctx
  context:
    cluster: test-cluster
    user: test-user
    namespace: custom-ns
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:6443
users:
- name: test-user
  user:
    token: dummy
`
	if err := os.WriteFile(kcPath, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}

	prevFlag := kubeconfigFlag
	prevCtx := contextFlag
	kubeconfigFlag = kcPath
	contextFlag = ""
	t.Cleanup(func() {
		kubeconfigFlag = prevFlag
		contextFlag = prevCtx
	})

	if got := resolveNamespace(""); got != "custom-ns" {
		t.Fatalf("expected custom-ns from kubeconfig context, got %q", got)
	}
}

func TestGetCommandIncludesRegistriesAndAgentSessions(t *testing.T) {
	if !strings.Contains(rootCmd.Long, "registries") {
		t.Fatal("expected rootCmd.Long to mention registries")
	}
	if !strings.Contains(rootCmd.Long, "agentsessions") {
		t.Fatal("expected rootCmd.Long to mention agentsessions")
	}

	getCmd := newGetCmd()
	found := false
	for _, sub := range getCmd.Commands() {
		if sub.Name() == "agentsessions" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected get agentsessions subcommand to be registered")
	}
}
