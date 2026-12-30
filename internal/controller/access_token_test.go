// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	kubeadpfake "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

const testRunToken = "eyJhbGciOiJSUzI1NiJ9.controller-test-token.signature"

// serverTokenFeatures is the feature set of a current daemon: it accepts the
// token of a run and its server token (the token with the server audience of
// a run without spec.access).
var serverTokenFeatures = []string{"access.token", "access.server_token"}

// accessTokenRequests counts the recorded requests the fake worker saw for a
// method and path.
func accessTokenRequests(fw *kubeadpfake.Worker, method, path string) int {
	n := 0
	for _, r := range fw.Requests() {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

// tokenIssuingClient returns a fake client whose token subresource issues a
// deterministic token and records the last request.
func tokenIssuingClient(t *testing.T, scheme *runtime.Scheme, objs ...client.Object) (client.Client, *authenticationv1.TokenRequest) {
	t.Helper()
	last := &authenticationv1.TokenRequest{}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}, &kubeadpv1alpha1.AgentSession{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceCreate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, subResource client.Object, opts ...client.SubResourceCreateOption) error {
				if subResourceName != "token" {
					return c.SubResource(subResourceName).Create(ctx, obj, subResource, opts...)
				}
				req := subResource.(*authenticationv1.TokenRequest)
				sa := obj.(*corev1.ServiceAccount)
				if sa.Name == "" || sa.Namespace == "" {
					t.Fatalf("token request for unnamed service account")
				}
				req.DeepCopyInto(last)
				last.Name, last.Namespace = sa.Name, sa.Namespace
				req.Status.Token = testRunToken
				if len(req.Spec.Audiences) > 0 {
					req.Status.Token += "-" + strings.Join(req.Spec.Audiences, "-")
				}
				req.Status.ExpirationTimestamp = metav1.NewTime(time.Now().Add(time.Duration(accessTokenLifetime) * time.Second))
				return nil
			},
		}).
		Build()
	// Continue with the objects as stored, like a reconcile does.
	for _, obj := range objs {
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj); err != nil {
			t.Fatalf("get %s: %v", obj.GetName(), err)
		}
	}
	return c, last
}

func accessTestAgent(name, namespace string, features []string, workerURL string) *kubeadpv1alpha1.Agent {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
	}
	if workerURL != "" {
		agent.Status.URL = workerURL
	}
	if features != nil {
		agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{Features: features}
	}
	return agent
}

func accessTestSecret(agent *kubeadpv1alpha1.Agent) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretNameFor(agent), Namespace: agent.Namespace},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("worker-token")},
	}
}

func grantedAccessStatus(sa string) *kubeadpv1alpha1.AccessStatus {
	return &kubeadpv1alpha1.AccessStatus{
		ServiceAccountName: sa,
		Bindings: []kubeadpv1alpha1.AccessBinding{
			{Kind: "Role", Name: "view", State: kubeadpv1alpha1.AccessBindingGranted},
		},
	}
}

func TestAccessTokenRenewalDue(t *testing.T) {
	now := time.Now()
	fresh := map[string]string{
		accessTokenIssuedAtAnnotation:  now.Add(-time.Minute).UTC().Format(time.RFC3339),
		accessTokenExpiresAtAnnotation: now.Add(time.Duration(accessTokenLifetime) * time.Second).UTC().Format(time.RFC3339),
		accessTokenBootIDAnnotation:    "boot-1",
	}
	if accessTokenRenewalDue(fresh, "boot-1", now) {
		t.Fatalf("a fresh token must not be due for renewal")
	}
	if !accessTokenRenewalDue(nil, "boot-1", now) {
		t.Fatalf("missing annotations are due")
	}
	if !accessTokenRenewalDue(map[string]string{accessTokenIssuedAtAnnotation: "not-a-time", accessTokenExpiresAtAnnotation: "also-bad"}, "boot-1", now) {
		t.Fatalf("unparsable annotations are due")
	}
	// A changed daemon boot id renews at once.
	if !accessTokenRenewalDue(fresh, "boot-2", now) {
		t.Fatalf("a boot id change must renew the token")
	}
	if accessTokenRenewalDue(fresh, "", now) {
		t.Fatalf("an unknown boot id must not renew the token on every reconcile")
	}
	// Expired.
	expired := map[string]string{
		accessTokenIssuedAtAnnotation:  now.Add(-2 * time.Hour).UTC().Format(time.RFC3339),
		accessTokenExpiresAtAnnotation: now.Add(-time.Minute).UTC().Format(time.RFC3339),
	}
	if !accessTokenRenewalDue(expired, "boot-1", now) {
		t.Fatalf("an expired token is due")
	}
	// Less than a third of the lifetime left.
	late := map[string]string{
		accessTokenIssuedAtAnnotation:  now.Add(-2600 * time.Second).UTC().Format(time.RFC3339),
		accessTokenExpiresAtAnnotation: now.Add(1000 * time.Second).UTC().Format(time.RFC3339),
		accessTokenBootIDAnnotation:    "boot-1",
	}
	if !accessTokenRenewalDue(late, "boot-1", now) {
		t.Fatalf("a token with under a third of its lifetime left is due")
	}
}

func TestIssueRunAccessToken(t *testing.T) {
	scheme := accessTestScheme()
	c, last := tokenIssuingClient(t, scheme)
	spec, err := issueRunAccessToken(context.Background(), c, "team-a", "kubeadp-job-j1")
	if err != nil {
		t.Fatalf("issueRunAccessToken: %v", err)
	}
	if len(last.Spec.Audiences) != 0 {
		t.Fatalf("audiences = %v, want the default of the API server", last.Spec.Audiences)
	}
	if last.Spec.ExpirationSeconds == nil || *last.Spec.ExpirationSeconds != accessTokenLifetime {
		t.Fatalf("expiration seconds = %v, want %d", last.Spec.ExpirationSeconds, accessTokenLifetime)
	}
	if last.Name != "kubeadp-job-j1" || last.Namespace != "team-a" {
		t.Fatalf("token request names the wrong service account: %s/%s", last.Namespace, last.Name)
	}
	if spec.Token != testRunToken {
		t.Fatalf("spec token mismatch")
	}
	if spec.Namespace != "team-a" {
		t.Fatalf("spec namespace = %q", spec.Namespace)
	}
	if spec.ExpiresAt == "" {
		t.Fatalf("spec carries no expiry")
	}
}

func TestIssueRunServerToken(t *testing.T) {
	scheme := accessTestScheme()
	c, last := tokenIssuingClient(t, scheme)
	token, expires, err := issueRunServerToken(context.Background(), c, "team-a", "kubeadp-job-j1")
	if err != nil {
		t.Fatalf("issueRunServerToken: %v", err)
	}
	if len(last.Spec.Audiences) != 1 || last.Spec.Audiences[0] != a2a.DefaultServerAudience {
		t.Fatalf("audiences = %v, want [%s]", last.Spec.Audiences, a2a.DefaultServerAudience)
	}
	if last.Spec.ExpirationSeconds == nil || *last.Spec.ExpirationSeconds != accessTokenLifetime {
		t.Fatalf("expiration seconds = %v, want %d", last.Spec.ExpirationSeconds, accessTokenLifetime)
	}
	if token != testRunToken+"-"+a2a.DefaultServerAudience {
		t.Fatalf("token mismatch: %q", token)
	}
	if expires == "" {
		t.Fatalf("no expiry returned")
	}
}

func TestBuildRunTokenSpec(t *testing.T) {
	scheme := accessTestScheme()
	c, last := tokenIssuingClient(t, scheme)
	spec, err := buildRunTokenSpec(context.Background(), c, "team-a", "kubeadp-job-j1", true, true)
	if err != nil {
		t.Fatalf("buildRunTokenSpec: %v", err)
	}
	if spec.Token != testRunToken {
		t.Fatalf("the k8s token is missing")
	}
	if spec.ServerToken != testRunToken+"-"+a2a.DefaultServerAudience {
		t.Fatalf("the server token is missing or wrong")
	}
	if spec.ExpiresAt == "" || spec.Namespace != "team-a" {
		t.Fatalf("the spec is incomplete: %+v", spec)
	}
	if len(last.Spec.Audiences) != 0 {
		t.Fatalf("the k8s token request (issued last) must name no audience")
	}

	c2, last2 := tokenIssuingClient(t, scheme)
	spec2, err := buildRunTokenSpec(context.Background(), c2, "team-a", "kubeadp-job-j2", false, true)
	if err != nil {
		t.Fatalf("buildRunTokenSpec without access: %v", err)
	}
	if spec2.Token != "" {
		t.Fatalf("no k8s token without access")
	}
	if spec2.ServerToken == "" {
		t.Fatalf("every run gets the server token")
	}
	if len(last2.Spec.Audiences) != 1 || last2.Spec.Audiences[0] != a2a.DefaultServerAudience {
		t.Fatalf("without access only the server-audience request is issued, got %v", last2.Spec.Audiences)
	}
}

// TestBuildRunTokenSpecOldDaemon checks the 2026.12.2 behaviour of a daemon
// without the server-token capability: a payload with the Kubernetes token
// only for a run with granted access, and no payload (and no token request)
// for every other run.
func TestBuildRunTokenSpecOldDaemon(t *testing.T) {
	scheme := accessTestScheme()
	c, last := tokenIssuingClient(t, scheme)
	spec, err := buildRunTokenSpec(context.Background(), c, "team-a", "kubeadp-job-j1", true, false)
	if err != nil {
		t.Fatalf("buildRunTokenSpec (old daemon, access): %v", err)
	}
	if spec.Token != testRunToken {
		t.Fatalf("the k8s token is missing")
	}
	if spec.ServerToken != "" {
		t.Fatalf("an old daemon receives no server token")
	}
	if len(last.Spec.Audiences) != 0 {
		t.Fatalf("only the audience-less request is issued, got %v", last.Spec.Audiences)
	}

	c2, last2 := tokenIssuingClient(t, scheme)
	spec2, err := buildRunTokenSpec(context.Background(), c2, "team-a", "kubeadp-job-j2", false, false)
	if err != nil {
		t.Fatalf("buildRunTokenSpec (old daemon, no access): %v", err)
	}
	if spec2.Token != "" || spec2.ServerToken != "" {
		t.Fatalf("an old daemon gets no token without access: %+v", spec2)
	}
	if last2.Name != "" {
		t.Fatalf("no token request at all without access for an old daemon")
	}
}

func TestReconcileJobAccessTokenDeliversAndRenews(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	agent.Status.Worker.BootID = "boot-1"
	secret := accessTestSecret(agent)
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
			Annotations: map[string]string{
				accessTokenIssuedAtAnnotation:    time.Now().UTC().Format(time.RFC3339),
				accessTokenExpiresAtAnnotation:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				accessTokenBootIDAnnotation:      "boot-1",
				accessTokenK8sIssuedAtAnnotation: time.Now().UTC().Format(time.RFC3339),
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "job-abc",
			Access: grantedAccessStatus("kubeadp-job-job-1"),
		},
	}
	c, last := tokenIssuingClient(t, scheme, agent, secret, job)
	r := &JobReconciler{Client: c, Scheme: scheme}

	ctx := context.Background()
	// Fresh annotations with the same boot id: nothing to do, no token sent.
	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		t.Fatalf("reconcileJobAccessToken (fresh): %v", err)
	}
	if accessTokenRequests(fw, "PUT", "/api/v1/jobs/job-abc/access-token") != 0 {
		t.Fatalf("a fresh token must not be re-delivered")
	}

	// Age the annotations: the token is renewed and the fake stores it.
	job.Annotations[accessTokenIssuedAtAnnotation] = time.Now().Add(-1 * time.Hour).UTC().Format(time.RFC3339)
	job.Annotations[accessTokenExpiresAtAnnotation] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		t.Fatalf("reconcileJobAccessToken (renew): %v", err)
	}
	sent, ok := fw.JobAccessToken("job-abc")
	if !ok || sent.Token != testRunToken {
		t.Fatalf("the renewed token was not delivered, got %+v (ok=%v)", sent, ok)
	}
	if sent.ServerToken == "" {
		t.Fatalf("the renewed payload carries no server token: %+v", sent)
	}
	if _, ok := job.Annotations[accessTokenK8sIssuedAtAnnotation]; !ok {
		t.Fatalf("the k8s token delivery is not recorded")
	}
	if last.Name != "kubeadp-job-job-1" {
		t.Fatalf("the renewal requested a token for %q", last.Name)
	}
	if got := job.Annotations[accessTokenBootIDAnnotation]; got != "boot-1" {
		t.Fatalf("boot annotation = %q, want boot-1", got)
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != accessTokenReasonIssued {
		t.Fatalf("AccessToken condition = %+v, want True/Issued", cond)
	}
	if strings.Contains(cond.Message, testRunToken) {
		t.Fatalf("the token value must never appear in a condition message")
	}
}

func TestReconcileJobAccessTokenUnsupportedFeature(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	// The fake advertises no features (older daemon).
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})

	agent := accessTestAgent("orch-1", "default", []string{}, fw.URL())
	secret := accessTestSecret(agent)
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
			Annotations: map[string]string{
				accessTokenIssuedAtAnnotation:  time.Now().Add(-1 * time.Hour).UTC().Format(time.RFC3339),
				accessTokenExpiresAtAnnotation: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "job-abc",
			Access: grantedAccessStatus("kubeadp-job-job-1"),
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, secret, job)
	r := &JobReconciler{Client: c, Scheme: scheme}

	if err := r.reconcileJobAccessToken(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobAccessToken: %v", err)
	}
	if got, ok := fw.JobAccessToken("job-abc"); ok && got.Token != "" {
		t.Fatalf("an unsupported daemon must not receive a token")
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonUnsupported {
		t.Fatalf("AccessToken condition = %+v, want False/Unsupported", cond)
	}
}

func TestReconcileJobAccessTokenRevokesRemovedAccess(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})
	// Seed a delivered token with a real PUT so the revocation is observable.
	seedWorker, err := kubeadp.New(fw.URL(), "worker-token")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}
	if err := seedWorker.PutJobAccessToken(context.Background(), "job-abc", kubeadp.AccessTokenSpec{Token: testRunToken}); err != nil {
		t.Fatalf("seed fake token: %v", err)
	}

	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	secret := accessTestSecret(agent)
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
			Annotations: map[string]string{
				accessTokenIssuedAtAnnotation:    time.Now().UTC().Format(time.RFC3339),
				accessTokenExpiresAtAnnotation:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				accessTokenBootIDAnnotation:      "boot-1",
				accessTokenK8sIssuedAtAnnotation: time.Now().UTC().Format(time.RFC3339),
				accessTokenK8sStateAnnotation:    k8sStateGranted,
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			// Access removed from the spec.
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "job-abc",
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, secret, job)
	r := &JobReconciler{Client: c, Scheme: scheme}

	if err := r.reconcileJobAccessToken(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobAccessToken: %v", err)
	}
	got, ok := fw.JobAccessToken("job-abc")
	if !ok {
		t.Fatalf("the revocation must re-deliver to the daemon")
	}
	if got.Token != "" {
		t.Fatalf("the k8s token must be revoked on the daemon, got %q", got.Token)
	}
	if got.ServerToken == "" {
		t.Fatalf("the run keeps the token of its own account")
	}
	if _, ok := job.Annotations[accessTokenK8sIssuedAtAnnotation]; ok {
		t.Fatalf("the k8s token annotation must be cleared")
	}
	if job.Annotations[accessTokenIssuedAtAnnotation] == "" {
		t.Fatalf("the server token delivery stays recorded")
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonRevoked {
		t.Fatalf("AccessToken condition = %+v, want False/Revoked", cond)
	}
}

func TestReconcileJobAccessTokenWithoutAccessDeliversServerToken(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	agent.Status.Worker.BootID = "boot-1"
	secret := accessTestSecret(agent)
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			// No spec.access.
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "job-abc",
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, secret, job)
	r := &JobReconciler{Client: c, Scheme: scheme}

	if err := r.reconcileJobAccessToken(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobAccessToken: %v", err)
	}
	sent, ok := fw.JobAccessToken("job-abc")
	if !ok {
		t.Fatalf("the token payload was not delivered")
	}
	if sent.Token != "" {
		t.Fatalf("a job without access must not get a k8s token: %q", sent.Token)
	}
	if sent.ServerToken == "" {
		t.Fatalf("every run gets the server token")
	}
	if _, ok := job.Annotations[accessTokenK8sIssuedAtAnnotation]; ok {
		t.Fatalf("the k8s token annotation must not be set")
	}
	if job.Annotations[accessTokenIssuedAtAnnotation] == "" {
		t.Fatalf("the delivery must be recorded")
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != accessTokenReasonIssued {
		t.Fatalf("AccessToken condition = %+v, want True/Issued", cond)
	}
}

func TestReconcileSessionAccessTokenDelivers(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)

	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	secret := accessTestSecret(agent)
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sess-1",
			Namespace: "default",
			Annotations: map[string]string{
				accessTokenIssuedAtAnnotation:  time.Now().Add(-1 * time.Hour).UTC().Format(time.RFC3339),
				accessTokenExpiresAtAnnotation: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
				accessTokenBootIDAnnotation:    "boot-old",
			},
		},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{
			Access: grantedAccessStatus("kubeadp-session-sess-1"),
		},
	}
	agent.Status.Worker.BootID = "boot-new"
	c, _ := tokenIssuingClient(t, scheme, agent, secret, session)
	r := &AgentSessionReconciler{Client: c, Scheme: scheme}

	worker, err := kubeadp.New(fw.URL(), "worker-token")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}
	if err := r.reconcileSessionAccessToken(context.Background(), session, agent, worker); err != nil {
		t.Fatalf("reconcileSessionAccessToken: %v", err)
	}
	sent, ok := fw.SessionAccessToken("sess-1")
	if !ok || sent.Token != testRunToken {
		t.Fatalf("the session token was not delivered, got %+v (ok=%v)", sent, ok)
	}
	if got := session.Annotations[accessTokenBootIDAnnotation]; got != "boot-new" {
		t.Fatalf("boot annotation = %q, want boot-new (daemon restart forces renewal)", got)
	}
	cond := findCondition(session.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != accessTokenReasonIssued {
		t.Fatalf("AccessToken condition = %+v, want True/Issued", cond)
	}
	if strings.Contains(cond.Message, testRunToken) {
		t.Fatalf("the token value must never appear in a condition message")
	}

	// A condition lost in a refused status write comes back without a new token.
	issued := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	session.Annotations[accessTokenIssuedAtAnnotation] = issued
	if err := c.Update(context.Background(), session); err != nil {
		t.Fatalf("store the time of the token: %v", err)
	}
	session.Status.Conditions = nil
	if err := r.reconcileSessionAccessToken(context.Background(), session, agent, worker); err != nil {
		t.Fatalf("reconcile after the lost condition: %v", err)
	}
	cond = findCondition(session.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Fatalf("AccessToken condition = %+v, want True again", cond)
	}
	if got := session.Annotations[accessTokenIssuedAtAnnotation]; got != issued {
		t.Fatalf("a new token was issued at %q, want the one of %q", got, issued)
	}
}

func TestSessionApplyBodyEmbedsToken(t *testing.T) {
	scheme := accessTestScheme()
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, "http://127.0.0.1:1")
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{
			Access: grantedAccessStatus("kubeadp-session-sess-1"),
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, session)
	r := &AgentSessionReconciler{Client: c, Scheme: scheme}

	body, err := r.sessionApplyBody(context.Background(), session, agent, nil, "/workspace", SessionHindsightResolved{})
	if err != nil {
		t.Fatalf("sessionApplyBody: %v", err)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var wire struct {
		Name        string                  `json:"name"`
		AccessToken kubeadp.AccessTokenSpec `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if wire.AccessToken.Token != testRunToken || wire.Name != "sess-1" {
		t.Fatalf("the payload must hold the session configuration and its token, got name %q", wire.Name)
	}
	if wire.AccessToken.ServerToken == "" {
		t.Fatalf("the payload carries no server token")
	}
	if strings.Contains(SessionConfigHashWithHindsight(agent, session, "/workspace", SessionHindsightResolved{}), testRunToken) {
		t.Fatalf("the token must not enter the configuration hash")
	}
}

func TestSessionApplyBodyWithoutAccessEmbedsServerTokenOnly(t *testing.T) {
	scheme := accessTestScheme()
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, "http://127.0.0.1:1")
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, session)
	r := &AgentSessionReconciler{Client: c, Scheme: scheme}

	body, err := r.sessionApplyBody(context.Background(), session, agent, nil, "/workspace", SessionHindsightResolved{})
	if err != nil {
		t.Fatalf("sessionApplyBody: %v", err)
	}
	if body.AccessToken == nil {
		t.Fatalf("every run's apply payload carries its server token")
	}
	if body.AccessToken.Token != "" {
		t.Fatalf("no k8s token without access: %q", body.AccessToken.Token)
	}
	if body.AccessToken.ServerToken == "" {
		t.Fatalf("the server token is required")
	}
}

// A failing token request must neither stop the reconcile of the run nor lose
// status that is not saved yet; recording a delivery must keep it too.
func TestAccessTokenKeepsUnsavedStatus(t *testing.T) {
	scheme := accessTestScheme()
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"}}
	c, _ := tokenIssuingClient(t, scheme, job)
	ctx := context.Background()
	job.Status.JobID = "job-abc"
	run := jobAccessTokenRun(job)
	run.setIssued(true)
	spec := &kubeadp.AccessTokenSpec{Token: testRunToken, ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	if err := run.record(ctx, c, spec, true, "boot-1"); err != nil {
		t.Fatalf("record: %v", err)
	}
	if job.Status.JobID != "job-abc" || findCondition(job.Status.Conditions, AccessTokenCondition) == nil {
		t.Fatalf("recording the delivery lost unsaved status: %+v", job.Status)
	}
	if err := c.Status().Update(ctx, job); err != nil {
		t.Fatalf("the status update after the record must not conflict: %v", err)
	}
}

// The end of a run removes its bindings and token; a retry needs both again.
func TestRestoreJobAccessDeliversTheTokenAgain(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "done"})
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseCompleted,
			JobID:  "job-abc",
			Access: grantedAccessStatus("kubeadp-job-job-1"),
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, accessTestSecret(agent), job)
	r := &JobReconciler{Client: c, Scheme: scheme}
	if err := r.reconcileJobAccessToken(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobAccessToken: %v", err)
	}
	if _, ok := fw.JobAccessToken("job-abc"); ok {
		t.Fatalf("a finished Job must not get a token")
	}
	if err := r.restoreJobAccess(context.Background(), job); err != nil {
		t.Fatalf("restoreJobAccess: %v", err)
	}
	if got, ok := fw.JobAccessToken("job-abc"); !ok || got.Token != testRunToken || got.ServerToken == "" {
		t.Fatalf("the retried Job got no token: %+v (ok=%v)", got, ok)
	}
}

func TestReconcileJobAccessTokenRequestFailureIsReported(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	agent := accessTestAgent("orch-1", "default", []string{"access.token"}, fw.URL())
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "job-abc",
			Access: grantedAccessStatus("kubeadp-job-job-1"),
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(agent, accessTestSecret(agent), job).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceCreate: func(context.Context, client.Client, string, client.Object, client.Object, ...client.SubResourceCreateOption) error {
				return errors.New("forbidden")
			},
		}).Build()
	ctx := context.Background()
	if err := c.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatalf("get: %v", err)
	}
	r := &JobReconciler{Client: c, Scheme: scheme}
	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		t.Fatalf("a failed token request must not stop the reconcile: %v", err)
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonTokenRequestFailed {
		t.Fatalf("AccessToken condition = %+v, want False/TokenRequestFailed", cond)
	}
}

func TestAccessTokenPayloadNeverSerializedIntoEvents(t *testing.T) {
	// The payload struct is delivered to the daemon over the start request and
	// the access-token routes; a JSON round trip through those must carry it,
	// but a condition/event write never receives one. Guard the wire shape.
	raw, err := json.Marshal(kubeadp.AccessTokenSpec{Token: testRunToken, ExpiresAt: "2026-01-01T00:00:00Z", Namespace: "team-a"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"token", "expires_at", "namespace"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("wire key %s missing: %s", key, raw)
		}
	}
	if _, ok := decoded["server_token"]; ok {
		t.Fatalf("server_token must be omitted when empty: %s", raw)
	}
}

// TestIssueJobAccessTokenServerTokenIsConvenience checks that a failed request
// for the server token never holds up a start: a Job without granted access
// starts without it (pending), a Job with granted access still waits, and an
// older daemon without the capability gets no payload at all without access.
func TestIssueJobAccessTokenServerTokenIsConvenience(t *testing.T) {
	scheme := accessTestScheme()
	ctx := context.Background()

	// Without access: the Job starts with the entitlement and no token.
	{
		fw := kubeadpfake.New("worker-token")
		defer fw.Close()
		fw.SetFeatures(serverTokenFeatures)
		agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhasePending},
		}
		c := tokenRefusingClient(t, scheme, agent, accessTestSecret(agent), job)
		r := &JobReconciler{Client: c, Scheme: scheme}
		spec, err := r.issueJobAccessToken(ctx, job, agent)
		if err != nil {
			t.Fatalf("a failed server-token request must not hold up the start: %v", err)
		}
		if spec == nil || spec.Token != "" || spec.ServerToken != "" {
			t.Fatalf("the start carries the entitlement without a token, got %+v", spec)
		}
		cond := findCondition(job.Status.Conditions, AccessTokenCondition)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonServerTokenPending {
			t.Fatalf("AccessToken condition = %+v, want False/ServerTokenPending", cond)
		}
	}

	// With granted access: the Job still waits for its token.
	{
		agent := accessTestAgent("orch-1", "default", serverTokenFeatures, "http://127.0.0.1:1")
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
			Spec: kubeadpv1alpha1.JobSpec{
				AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
				Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				Phase:  kubeadpv1alpha1.JobPhasePending,
				Access: grantedAccessStatus("kubeadp-job-job-1"),
			},
		}
		c := tokenRefusingClient(t, scheme, agent, accessTestSecret(agent), job)
		r := &JobReconciler{Client: c, Scheme: scheme}
		spec, err := r.issueJobAccessToken(ctx, job, agent)
		if err == nil {
			t.Fatalf("a Job with granted access must wait for its token")
		}
		if spec != nil {
			t.Fatalf("no payload while the token is refused, got %+v", spec)
		}
		cond := findCondition(job.Status.Conditions, AccessTokenCondition)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonTokenRequestFailed {
			t.Fatalf("AccessToken condition = %+v, want False/TokenRequestFailed", cond)
		}
	}

	// An older daemon without the capability: no payload without access.
	{
		agent := accessTestAgent("orch-1", "default", []string{"access.token"}, "http://127.0.0.1:1")
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhasePending},
		}
		c := tokenRefusingClient(t, scheme, agent, accessTestSecret(agent), job)
		r := &JobReconciler{Client: c, Scheme: scheme}
		spec, err := r.issueJobAccessToken(ctx, job, agent)
		if err != nil {
			t.Fatalf("no token request for an older daemon without access: %v", err)
		}
		if spec != nil {
			t.Fatalf("an older daemon receives no payload without access, got %+v", spec)
		}
		if findCondition(job.Status.Conditions, AccessTokenCondition) != nil {
			t.Fatalf("no condition for an older daemon without access")
		}
	}
}

// TestReconcileJobAccessTokenRevokesEvenWhenServerRequestFails checks that a
// failure to issue the server token never delays the revocation of the
// Kubernetes token.
func TestReconcileJobAccessTokenRevokesEvenWhenServerRequestFails(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
			Annotations: map[string]string{
				accessTokenIssuedAtAnnotation:    time.Now().UTC().Format(time.RFC3339),
				accessTokenExpiresAtAnnotation:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				accessTokenBootIDAnnotation:      "boot-1",
				accessTokenK8sIssuedAtAnnotation: time.Now().UTC().Format(time.RFC3339),
				accessTokenK8sStateAnnotation:    k8sStateGranted,
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			// Access removed from the spec.
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "job-abc",
			Access: grantedAccessStatus("kubeadp-job-job-1"),
		},
	}
	c := tokenRefusingClient(t, scheme, agent, accessTestSecret(agent), job)
	ctx := context.Background()
	if err := c.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatalf("get: %v", err)
	}
	r := &JobReconciler{Client: c, Scheme: scheme}

	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		t.Fatalf("a failed server-token request must not stop the reconcile: %v", err)
	}
	got, ok := fw.JobAccessToken("job-abc")
	if !ok {
		t.Fatalf("the revocation must reach the daemon even though the request failed")
	}
	if got.Token != "" || got.ServerToken != "" {
		t.Fatalf("the revocation carries no token, got %+v", got)
	}
	if _, ok := job.Annotations[accessTokenK8sIssuedAtAnnotation]; ok {
		t.Fatalf("the k8s token annotation must be cleared")
	}
	if job.Annotations[accessTokenK8sStateAnnotation] != k8sStateRevoked {
		t.Fatalf("the k8s access state must be revoked, got %q", job.Annotations[accessTokenK8sStateAnnotation])
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonRevoked {
		t.Fatalf("AccessToken condition = %+v, want False/Revoked", cond)
	}
}

// TestReconcileJobAccessTokenKeepsRevokedCondition checks that a revoked
// access stays visible on the condition: the next reconciles must not flip
// the condition back to Issued.
func TestReconcileJobAccessTokenKeepsRevokedCondition(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	agent.Status.Worker.BootID = "boot-1"
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
			Annotations: map[string]string{
				accessTokenIssuedAtAnnotation:  time.Now().UTC().Format(time.RFC3339),
				accessTokenExpiresAtAnnotation: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
				accessTokenBootIDAnnotation:    "boot-1",
				accessTokenK8sStateAnnotation:  k8sStateRevoked,
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			// Access removed from the spec.
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "job-abc",
			Access: grantedAccessStatus("kubeadp-job-job-1"),
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, accessTestSecret(agent), job)
	ctx := context.Background()
	if err := c.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatalf("get: %v", err)
	}
	r := &JobReconciler{Client: c, Scheme: scheme}

	for i := 0; i < 2; i++ {
		if err := r.reconcileJobAccessToken(ctx, job); err != nil {
			t.Fatalf("reconcileJobAccessToken (revoked, round %d): %v", i+1, err)
		}
		cond := findCondition(job.Status.Conditions, AccessTokenCondition)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonRevoked {
			t.Fatalf("round %d: AccessToken condition = %+v, want False/Revoked", i+1, cond)
		}
	}
	if accessTokenRequests(fw, "PUT", "/api/v1/jobs/job-abc/access-token") != 0 {
		t.Fatalf("a recorded delivery must not be re-delivered")
	}

	// The renewal of the server token keeps the state too.
	for i := 0; i < 2; i++ {
		job.Annotations[accessTokenExpiresAtAnnotation] = time.Now().UTC().Format(time.RFC3339)
		if err := r.reconcileJobAccessToken(ctx, job); err != nil {
			t.Fatalf("renewal %d: %v", i+1, err)
		}
		if got := accessTokenRequests(fw, "PUT", "/api/v1/jobs/job-abc/access-token"); got != i+1 {
			t.Fatalf("renewal %d: %d deliveries", i+1, got)
		}
		if cond := findCondition(job.Status.Conditions, AccessTokenCondition); cond == nil || cond.Reason != accessTokenReasonRevoked {
			t.Fatalf("renewal %d: AccessToken condition = %+v, want Revoked", i+1, cond)
		}
	}
}

// TestReconcileJobAccessTokenKeepsRefusedCondition checks that a refused
// access stays visible on the condition as long as it is refused, even though
// the server token of the run is delivered.
func TestReconcileJobAccessTokenKeepsRefusedCondition(t *testing.T) {
	scheme := accessTestScheme()
	fw := kubeadpfake.New("worker-token")
	defer fw.Close()
	fw.SetFeatures(serverTokenFeatures)
	fw.AddJob(&kubeadp.Job{JobID: "job-abc", Status: "running"})
	agent := accessTestAgent("orch-1", "default", serverTokenFeatures, fw.URL())
	agent.Status.Worker.BootID = "boot-1"
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "orch-1"},
			Access:   &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "view"}}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "job-abc",
			Access: &kubeadpv1alpha1.AccessStatus{
				ServiceAccountName: "kubeadp-job-job-1",
				Bindings: []kubeadpv1alpha1.AccessBinding{
					{Kind: "Role", Name: "view", State: kubeadpv1alpha1.AccessBindingRefused, Reason: "the caller lacks bind on the role"},
				},
			},
		},
	}
	c, _ := tokenIssuingClient(t, scheme, agent, accessTestSecret(agent), job)
	ctx := context.Background()
	if err := c.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatalf("get: %v", err)
	}
	r := &JobReconciler{Client: c, Scheme: scheme}

	// First reconcile: the server token is delivered, the access is refused.
	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		t.Fatalf("reconcileJobAccessToken: %v", err)
	}
	if got, ok := fw.JobAccessToken("job-abc"); !ok || got.ServerToken == "" || got.Token != "" {
		t.Fatalf("the refused run gets its server token only, got %+v (ok=%v)", got, ok)
	}
	cond := findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonAccessRefused {
		t.Fatalf("AccessToken condition = %+v, want False/AccessRefused", cond)
	}
	if !strings.Contains(cond.Message, "the caller lacks bind on the role") {
		t.Fatalf("the condition must say why the access is refused: %q", cond.Message)
	}

	// Second reconcile: the refused state stays visible.
	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		t.Fatalf("reconcileJobAccessToken (refused, second): %v", err)
	}
	cond = findCondition(job.Status.Conditions, AccessTokenCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != accessTokenReasonAccessRefused {
		t.Fatalf("the refused access must stay visible, got %+v", cond)
	}
}

// tokenRefusingClient is a fake client whose token subresource refuses every
// request, like an admission policy denying the TokenRequest.
func tokenRefusingClient(t *testing.T, scheme *runtime.Scheme, objs ...client.Object) client.Client {
	t.Helper()
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}, &kubeadpv1alpha1.AgentSession{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceCreate: func(context.Context, client.Client, string, client.Object, client.Object, ...client.SubResourceCreateOption) error {
				return errors.New("forbidden")
			},
		}).
		Build()
	for _, obj := range objs {
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj); err != nil {
			t.Fatalf("get %s: %v", obj.GetName(), err)
		}
	}
	return c
}
