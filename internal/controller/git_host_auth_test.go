// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func gm(name, repo, secret string) gitMount {
	return gitMount{contextName: name, repository: repo, ref: "main", mountPath: "/workspace/" + name, secretName: secret, depth: 1}
}

func TestGitCredentialsOnePerHostSeveralHostsAllowed(t *testing.T) {
	creds, err := planGitCredentials([]gitMount{
		gm("a", "https://github.com/o/a.git", "gh-token"),
		gm("b", "https://github.com/o/b.git", "gh-token"), // same host, same Secret: one credential
		gm("c", "https://gitlab.example.com/g/c.git", "gl-token"),
		gm("d", "git@github.com:o/d.git", "gh-token"), // ssh: not served
		gm("e", "https://example.com/o/e.git", ""),    // no Secret: anonymous
		gm("f", "HTTPS://GitLab.Example.com/g/f.git", "gl-token"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 2 || creds[0].host != "github.com" || creds[0].secretName != "gh-token" || creds[1].host != "gitlab.example.com" || creds[1].secretName != "gl-token" {
		t.Fatalf("credentials = %+v", creds)
	}
	if creds[0].tokenEnv() != "KUBEADP_GIT_TOKEN_0" || creds[1].tokenEnv() != "KUBEADP_GIT_TOKEN_1" {
		t.Fatalf("env names: %s %s", creds[0].tokenEnv(), creds[1].tokenEnv())
	}
}

func TestGitCredentialsTwoSecretsForOneHostAreRejected(t *testing.T) {
	_, err := planGitCredentials([]gitMount{
		gm("a", "https://github.com/o/a.git", "one"),
		gm("b", "https://github.com/o/b.git", "two"),
	})
	if err == nil || !strings.Contains(err.Error(), "one Secret per Git host") {
		t.Fatalf("expected an error naming the host rule, got %v", err)
	}
	// repo-sync validation reports it too
	if err := validateRepoSync("/workspace", []gitMount{gm("a", "https://github.com/o/a.git", "one"), gm("b", "https://github.com/o/b.git", "two")}); err == nil {
		t.Fatal("validateRepoSync must reject two Secrets for one host")
	}
	// two hosts with two Secrets are fine now (used to be "one token per Agent")
	if err := validateRepoSync("/workspace", []gitMount{gm("a", "https://github.com/o/a.git", "one"), gm("b", "https://gitlab.com/o/b.git", "two")}); err != nil {
		t.Fatalf("two hosts must be allowed: %v", err)
	}
}

func TestRepoSyncUsesTheTokenOfEachReposHost(t *testing.T) {
	plan := planRepoSync("/workspace", []gitMount{
		gm("gh", "https://github.com/o/a.git", "gh-token"),
		gm("gl", "https://gitlab.example.com/g/b.git", "gl-token"),
		gm("pub", "https://example.com/o/c.git", ""),
	})
	cfg := plan.renderConfig()
	if strings.Contains(cfg, "\ntoken_env") && !strings.Contains(cfg, "[[repo_sync.repos]]") {
		t.Fatalf("no file-level token any more: %s", cfg)
	}
	// each repo block carries its own token_env; the anonymous repo has none
	blocks := strings.Split(cfg, "[[repo_sync.repos]]")[1:]
	if len(blocks) != 3 {
		t.Fatalf("blocks = %d: %s", len(blocks), cfg)
	}
	if !strings.Contains(blocks[0], `token_env = "KUBEADP_GIT_TOKEN_0"`) || !strings.Contains(blocks[1], `token_env = "KUBEADP_GIT_TOKEN_1"`) || strings.Contains(blocks[2], "token_env") {
		t.Fatalf("per-repo token_env wrong:\n%s", cfg)
	}
	if !strings.Contains(blocks[0], `username_env = "KUBEADP_GIT_USERNAME_0"`) || !strings.Contains(blocks[1], `username_env = "KUBEADP_GIT_USERNAME_1"`) || strings.Contains(blocks[2], "username_env") {
		t.Fatalf("per-repo username_env wrong:\n%s", cfg)
	}
	for _, mode := range []string{"--once", "--loop"} {
		c := buildRepoSyncContainer(mode, "/bin/kubeadp-agent", "img", plan, "/workspace", nil, agentConfig{})
		var tokens, users []string
		for _, e := range c.Env {
			if strings.HasPrefix(e.Name, GitTokenEnvPrefix) {
				tokens = append(tokens, e.Name+"<-"+e.ValueFrom.SecretKeyRef.LocalObjectReference.Name+"/"+e.ValueFrom.SecretKeyRef.Key)
			}
			if strings.HasPrefix(e.Name, GitUsernameEnvPrefix) {
				users = append(users, e.Name+"<-"+e.ValueFrom.SecretKeyRef.LocalObjectReference.Name+"/"+e.ValueFrom.SecretKeyRef.Key)
			}
		}
		if strings.Join(tokens, ",") != "KUBEADP_GIT_TOKEN_0<-gh-token/password,KUBEADP_GIT_TOKEN_1<-gl-token/password" {
			t.Fatalf("token env of %s: %v", mode, tokens)
		}
		if strings.Join(users, ",") != "KUBEADP_GIT_USERNAME_0<-gh-token/username,KUBEADP_GIT_USERNAME_1<-gl-token/username" {
			t.Fatalf("username env of %s: %v", mode, users)
		}
	}
}

// The worker fetches a project's source itself; it needs the credentials too, and the job sandbox must
// not (it is not on the allow-list).
func TestWorkerGetsGitCredentialsButTheSandboxDoesNot(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns"}, Spec: kubeadpv1alpha1.AgentSpec{Port: 4096}}
	cfg := agentConfig{kubeadpImage: "kubeadp:v1", workspaceDir: "/workspace"}
	mounts := []gitMount{gm("gh", "https://github.com/o/a.git", "gh-token"), gm("gl", "https://gitlab.example.com/g/b.git", "gl-token")}
	d := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, mounts, nil)
	var server *struct{ env map[string]string }
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == "kubeadp-agent" || c.Name == ServerContainerName {
			server = &struct{ env map[string]string }{env: map[string]string{}}
			for _, e := range c.Env {
				if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
					server.env[e.Name] = e.ValueFrom.SecretKeyRef.Name + "/" + e.ValueFrom.SecretKeyRef.Key
				} else {
					server.env[e.Name] = e.Value
				}
			}
			break
		}
	}
	if server == nil {
		t.Fatal("server container not found")
	}
	if server.env["KUBEADP_GIT_TOKEN_0"] != "gh-token/password" || server.env["KUBEADP_GIT_TOKEN_1"] != "gl-token/password" || server.env["KUBEADP_GIT_USERNAME_0"] != "gh-token/username" {
		t.Fatalf("worker env: %v", server.env)
	}
	var entries []map[string]string
	if err := json.Unmarshal([]byte(server.env[GitCredentialsEnv]), &entries); err != nil || len(entries) != 2 || entries[0]["host"] != "github.com" || entries[1]["token_env"] != "KUBEADP_GIT_TOKEN_1" {
		t.Fatalf("KUBEADP_GIT_CREDENTIALS = %q (%v)", server.env[GitCredentialsEnv], err)
	}
	if strings.Contains(server.env["KUBEADP_SANDBOX_ENV_ALLOW"], "KUBEADP_GIT") {
		t.Fatalf("job sandbox must not see Git tokens: %s", server.env["KUBEADP_SANDBOX_ENV_ALLOW"])
	}
}

// A context configuration the controller refuses must be visible on the Agent (a condition), not only in
// the controller log.
func TestAgentShowsWhyItsContextsAreRejected(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "u"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace", ServiceAccountName: "sa",
			Contexts: []kubeadpv1alpha1.ContextItem{
				{Name: "a", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "a", Git: &kubeadpv1alpha1.GitContext{
					Repository: "https://github.com/o/a.git", SecretRef: &kubeadpv1alpha1.GitSecretReference{Name: "one"}}},
				{Name: "b", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "b", Git: &kubeadpv1alpha1.GitContext{
					Repository: "https://github.com/o/b.git", SecretRef: &kubeadpv1alpha1.GitSecretReference{Name: "two"}}},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Agent{}).WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "ns"}}).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "ag", Namespace: "ns"}})
	if err != nil {
		t.Fatalf("a rejected configuration is not a reconcile error (it would be retried with backoff): %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatalf("expected a slow requeue, got %+v", res)
	}
	var got kubeadpv1alpha1.Agent
	if err := c.Get(context.Background(), types.NamespacedName{Name: "ag", Namespace: "ns"}, &got); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeConfigValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidContexts" || !strings.Contains(cond.Message, "one Secret per Git host") {
		t.Fatalf("ConfigValid condition = %+v", cond)
	}
}

// An Agent without a resolvable workspaceDir (no value on the Agent and no
// templateRef) must land in a clear ConfigValid=False/InvalidWorkspaceDir
// condition instead of looping on the Deployment "mountPath: Required value".
func TestAgentWithoutWorkspaceDirHasInvalidWorkspaceDirCondition(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "u"},
		Spec:       kubeadpv1alpha1.AgentSpec{ServiceAccountName: "sa"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Agent{}).WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "ns"}}).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "ag", Namespace: "ns"}})
	if err != nil {
		t.Fatalf("a missing workspaceDir is not a reconcile error (it would be retried with backoff): %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatalf("expected a slow requeue, got %+v", res)
	}
	var got kubeadpv1alpha1.Agent
	if err := c.Get(context.Background(), types.NamespacedName{Name: "ag", Namespace: "ns"}, &got); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeConfigValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidWorkspaceDir" {
		t.Fatalf("ConfigValid condition = %+v", cond)
	}
	if !strings.Contains(cond.Message, "workspaceDir") {
		t.Fatalf("message should name workspaceDir, got %q", cond.Message)
	}
}
