// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/teams"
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
	runningJob := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-running", Namespace: "prod"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "dev-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	completedJob := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-done", Namespace: "prod"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "dev-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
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

func TestAgentQuotaCommandFlags(t *testing.T) {
	cmd := newAgentQuotaCmd()
	ns := cmd.Flags().Lookup("namespace")
	if ns == nil {
		t.Fatal("expected --namespace flag on agent quota command")
	}
	if ns.Shorthand != "n" {
		t.Fatalf("expected shorthand -n, got %q", ns.Shorthand)
	}
	if ns.DefValue != "" {
		t.Fatalf("expected default namespace \"\", got %q", ns.DefValue)
	}
	refresh := cmd.Flags().Lookup("refresh")
	if refresh == nil {
		t.Fatal("expected --refresh flag on agent quota command")
	}
	if refresh.DefValue != "false" {
		t.Fatalf("expected default refresh \"false\", got %q", refresh.DefValue)
	}
}

func TestAgentQuotaCommandRegistered(t *testing.T) {
	agentCmd := newAgentCmd()
	found := false
	for _, sub := range agentCmd.Commands() {
		if sub.Name() == "quota" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected agent quota subcommand to be registered")
	}
	if !strings.Contains(rootCmd.Long, "quota") {
		t.Fatal("expected rootCmd.Long to mention quota")
	}
}

func TestPrintAgentQuota(t *testing.T) {
	now := time.Now()
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{MaxJobStarts: ptr.To(int32(10)), WindowSeconds: ptr.To(int32(3600))},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			JobStartHistory: []kubeadpv1alpha1.JobStartRecord{
				{JobName: "fresh", StartTime: metav1.Time{Time: now}},
				{JobName: "thirty-minutes-ago", StartTime: metav1.Time{Time: now.Add(-30 * time.Minute)}},
				{JobName: "two-hours-ago", StartTime: metav1.Time{Time: now.Add(-2 * time.Hour)}},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()

	var buf bytes.Buffer
	if err := printAgentQuota(context.Background(), c, "default", "my-agent", false, &buf); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"Agent: default/my-agent", "job starts / 3600s", "Used%", "2", "10", "8"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected output to contain %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No Job start-rate quota") {
		t.Fatalf("did not expect no-quota message, got:\n%s", out)
	}

	noQuota := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "bare-agent", Namespace: "default"},
	}
	cNoQuota := fake.NewClientBuilder().WithScheme(scheme).WithObjects(noQuota).Build()
	var buf2 bytes.Buffer
	if err := printAgentQuota(context.Background(), cNoQuota, "default", "bare-agent", false, &buf2); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if !strings.Contains(buf2.String(), "No Job start-rate quota") {
		t.Fatalf("expected no-quota message, got:\n%s", buf2.String())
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

func TestRootLongMentionsTeamAndSession(t *testing.T) {
	for _, word := range []string{"team ls|describe", "session ls|get|start|stop|restart|logs"} {
		if !strings.Contains(rootCmd.Long, word) {
			t.Fatalf("expected rootCmd.Long to mention %q", word)
		}
	}
}

func TestTeamCommands(t *testing.T) {
	teamCmd := newTeamCmd()
	found := map[string]bool{}
	for _, sub := range teamCmd.Commands() {
		found[sub.Name()] = true
	}
	if !found["ls"] || !found["describe"] {
		t.Fatalf("expected team ls and team describe subcommands, got %v", found)
	}

	if f := newTeamLsCmd().Flags().Lookup("namespace"); f == nil || f.Shorthand != "n" {
		t.Fatal("expected -n namespace flag on team ls")
	}
	if f := newTeamLsCmd().Flags().Lookup("output"); f == nil || f.Shorthand != "o" {
		t.Fatal("expected -o output flag on team ls")
	}
	if err := newTeamDescribeCmd().ValidateArgs([]string{}); err == nil {
		t.Fatal("expected team describe to require an argument")
	}
}

func TestSessionCommands(t *testing.T) {
	sessionCmd := newSessionCmd()
	found := map[string]bool{}
	for _, sub := range sessionCmd.Commands() {
		found[sub.Name()] = true
	}
	for _, want := range []string{"ls", "get", "start", "stop", "restart", "logs"} {
		if !found[want] {
			t.Fatalf("expected session %s subcommand, got %v", want, found)
		}
	}

	if f := newSessionLogsCmd().Flags().Lookup("tail"); f == nil {
		t.Fatal("expected --tail flag on session logs")
	}
	if f := newSessionLsCmd().Flags().Lookup("namespace"); f == nil || f.Shorthand != "n" {
		t.Fatal("expected -n namespace flag on session ls")
	}
	if err := newSessionGetCmd().ValidateArgs([]string{}); err == nil {
		t.Fatal("expected session get to require an argument")
	}
}

func TestConditionStatus(t *testing.T) {
	if got := conditionStatus([]teams.Condition{{Type: "TeamValid", Status: "True", Reason: "AllMembersReady"}}); got != "Valid (AllMembersReady)" {
		t.Fatalf("conditionStatus = %q", got)
	}
	if got := conditionStatus([]teams.Condition{{Type: "TeamValid", Status: "False", Reason: "SomeMembersNotReady"}}); got != "Not Ready (SomeMembersNotReady)" {
		t.Fatalf("conditionStatus = %q", got)
	}
	if got := conditionStatus(nil); got != "Unknown" {
		t.Fatalf("conditionStatus(nil) = %q", got)
	}
}
