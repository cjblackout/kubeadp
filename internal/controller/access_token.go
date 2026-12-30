// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// The operator issues a token of the run's own ServiceAccount for every run
// (Job or AgentSession) and hands it to the agent daemon, which places it in
// the run's private directory: a token with the audience kubeadp-server that
// the run's CLI uses on the operator REST API, and for a run whose spec.access
// was granted additionally a token without audience that the run's kubectl
// uses against the Kubernetes API. The tokens are renewed when less than a
// third of their lifetime is left and removed when the access is revoked or
// the run ends. The token values themselves never appear in a condition,
// event, log or error message.
//
// The server token is a convenience, not a condition for a start: when
// requesting it fails, a run without granted access starts without it and the
// reconcile delivers it later (reason ServerTokenPending); only a run with
// granted access waits (reason TokenRequestFailed), and a failed server-token
// request never delays the revocation of the Kubernetes token. The server
// token needs its own capability (access.server_token): a daemon without it
// (an image from before 2026.12.2) receives a payload only for a run with
// granted access, exactly as before.

const (
	// AccessTokenCondition reports the delivery state of a run's own API token.
	AccessTokenCondition = "AccessToken"

	accessTokenReasonIssued             = "Issued"
	accessTokenReasonUnsupported        = "Unsupported"
	accessTokenReasonRevoked            = "Revoked"
	accessTokenReasonAccessRefused      = "AccessRefused"
	accessTokenReasonServerTokenPending = "ServerTokenPending"
	accessTokenReasonTokenRequestFailed = "TokenRequestFailed"
	accessTokenReasonDeliveryFailed     = "DeliveryFailed"

	// accessTokenFeature is the daemon capability that accepts the token.
	accessTokenFeature = "access.token"
	// accessTokenServerTokenFeature is the daemon capability that accepts the
	// server token (audience kubeadp-server) of a run without spec.access. A
	// daemon without it is a 2026.12.2 image: for it, a payload is delivered
	// only for a run whose access was granted.
	accessTokenServerTokenFeature = "access.server_token"

	accessTokenIssuedAtAnnotation  = "kubeadp.io/access-token-issued-at"
	accessTokenExpiresAtAnnotation = "kubeadp.io/access-token-expires-at"
	accessTokenBootIDAnnotation    = "kubeadp.io/access-token-boot-id"
	// accessTokenK8sIssuedAtAnnotation records the delivery of the token
	// without audience (the one kubectl uses); the token with the server
	// audience has no separate record, it always rides along with the others.
	accessTokenK8sIssuedAtAnnotation = "kubeadp.io/access-token-k8s-issued-at"
	// accessTokenK8sStateAnnotation remembers the state of the Kubernetes
	// access of the run ("granted" or "revoked"), so the condition keeps
	// reporting a revoked access until the run ends.
	accessTokenK8sStateAnnotation = "kubeadp.io/access-token-k8s-state"

	k8sStateGranted = "granted"
	k8sStateRevoked = "revoked"

	// accessTokenLifetime is the requested token lifetime in seconds, the
	// longest the admission policy for the operator's TokenRequests allows.
	accessTokenLifetime = int64(3600)

	// accessTokenRetryBackoff requeues a start that waits for its token.
	accessTokenRetryBackoff = 30 * time.Second
	// accessTokenCallTimeout bounds one daemon call for a token.
	accessTokenCallTimeout = 10 * time.Second

	accessTokenServiceAccountCA = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
	defaultKubernetesServer     = "https://kubernetes.default.svc"

	// accessRuntimeVolumeName / accessRuntimeMountPath name the tmpfs volume
	// the agent pod provides as the daemon's per-run access token directory.
	accessRuntimeVolumeName = "kubeadp-access-runtime"
	accessRuntimeMountPath  = "/run/kubeadp-agent"
)

// accessTokenRun is the view of a Job or AgentSession the token code works on.
type accessTokenRun struct {
	obj        client.Object
	agentName  string
	saName     string
	spec       *kubeadpv1alpha1.AccessSpec
	status     *kubeadpv1alpha1.AccessStatus
	conditions *[]metav1.Condition
	put        func(context.Context, *kubeadp.Client, kubeadp.AccessTokenSpec) error
	remove     func(context.Context, *kubeadp.Client) error
}

func jobAccessTokenRun(job *kubeadpv1alpha1.Job) accessTokenRun {
	return accessTokenRun{
		obj:        job,
		agentName:  jobAgentName(job),
		saName:     a2a.JobSAName(job.Name),
		spec:       job.Spec.Access,
		status:     job.Status.Access,
		conditions: &job.Status.Conditions,
		put: func(ctx context.Context, w *kubeadp.Client, spec kubeadp.AccessTokenSpec) error {
			return w.PutJobAccessToken(ctx, job.Status.JobID, spec)
		},
		remove: func(ctx context.Context, w *kubeadp.Client) error {
			if job.Status.JobID == "" {
				return nil
			}
			return w.DeleteJobAccessToken(ctx, job.Status.JobID)
		},
	}
}

func sessionAccessTokenRun(session *kubeadpv1alpha1.AgentSession) accessTokenRun {
	return accessTokenRun{
		obj:        session,
		agentName:  session.Spec.AgentRef.Name,
		saName:     a2a.SessionSAName(session.Name),
		spec:       session.Spec.Access,
		status:     session.Status.Access,
		conditions: &session.Status.Conditions,
		put: func(ctx context.Context, w *kubeadp.Client, spec kubeadp.AccessTokenSpec) error {
			return w.PutSessionAccessToken(ctx, session.Name, spec)
		},
		remove: func(ctx context.Context, w *kubeadp.Client) error {
			return w.DeleteSessionAccessToken(ctx, session.Name)
		},
	}
}

func (run accessTokenRun) setCondition(status metav1.ConditionStatus, reason, message string) {
	setStatusConditionSanitized(run.conditions, metav1.Condition{
		Type:               AccessTokenCondition,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: run.obj.GetGeneration(),
	})
}

func (run accessTokenRun) setIssued(withAccess bool) {
	message := "The run received the token of its own account"
	if withAccess {
		message += "; its Kubernetes API token as well"
	}
	run.setCondition(metav1.ConditionTrue, accessTokenReasonIssued, message)
}

func (run accessTokenRun) setUnsupported() {
	run.setCondition(metav1.ConditionFalse, accessTokenReasonUnsupported,
		"The agent does not support access tokens of a run yet; update its image")
}

func (run accessTokenRun) setTokenRequestFailed() {
	run.setCondition(metav1.ConditionFalse, accessTokenReasonTokenRequestFailed,
		"Requesting the token of the run failed; retrying")
}

// setServerTokenPending reports that the server token (the token of the run's
// own account) has not been delivered yet; the run continues without it and
// the reconcile retries the request.
func (run accessTokenRun) setServerTokenPending() {
	run.setCondition(metav1.ConditionFalse, accessTokenReasonServerTokenPending,
		"The token of the run's own account is pending; the run continues without it")
}

// newK8sState is the state of the run's Kubernetes access after a delivery
// with withAccess, given the state before it; "" means the run was never
// granted access, so no state is recorded.
func newK8sState(withAccess bool, prev string) string {
	if withAccess {
		return k8sStateGranted
	}
	if prev != "" {
		return k8sStateRevoked
	}
	return ""
}

// setAccessState reports the state of the run: a delivered token of its own
// account, and for a run with spec.access the state of its Kubernetes access
// after the delivery (k8sState). A refused or a revoked access stays visible
// on the condition as long as it is refused or removed.
func (run accessTokenRun) setAccessState(withAccess bool, k8sState string) {
	if withAccess {
		run.setIssued(true)
		return
	}
	if reason := firstRefusedAccessReason(run.status); reason != "" {
		run.setCondition(metav1.ConditionFalse, accessTokenReasonAccessRefused,
			"The Kubernetes access of the run is refused: "+reason+"; it keeps the token of its own account")
		return
	}
	if k8sState == k8sStateRevoked {
		run.setCondition(metav1.ConditionFalse, accessTokenReasonRevoked,
			"The access of the run was revoked; the run keeps the token of its own account")
		return
	}
	run.setIssued(false)
}

// setRevoked turns an existing condition to Revoked; a run that never had a
// token gets no condition.
func (run accessTokenRun) setRevoked(message string) {
	if meta.FindStatusCondition(*run.conditions, AccessTokenCondition) != nil {
		run.setCondition(metav1.ConditionFalse, accessTokenReasonRevoked, message)
	}
}

// delivered reports whether the daemon may still hold a token of the run.
func (run accessTokenRun) delivered() bool {
	return run.obj.GetAnnotations()[accessTokenIssuedAtAnnotation] != "" ||
		meta.IsStatusConditionTrue(*run.conditions, AccessTokenCondition)
}

// k8sDelivered reports whether the token without audience (the one kubectl
// uses) was delivered to the daemon.
func (run accessTokenRun) k8sDelivered() bool {
	return run.obj.GetAnnotations()[accessTokenK8sIssuedAtAnnotation] != ""
}

// record stores when the delivered tokens expire, which daemon boot holds
// them and the state of the run's Kubernetes access; a nil spec removes the
// record. Only the annotations and the resource version of the object change,
// never its unsaved status.
func (run accessTokenRun) record(ctx context.Context, c client.Client, spec *kubeadp.AccessTokenSpec, withAccess bool, bootID string) error {
	annotations := maps.Clone(run.obj.GetAnnotations())
	if annotations == nil {
		annotations = map[string]string{}
	}
	prevState := annotations[accessTokenK8sStateAnnotation]
	delete(annotations, accessTokenIssuedAtAnnotation)
	delete(annotations, accessTokenExpiresAtAnnotation)
	delete(annotations, accessTokenBootIDAnnotation)
	delete(annotations, accessTokenK8sIssuedAtAnnotation)
	delete(annotations, accessTokenK8sStateAnnotation)
	if spec != nil {
		annotations[accessTokenIssuedAtAnnotation] = time.Now().UTC().Format(time.RFC3339)
		annotations[accessTokenExpiresAtAnnotation] = spec.ExpiresAt
		if bootID != "" {
			annotations[accessTokenBootIDAnnotation] = bootID
		}
		if withAccess {
			annotations[accessTokenK8sIssuedAtAnnotation] = time.Now().UTC().Format(time.RFC3339)
		}
		if state := newK8sState(withAccess, prevState); state != "" {
			annotations[accessTokenK8sStateAnnotation] = state
		}
	}
	if maps.Equal(annotations, run.obj.GetAnnotations()) {
		return nil
	}
	updated := run.obj.DeepCopyObject().(client.Object)
	updated.SetAnnotations(annotations)
	patch := client.MergeFromWithOptions(run.obj, client.MergeFromWithOptimisticLock{})
	if err := c.Patch(ctx, updated, patch); err != nil {
		return err
	}
	run.obj.SetAnnotations(updated.GetAnnotations())
	run.obj.SetResourceVersion(updated.GetResourceVersion())
	return nil
}

// apiServerURL returns the API server address as reachable from the agent pod.
func apiServerURL() string {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return defaultKubernetesServer
	}
	return "https://" + net.JoinHostPort(host, port)
}

// apiServerCA reads the cluster CA bundle the pod was started with.
func apiServerCA() string {
	ca, err := os.ReadFile(accessTokenServiceAccountCA)
	if err != nil {
		return ""
	}
	return string(ca)
}

// issueRunServerToken requests a token of the run's own ServiceAccount with
// the audience of the kubeadp server: the token the run's CLI presents on
// the operator REST API.
func issueRunServerToken(ctx context.Context, c client.Client, namespace, saName string) (string, string, error) {
	lifetime := accessTokenLifetime
	req := &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{
			ExpirationSeconds: &lifetime,
			Audiences:         []string{a2a.DefaultServerAudience},
		},
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: saName, Namespace: namespace}}
	if err := c.SubResource("token").Create(ctx, sa, req); err != nil {
		return "", "", err
	}
	if req.Status.Token == "" {
		return "", "", fmt.Errorf("the API server returned an empty token for service account %s", saName)
	}
	expires := req.Status.ExpirationTimestamp.Time
	if expires.IsZero() {
		expires = time.Now().Add(time.Duration(accessTokenLifetime) * time.Second)
	}
	return req.Status.Token, expires.UTC().Format(time.RFC3339), nil
}

// issueRunAccessToken requests a token for the run's own ServiceAccount. The
// request names no audience: the API server then uses its own.
func issueRunAccessToken(ctx context.Context, c client.Client, namespace, saName string) (*kubeadp.AccessTokenSpec, error) {
	lifetime := accessTokenLifetime
	req := &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &lifetime},
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: saName, Namespace: namespace}}
	if err := c.SubResource("token").Create(ctx, sa, req); err != nil {
		return nil, err
	}
	if req.Status.Token == "" {
		return nil, fmt.Errorf("the API server returned an empty token for service account %s", saName)
	}
	expires := req.Status.ExpirationTimestamp.Time
	if expires.IsZero() {
		expires = time.Now().Add(time.Duration(accessTokenLifetime) * time.Second)
	}
	return &kubeadp.AccessTokenSpec{
		Token:     req.Status.Token,
		ExpiresAt: expires.UTC().Format(time.RFC3339),
		Server:    apiServerURL(),
		CA:        apiServerCA(),
		Namespace: namespace,
	}, nil
}

// buildRunTokenSpec assembles the token payload of a run: the token with the
// audience of the kubeadp server when the daemon accepts it, and for a run
// whose spec.access was granted additionally the token without audience. The
// payload's expiry is the earlier of the two.
func buildRunTokenSpec(ctx context.Context, c client.Client, namespace, saName string, withAccess, serverToken bool) (*kubeadp.AccessTokenSpec, error) {
	spec := &kubeadp.AccessTokenSpec{
		Server:    apiServerURL(),
		CA:        apiServerCA(),
		Namespace: namespace,
	}
	if serverToken {
		token, serverExpires, err := issueRunServerToken(ctx, c, namespace, saName)
		if err != nil {
			return nil, err
		}
		spec.ServerToken, spec.ExpiresAt = token, serverExpires
	}
	if withAccess {
		k8s, err := issueRunAccessToken(ctx, c, namespace, saName)
		if err != nil {
			return nil, err
		}
		spec.Token = k8s.Token
		if spec.ExpiresAt == "" || k8s.ExpiresAt < spec.ExpiresAt {
			spec.ExpiresAt = k8s.ExpiresAt
		}
	}
	if spec.ExpiresAt == "" {
		spec.ExpiresAt = time.Now().UTC().Format(time.RFC3339)
	}
	return spec, nil
}

// emptyTokenSpec is the payload without a token. The daemon drops the files
// it delivered for the run (a revocation) or, at a start, creates the run
// directory without files, so the environment of the run is set and the token
// works as soon as it is delivered. The expiry is now, so the operator retries
// the request on the next reconcile.
func emptyTokenSpec(namespace string) *kubeadp.AccessTokenSpec {
	return &kubeadp.AccessTokenSpec{
		ExpiresAt: time.Now().UTC().Format(time.RFC3339),
		Server:    apiServerURL(),
		CA:        apiServerCA(),
		Namespace: namespace,
	}
}

// accessTokenRenewalDue decides from the annotations whether the token of a
// run must be renewed: on a daemon boot change (the files are gone), when the
// record is missing, or when less than a third of the lifetime is left.
func accessTokenRenewalDue(annotations map[string]string, bootID string, now time.Time) bool {
	issued, err := time.Parse(time.RFC3339, annotations[accessTokenIssuedAtAnnotation])
	if err != nil {
		return true
	}
	expires, err := time.Parse(time.RFC3339, annotations[accessTokenExpiresAtAnnotation])
	if err != nil {
		return true
	}
	if bootID != "" && annotations[accessTokenBootIDAnnotation] != bootID {
		return true
	}
	return !now.Before(expires.Add(-expires.Sub(issued) / 3))
}

func agentBootID(agent *kubeadpv1alpha1.Agent) string {
	if agent == nil || agent.Status.Worker == nil {
		return ""
	}
	return agent.Status.Worker.BootID
}

// accessTokenRunKind names the object kind of an access token run's owner for
// log lines; the typed objects carry no GroupVersionKind.
func accessTokenRunKind(run accessTokenRun) string {
	if _, ok := run.obj.(*kubeadpv1alpha1.AgentSession); ok {
		return "AgentSession"
	}
	return "Job"
}

// accessTokenRunKey identifies a run's owner in a repetition-control key.
func accessTokenRunKey(run accessTokenRun) string {
	return run.obj.GetNamespace() + "/" + run.obj.GetName()
}

// clearRunAccessToken removes the delivered token from the daemon best-effort
// and drops its record. A daemon that cannot be reached removes the files
// itself once the run ends, and the token dies with its ServiceAccount.
func clearRunAccessToken(ctx context.Context, c client.Client, run accessTokenRun) {
	if !run.delivered() {
		return
	}
	logger := log.FromContext(ctx)
	if run.agentName != "" {
		agent := &kubeadpv1alpha1.Agent{}
		err := c.Get(ctx, types.NamespacedName{Name: run.agentName, Namespace: run.obj.GetNamespace()}, agent)
		if err == nil && !meta.IsStatusConditionFalse(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable) {
			var worker *kubeadp.Client
			if worker, err = buildWorkerClientForAgent(ctx, c, agent); err == nil {
				callCtx, cancel := context.WithTimeout(ctx, accessTokenCallTimeout)
				err = run.remove(callCtx, worker)
				cancel()
			}
		}
		if err != nil && !apierrors.IsNotFound(err) && !kubeadp.IsNotFound(err) {
			logging.Fail(logger, logging.LevelWarn, "access-token-remove:"+accessTokenRunKey(run), "remove the access token of the run from the agent", err,
				logging.Object(accessTokenRunKind(run), run.obj.GetNamespace(), run.obj.GetName()), logging.Action("retry"), logging.Hint("the token stays valid on the worker until it expires"))
		}
	}
	if err := run.record(ctx, c, nil, false, ""); err != nil && !apierrors.IsNotFound(err) {
		logging.Fail(logger, logging.LevelWarn, "access-token-record-clear:"+accessTokenRunKey(run), "clear the access token annotations", err,
			logging.Object(accessTokenRunKind(run), run.obj.GetNamespace(), run.obj.GetName()), logging.Action("retry"), logging.Hint("the annotations are cleared on the next reconcile"))
	}
}

// reconcileRunAccessToken keeps the token of a run delivered, renewed or
// revoked and sets the AccessToken condition in memory. A failure is recorded
// in the condition and tried again on the next reconcile; it never holds up
// the caller. saveStatus persists the condition before the delivery is
// recorded, so a lost status write leads to a new delivery, not to a stale
// condition.
func reconcileRunAccessToken(
	ctx context.Context,
	c client.Client,
	run accessTokenRun,
	agent *kubeadpv1alpha1.Agent,
	worker *kubeadp.Client,
	saveStatus func() error,
) error {
	logger := log.FromContext(ctx)
	before := meta.FindStatusCondition(*run.conditions, AccessTokenCondition).DeepCopy()
	save := func() error {
		after := meta.FindStatusCondition(*run.conditions, AccessTokenCondition)
		if before != nil && after != nil && *before == *after {
			return nil
		}
		return saveStatus()
	}

	withAccess := accessEnabled(run.spec) &&
		firstRefusedAccessReason(run.status) == "" &&
		accessAllGranted(run.status)
	if agent == nil || agent.Status.Worker == nil {
		return nil
	}
	if !AgentHasFeature(agent, accessTokenFeature) {
		run.setUnsupported()
		return save()
	}
	// A daemon without the server-token capability (a 2026.12.2 image)
	// receives a payload only for a run whose access was granted; for every
	// other run nothing is delivered, exactly as before.
	serverToken := AgentHasFeature(agent, accessTokenServerTokenFeature)
	if !serverToken && !withAccess && !run.k8sDelivered() {
		return nil
	}
	if worker == nil || meta.IsStatusConditionFalse(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable) {
		return nil
	}
	bootID := agentBootID(agent)
	if !accessTokenRenewalDue(run.obj.GetAnnotations(), bootID, time.Now()) && run.k8sDelivered() == withAccess {
		// The delivery is recorded; a condition lost in a refused status write
		// comes back, and a refused or revoked access stays visible.
		run.setAccessState(withAccess, run.obj.GetAnnotations()[accessTokenK8sStateAnnotation])
		return save()
	}

	var spec *kubeadp.AccessTokenSpec
	var err error
	if serverToken || withAccess {
		spec, err = buildRunTokenSpec(ctx, c, run.obj.GetNamespace(), run.saName, withAccess, serverToken)
	} else {
		// An older daemon and a revoked access: no token request, the K8s
		// files are simply dropped.
		spec = emptyTokenSpec(run.obj.GetNamespace())
	}
	if err != nil {
		if withAccess {
			// A run whose access was granted waits for its token, as before.
			logReconcileFailure(logger, err, "request the token of the run", run.obj, logging.Action("retry"))
			run.setTokenRequestFailed()
			return save()
		}
		// The server token is a convenience, not a condition: the K8s token
		// is revoked even though the request failed, and the run stays
		// pending until the request succeeds.
		if run.k8sDelivered() {
			spec = emptyTokenSpec(run.obj.GetNamespace())
			if err := putToken(ctx, run, worker, *spec); err != nil {
				logReconcileFailure(logger, err, "deliver the token of the run", run.obj, logging.Action("retry"))
				run.setCondition(metav1.ConditionFalse, accessTokenReasonDeliveryFailed,
					"Delivering the token to the agent failed; retrying")
				return save()
			}
			run.setAccessState(withAccess, newK8sState(withAccess, run.obj.GetAnnotations()[accessTokenK8sStateAnnotation]))
			if err := save(); err != nil {
				return err
			}
			if err := run.record(ctx, c, spec, withAccess, bootID); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
				return err
			}
			return nil
		}
		logReconcileFailure(logger, err, "request the token of the run", run.obj, logging.Action("retry"))
		run.setServerTokenPending()
		return save()
	}
	if err := putToken(ctx, run, worker, *spec); err != nil {
		logReconcileFailure(logger, err, "deliver the token of the run", run.obj, logging.Action("retry"))
		run.setCondition(metav1.ConditionFalse, accessTokenReasonDeliveryFailed,
			"Delivering the token to the agent failed; retrying")
		return save()
	}
	run.setAccessState(withAccess, newK8sState(withAccess, run.obj.GetAnnotations()[accessTokenK8sStateAnnotation]))
	if err := save(); err != nil {
		return err
	}
	if err := run.record(ctx, c, spec, withAccess, bootID); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return err
	}
	return nil
}

// putToken delivers the token payload to the daemon with a bounded timeout.
func putToken(ctx context.Context, run accessTokenRun, worker *kubeadp.Client, spec kubeadp.AccessTokenSpec) error {
	callCtx, cancel := context.WithTimeout(ctx, accessTokenCallTimeout)
	defer cancel()
	return run.put(callCtx, worker, spec)
}

// issueJobAccessToken assembles the token payload of a Job about to start, so
// it exists before the run starts. It returns nil when the agent does not
// support the token, or when the agent is a 2026.12.2 image and the Job has
// no granted access: the run then starts without a payload, as before.
func (r *JobReconciler) issueJobAccessToken(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	agent *kubeadpv1alpha1.Agent,
) (*kubeadp.AccessTokenSpec, error) {
	run := jobAccessTokenRun(job)
	if !AgentHasFeature(agent, accessTokenFeature) {
		run.setUnsupported()
		return nil, nil
	}
	withAccess := accessEnabled(job.Spec.Access) &&
		firstRefusedAccessReason(job.Status.Access) == "" &&
		accessAllGranted(job.Status.Access)
	serverToken := AgentHasFeature(agent, accessTokenServerTokenFeature)
	if !serverToken && !withAccess {
		return nil, nil
	}
	spec, err := buildRunTokenSpec(ctx, r.Client, job.Namespace, run.saName, withAccess, serverToken)
	if err != nil {
		if withAccess {
			// A Job whose access was granted waits for its token, as before.
			run.setTokenRequestFailed()
			return nil, err
		}
		// The server token is a convenience, not a condition for a start: the
		// Job starts without it and the reconcile delivers it later. The
		// payload carries the entitlement without a token, so the daemon sets
		// the environment of the run at start and the token works as soon as
		// it arrives.
		run.setServerTokenPending()
		return emptyTokenSpec(job.Namespace), nil
	}
	return spec, nil
}

// reconcileJobAccessToken keeps the token payload of a running Job delivered
// and renewed.
func (r *JobReconciler) reconcileJobAccessToken(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if job.Status.JobID == "" || isJobFinished(job.Status.Phase) {
		return nil
	}
	// A finished Job lost its bindings; one that runs again gets them back.
	if accessEnabled(job.Spec.Access) && !hasExistingAccessStatus(job.Status.Access) {
		if err := r.reconcileJobAccess(ctx, job); err != nil {
			return err
		}
	}
	return r.syncJobAccessToken(ctx, job)
}

// restoreJobAccess gives a Job about to be retried its bindings and token
// back: both were removed when its last run ended. An error means the retry
// must not start. Only a Job whose access was granted waits for its token;
// the server token of the other Jobs is a convenience and never blocks.
func (r *JobReconciler) restoreJobAccess(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if accessEnabled(job.Spec.Access) && !accessAllGranted(job.Status.Access) {
		if err := r.reconcileJobAccess(ctx, job); err != nil {
			return err
		}
		if reason := firstRefusedAccessReason(job.Status.Access); reason != "" {
			return fmt.Errorf("access refused: %s", reason)
		}
	}
	if err := r.syncJobAccessToken(ctx, job); err != nil {
		return err
	}
	withAccess := accessEnabled(job.Spec.Access) &&
		firstRefusedAccessReason(job.Status.Access) == "" &&
		accessAllGranted(job.Status.Access)
	if !withAccess {
		return nil
	}
	if cond := meta.FindStatusCondition(job.Status.Conditions, AccessTokenCondition); cond != nil && cond.Status == metav1.ConditionFalse &&
		(cond.Reason == accessTokenReasonTokenRequestFailed || cond.Reason == accessTokenReasonDeliveryFailed) {
		return errors.New(cond.Message)
	}
	return nil
}

func (r *JobReconciler) syncJobAccessToken(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	run := jobAccessTokenRun(job)
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: run.agentName, Namespace: job.Namespace}, agent); err != nil {
		return client.IgnoreNotFound(err)
	}
	// Without a client the token waits; the worker sync reports the reason.
	worker, err := buildWorkerClientForAgent(ctx, r.Client, agent)
	if err != nil {
		worker = nil
	}
	return reconcileRunAccessToken(ctx, r.Client, run, agent, worker, func() error {
		return r.Status().Update(ctx, job)
	})
}

// reconcileSessionAccessToken keeps the token payload of an AgentSession
// delivered and renewed.
func (r *AgentSessionReconciler) reconcileSessionAccessToken(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	worker *kubeadp.Client,
) error {
	return reconcileRunAccessToken(ctx, r.Client, sessionAccessTokenRun(session), agent, worker, func() error {
		return r.Status().Update(ctx, session)
	})
}

// sessionApplyRequest is the apply payload of a session. The token is not part
// of the session configuration and never enters its hash.
type sessionApplyRequest struct {
	supervisorSession
	AccessToken     *kubeadp.AccessTokenSpec `json:"access_token,omitempty"`
	Credentials     *kubeadp.RunCredsPayload `json:"credentials,omitempty"`
	Contexts        *kubeadp.JobContexts     `json:"contexts,omitempty"`
	credsHash       string
	effectiveStatus *kubeadpv1alpha1.RunEffectiveSettings
}

// sessionApplyBody renders the apply payload of a session. The payload
// carries a fresh token of the session's own account, so the run's files
// exist before the process starts; a session with granted access
// additionally carries its Kubernetes API token. A 2026.12.2 image without
// the server-token capability receives a payload only for a session with
// granted access, as before.
func (r *AgentSessionReconciler) sessionApplyBody(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	contexts *kubeadp.JobContexts,
	workspaceDir string,
	hindsight SessionHindsightResolved,
) (sessionApplyRequest, error) {
	body := sessionApplyRequest{supervisorSession: renderSupervisorSessionWithHindsight(agent, session, workspaceDir, hindsight)}
	if AgentHasFeature(agent, accessTokenFeature) {
		withAccess := accessEnabled(session.Spec.Access) &&
			firstRefusedAccessReason(session.Status.Access) == "" &&
			accessAllGranted(session.Status.Access)
		serverToken := AgentHasFeature(agent, accessTokenServerTokenFeature)
		if serverToken || withAccess {
			spec, err := buildRunTokenSpec(ctx, r.Client, session.Namespace, a2a.SessionSAName(session.Name), withAccess, serverToken)
			if err != nil {
				if withAccess {
					sessionAccessTokenRun(session).setTokenRequestFailed()
					return body, err
				}
				// The server token is a convenience, not a condition: the
				// session starts without it and the reconcile delivers it
				// later.
				sessionAccessTokenRun(session).setServerTokenPending()
			} else {
				body.AccessToken = spec
			}
		}
	}
	run := r.sessionPayloadRun(session, agent)
	res := buildRunPayload(ctx, r.Client, run, agent, false)
	session.Status.Credentials = res.Statuses
	if res.Err != nil {
		run.setCondition(metav1.ConditionFalse, res.Reason, res.Err.Error())
		return body, res.Err
	}
	body.Credentials = res.Payload
	body.credsHash = res.Hash
	body.Contexts = contexts
	// Hold effectiveStatus until the daemon confirms the live apply.
	body.effectiveStatus = res.EffectiveStatus
	return body, nil
}

// sessionPayloadRun is the run of a session whose payload carries its contexts
// without a path.
func (r *AgentSessionReconciler) sessionPayloadRun(session *kubeadpv1alpha1.AgentSession, agent *kubeadpv1alpha1.Agent) runCredsRun {
	run := sessionRunCredsRun(session)
	run.contextText = func(ctx context.Context) (string, error) {
		_, text, err := r.sessionContexts(ctx, session, agent, ResolveAgentConfig(agent).workspaceDir)
		return text, err
	}
	return run
}

// sessionContexts resolves the contexts of the Project and of the session: the
// files in the form jobs use, nil without any, and the text of the contexts
// without a path. A job gets that text with its prompt, a session with its
// instructions.
func (r *AgentSessionReconciler) sessionContexts(ctx context.Context, session *kubeadpv1alpha1.AgentSession, agent *kubeadpv1alpha1.Agent, workspaceDir string) (*kubeadp.JobContexts, string, error) {
	if session.Spec.Project == "" && len(session.Spec.Contexts) == 0 {
		return nil, "", nil
	}
	cfg := ResolveAgentConfig(agent)
	cfg.workspaceDir = workspaceDir
	jr := &JobReconciler{Client: r.Client, Scheme: r.Scheme}
	return buildSessionContexts(ctx, jr, session.Namespace, session.Spec.Project, session.Spec.Contexts, cfg)
}
