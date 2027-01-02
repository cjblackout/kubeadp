// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeworker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestMergeRunCredentialsPrecedence(t *testing.T) {
	envA, envB, envC := "TOKEN_A", "TOKEN_B", "TOKEN_C"
	proj := []kubeadpv1alpha1.Credential{
		{Name: "shared", Env: &envA, SecretRef: kubeadpv1alpha1.SecretReference{Name: "s-proj", Key: ptrStr("k")}},
		{Name: "proj-only", Env: &envB, SecretRef: kubeadpv1alpha1.SecretReference{Name: "s-proj-b", Key: ptrStr("k")}},
	}
	run := []kubeadpv1alpha1.Credential{
		{Name: "shared", Env: &envC, SecretRef: kubeadpv1alpha1.SecretReference{Name: "s-run", Key: ptrStr("k")}},
	}
	merged := mergeRunCredentials(proj, run, kubeadpv1alpha1.RunCredentialOriginJob)
	if len(merged) != 2 {
		t.Fatalf("len = %d, want 2", len(merged))
	}
	if merged[0].origin != kubeadpv1alpha1.RunCredentialOriginJob || merged[0].cred.SecretRef.Name != "s-run" {
		t.Fatalf("shared entry did not let job win: %+v", merged[0])
	}
	if merged[1].origin != kubeadpv1alpha1.RunCredentialOriginProject || merged[1].cred.Name != "proj-only" {
		t.Fatalf("proj-only entry wrong: %+v", merged[1])
	}
}

func TestRunCredsPolicyMatchesSharedFixtureAndAllowsAWS(t *testing.T) {
	raw, err := os.ReadFile("../../tests/run-creds-policy.json")
	if err != nil {
		t.Fatalf("read shared policy fixture: %v", err)
	}
	var fixture struct {
		DeniedEnvExact    []string `json:"denied_env_exact"`
		DeniedEnvPrefixes []string `json:"denied_env_prefixes"`
		AllowedMountRoots []string `json:"allowed_mount_roots"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse shared policy fixture: %v", err)
	}
	gotExact := make([]string, 0, len(deniedCredEnvExact))
	for k := range deniedCredEnvExact {
		gotExact = append(gotExact, k)
	}
	sort.Strings(gotExact)
	wantExact := append([]string(nil), fixture.DeniedEnvExact...)
	sort.Strings(wantExact)
	if !reflect.DeepEqual(gotExact, wantExact) {
		t.Fatalf("denied_env_exact drifted:\ngot:  %v\nwant: %v", gotExact, wantExact)
	}
	if !reflect.DeepEqual(deniedCredEnvPrefixes, fixture.DeniedEnvPrefixes) {
		t.Fatalf("denied_env_prefixes drifted:\ngot:  %v\nwant: %v", deniedCredEnvPrefixes, fixture.DeniedEnvPrefixes)
	}
	if !reflect.DeepEqual(allowedCredMountRoots, fixture.AllowedMountRoots) {
		t.Fatalf("allowed_mount_roots drifted:\ngot:  %v\nwant: %v", allowedCredMountRoots, fixture.AllowedMountRoots)
	}
	for _, awsVar := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION"} {
		if err := validateRunCredentialEnv(awsVar); err != nil {
			t.Errorf("expected %s to be allowed, got: %v", awsVar, err)
		}
	}
}

func TestValidateRunCredentialEnvAndMountPath(t *testing.T) {
	for _, bad := range []string{
		"PATH", "HOME", "LD_PRELOAD", "KUBEADP_API_TOKEN", "AGENT_RUN_X",
		"NODE_OPTIONS", "GIT_CONFIG_GLOBAL", "ANTHROPIC_API_KEY", "OPENAI_API_KEY",
		"KUBECONFIG", "123BAD", "a-b",
	} {
		if err := validateRunCredentialEnv(bad); err == nil {
			t.Errorf("expected env %q to be refused", bad)
		}
	}
	if err := validateRunCredentialEnv("SERVICE_API_TOKEN"); err != nil {
		t.Errorf("unexpected error for valid env: %v", err)
	}
	for _, bad := range []string{"/etc/passwd", "/etc/kubeadp-run/../passwd", "relative/path", "/etc/kubeadp-run"} {
		if err := validateRunCredentialMountPath(bad); err == nil {
			t.Errorf("expected mountPath %q to be refused", bad)
		}
	}
	if err := validateRunCredentialMountPath("/etc/kubeadp-run/api.pem"); err != nil {
		t.Errorf("unexpected error for valid mountPath: %v", err)
	}
}

func TestResolveRunCredentialsBinaryBase64AndMetaHash(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	binaryBytes := []byte{0x00, 0xff, 0xfe, 0x80, 0x01, 0x02}
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "bin-sec",
			Namespace:       "default",
			UID:             types.UID("uid-1234"),
			ResourceVersion: "42",
		},
		Data: map[string][]byte{
			"keystore.p12": binaryBytes,
			"bad-env":      []byte("a\x00b"),
			"text":         []byte("short-pw"),
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec).Build()

	mp := "/etc/kubeadp-run/keystore.p12"
	payload, _, hash, _, err := resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "ks", MountPath: &mp, SecretRef: kubeadpv1alpha1.SecretReference{Name: "bin-sec", Key: ptrStr("keystore.p12")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err != nil {
		t.Fatalf("binary file resolve failed: %v", err)
	}
	if payload.Items[0].ValueB64 == nil || *payload.Items[0].ValueB64 != base64.StdEncoding.EncodeToString(binaryBytes) {
		t.Fatalf("binary bytes were not base64-encoded intact: %+v", payload.Items[0])
	}

	// Non-UTF-8 or NUL value as env is refused.
	env := "MY_BIN_ENV"
	_, _, _, reason, err := resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "bad", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "bin-sec", Key: ptrStr("bad-env")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err == nil || reason != runCredsReasonInvalid {
		t.Fatalf("expected NUL env refusal, got reason=%q err=%v", reason, err)
	}

	// Hash must be built from UID+resourceVersion, not plain SHA-256 of value.
	rawSum := sha256.Sum256([]byte("short-pw"))
	if hash == hex.EncodeToString(rawSum[:]) {
		t.Fatalf("hash must not be plain SHA-256 of value")
	}
	_, _, hashText1, _, err := resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "pw", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "bin-sec", Key: ptrStr("text")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err != nil {
		t.Fatalf("text resolve failed: %v", err)
	}
	// Updating the Secret bumps resourceVersion even if the value is unchanged.
	var latestBin corev1.Secret
	if err := c.Get(context.Background(), types.NamespacedName{Name: "bin-sec", Namespace: "default"}, &latestBin); err != nil {
		t.Fatal(err)
	}
	latestBin.Data["note"] = []byte("v2")
	if err := c.Update(context.Background(), &latestBin); err != nil {
		t.Fatal(err)
	}
	_, _, hashText2, _, err := resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "pw", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "bin-sec", Key: ptrStr("text")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err != nil {
		t.Fatalf("text resolve 2 failed: %v", err)
	}
	if hashText1 == hashText2 {
		t.Fatalf("hash did not change when Secret resourceVersion changed")
	}
}

func TestResolveRunCredentialsMissingAndNoSecretLeak(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	secretVal := "ultra-secret-token-987654"
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "my-sec", Namespace: "default", UID: "u1", ResourceVersion: "1"},
		Data:       map[string][]byte{"present": []byte(secretVal)},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec).Build()

	env := "MY_SERVICE_TOKEN"
	_, statuses, _, reason, err := resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "missing-sec", Key: ptrStr("tok")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err == nil || reason != runCredsReasonSecretNotFound || !strings.Contains(err.Error(), "missing-sec") {
		t.Fatalf("missing secret: reason=%q err=%v", reason, err)
	}
	if statuses[0].State != kubeadpv1alpha1.RunCredentialStateMissing {
		t.Fatalf("status = %+v", statuses[0])
	}

	_, statuses, _, reason, err = resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "my-sec", Key: ptrStr("nope")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err == nil || reason != runCredsReasonKeyMissing || !strings.Contains(err.Error(), "nope") || !strings.Contains(err.Error(), "my-sec") {
		t.Fatalf("missing key: reason=%q err=%v", reason, err)
	}

	payload, statuses, hash, _, err := resolveRunCredentials(context.Background(), c, "default", []resolvedCredentialRef{
		{
			cred:   kubeadpv1alpha1.Credential{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "my-sec", Key: ptrStr("present")}},
			origin: kubeadpv1alpha1.RunCredentialOriginJob,
		},
	})
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	if strings.Contains(payload.String(), secretVal) {
		t.Fatalf("String() leaked secret value")
	}
	if strings.Contains(hash, secretVal) {
		t.Fatalf("hash leaked secret value")
	}
	stJSON, _ := json.Marshal(statuses)
	if strings.Contains(string(stJSON), secretVal) {
		t.Fatalf("status leaked secret value")
	}
}

func TestReconcileRunCredsDeliverRenewAndKeepAnnotationWhenUnreachable(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	fw := fakeworker.New("worker-token")
	fw.SetFeatures([]string{runCredsFeature})
	defer fw.Close()

	env := "MY_SERVICE_TOKEN"
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "app-sec", Namespace: "default", UID: "u-app", ResourceVersion: "1"},
		Data:       map[string][]byte{"token": []byte("value-v1")},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-a", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			Worker: &kubeadpv1alpha1.WorkerStatus{
				BootID:   "boot-1",
				Features: []string{runCredsFeature},
			},
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
			Credentials: []kubeadpv1alpha1.Credential{{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "app-sec", Key: ptrStr("token")}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{JobID: "wjob-1", Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	proj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj-a", Namespace: "default"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(job).WithObjects(sec, proj, agent, job).Build()
	worker, err := kubeadp.New(fw.URL(), "worker-token")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}
	fw.AddJob(&kubeadp.Job{JobID: "wjob-1", Status: "running", Project: "default"})

	save := func() error { return c.Status().Update(context.Background(), job) }
	if err := reconcileRunCreds(context.Background(), c, jobRunCredsRun(job), agent, worker, save); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	got, ok := fw.JobRunCreds("wjob-1")
	if !ok || len(got.Items) != 1 || got.Items[0].ValueB64 == nil || *got.Items[0].ValueB64 != base64.StdEncoding.EncodeToString([]byte("value-v1")) {
		t.Fatalf("delivered = %+v ok=%v", got, ok)
	}

	// A condition lost in a refused status write comes back without a new delivery.
	recorded := maps.Clone(job.Annotations)
	job.Status.Conditions = nil
	if err := reconcileRunCreds(context.Background(), c, jobRunCredsRun(job), agent, worker, save); err != nil {
		t.Fatalf("reconcile after the lost condition: %v", err)
	}
	if !meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.RunCredentialsCondition) || !maps.Equal(recorded, job.Annotations) {
		t.Fatalf("conditions = %+v, annotations = %v, want delivered and %v", job.Status.Conditions, job.Annotations, recorded)
	}

	// Update secret (RV changes) -> renewed automatically.
	var latestApp corev1.Secret
	if err := c.Get(context.Background(), types.NamespacedName{Name: "app-sec", Namespace: "default"}, &latestApp); err != nil {
		t.Fatal(err)
	}
	latestApp.Data["token"] = []byte("value-v2")
	if err := c.Update(context.Background(), &latestApp); err != nil {
		t.Fatal(err)
	}
	if err := reconcileRunCreds(context.Background(), c, jobRunCredsRun(job), agent, worker, save); err != nil {
		t.Fatalf("renew reconcile: %v", err)
	}
	got, _ = fw.JobRunCreds("wjob-1")
	if *got.Items[0].ValueB64 != base64.StdEncoding.EncodeToString([]byte("value-v2")) {
		t.Fatalf("expected renewed value-v2, got %q", *got.Items[0].ValueB64)
	}

	// Mark agent unreachable, remove credentials from running job: annotations MUST stay.
	agent.Status.Conditions = []metav1.Condition{{
		Type:   kubeadpv1alpha1.ConditionTypeWorkerReachable,
		Status: metav1.ConditionFalse,
		Reason: "Unreachable",
	}}
	if err := c.Update(context.Background(), agent); err != nil {
		t.Fatal(err)
	}
	job.Spec.Credentials = nil
	if err := reconcileRunCreds(context.Background(), c, jobRunCredsRun(job), agent, worker, save); err != nil {
		t.Fatalf("revoke unreachable reconcile: %v", err)
	}
	if job.Annotations[runCredsHashAnnotation] == "" {
		t.Fatalf("expected runCredsHashAnnotation to remain when agent is unreachable")
	}
}

func TestChildJobForkCopiesCredentialsReviewGetsNone(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	env := "MY_TOKEN"
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
			Project:     "proj-a",
			Credentials: []kubeadpv1alpha1.Credential{{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "api-sec", Key: ptrStr("k")}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{JobID: "wjob-parent"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(parent).Build()
	r := &JobReconciler{Client: c, Scheme: scheme}

	forkName, err := r.createForkedJob(context.Background(), parent, "abc1", "", "go on")
	if err != nil {
		t.Fatalf("createForkedJob: %v", err)
	}
	var fork kubeadpv1alpha1.Job
	if err := c.Get(context.Background(), types.NamespacedName{Name: forkName, Namespace: "default"}, &fork); err != nil {
		t.Fatalf("get fork: %v", err)
	}
	if len(fork.Spec.Credentials) != 1 || fork.Spec.Credentials[0].Name != "api" {
		t.Fatalf("fork must inherit parent credentials, got: %+v", fork.Spec.Credentials)
	}

	reviewName, err := r.createReviewJob(context.Background(), parent, "abc2", "", "")
	if err != nil {
		t.Fatalf("createReviewJob: %v", err)
	}
	var review kubeadpv1alpha1.Job
	if err := c.Get(context.Background(), types.NamespacedName{Name: reviewName, Namespace: "default"}, &review); err != nil {
		t.Fatalf("get review: %v", err)
	}
	if len(review.Spec.Credentials) != 0 {
		t.Fatalf("review must receive no credentials, got: %+v", review.Spec.Credentials)
	}
}

func TestRetrySendsCredentialsInlineAndDoesNotHit409Put(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	fw := fakeworker.New("worker-token")
	fw.SetFeatures([]string{runCredsFeature})
	defer fw.Close()

	env := "MY_RETRY_TOKEN"
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "retry-sec", Namespace: "default", UID: "u-ret", ResourceVersion: "1"},
		Data:       map[string][]byte{"tok": []byte("retry-secret-val")},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-a", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			Worker: &kubeadpv1alpha1.WorkerStatus{
				BootID:   "boot-1",
				Features: []string{runCredsFeature},
			},
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-retry", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
			Project:     "proj-a",
			Credentials: []kubeadpv1alpha1.Credential{{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "retry-sec", Key: ptrStr("tok")}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{JobID: "wjob-ret", Phase: kubeadpv1alpha1.JobPhaseCompleted},
	}
	proj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj-a", Namespace: "default"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(job).WithObjects(sec, proj, agent, job).Build()
	fw.AddJob(&kubeadp.Job{JobID: "wjob-ret", Status: "done", Project: "proj-a"})

	wc, err := kubeadp.New(fw.URL(), "worker-token")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}
	// Separate PUT on a finished job MUST return 409 Conflict like the real daemon.
	if err := wc.PutJobRunCreds(context.Background(), "wjob-ret", kubeadp.RunCredsPayload{}); err == nil {
		t.Fatalf("expected 409 Conflict for PUT /credentials on finished job")
	}

	r := &JobReconciler{Client: c, Scheme: scheme}
	creds, _, err := r.resolveJobRetryCreds(context.Background(), job, agent)
	if err != nil {
		t.Fatalf("resolveJobRetryCreds: %v", err)
	}
	if creds == nil || len(creds.Items) != 1 || creds.Items[0].ValueB64 == nil {
		t.Fatalf("expected inline credentials for retry, got: %+v", creds)
	}
	if _, err := executeWorkerAction(context.Background(), wc, "wjob-ret", kubeadpv1alpha1.JobActionRequest{Type: "retry", Prompt: "go"}, creds, true); err != nil {
		t.Fatalf("retry with inline credentials failed: %v", err)
	}
	got, ok := fw.JobRunCreds("wjob-ret")
	if !ok || len(got.Items) != 1 {
		t.Fatalf("fake worker did not receive inline retry credentials: ok=%v got=%+v", ok, got)
	}

	// Removing all credentials returns non-nil empty payload so daemon clears expected marker.
	job.Spec.Credentials = nil
	job.Annotations = map[string]string{runCredsHashAnnotation: "old"}
	empty, _, err := r.resolveJobRetryCreds(context.Background(), job, agent)
	if err != nil {
		t.Fatalf("resolveJobRetryCreds (empty): %v", err)
	}
	if empty == nil || len(empty.Items) != 0 {
		t.Fatalf("expected explicit empty payload to clear expected marker, got: %+v", empty)
	}
}
