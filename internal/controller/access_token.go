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

// The operator issues a Kubernetes API token for every run (Job or
// AgentSession) whose spec.access was granted and hands it to the agent
// daemon, which places it in the run's private directory. The token is
// renewed when less than a third of its lifetime is left and removed when
// access is revoked or the run ends. The token value itself never appears in
// a condition, event, log or error message.

const (
	// AccessTokenCondition reports the delivery state of a run's own API token.
	AccessTokenCondition = "AccessToken"

	accessTokenReasonIssued             = "Issued"
	accessTokenReasonUnsupported        = "Unsupported"
	accessTokenReasonRevoked            = "Revoked"
	accessTokenReasonTokenRequestFailed = "TokenRequestFailed"
	accessTokenReasonDeliveryFailed     = "DeliveryFailed"

	// accessTokenFeature is the daemon capability that accepts the token.
	accessTokenFeature = "access.token"

	accessTokenIssuedAtAnnotation  = "kubeadp.io/access-token-issued-at"
	accessTokenExpiresAtAnnotation = "kubeadp.io/access-token-expires-at"
	accessTokenBootIDAnnotation    = "kubeadp.io/access-token-boot-id"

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

func (run accessTokenRun) setIssued() {
	run.setCondition(metav1.ConditionTrue, accessTokenReasonIssued, "The run received its own Kubernetes API token")
}

func (run accessTokenRun) setUnsupported() {
	run.setCondition(metav1.ConditionFalse, accessTokenReasonUnsupported,
		"The agent does not support access tokens of a run yet; update its image")
}

func (run accessTokenRun) setTokenRequestFailed() {
	run.setCondition(metav1.ConditionFalse, accessTokenReasonTokenRequestFailed,
		"Requesting the Kubernetes API token of the run failed; retrying")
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

// record stores when the delivered token expires and which daemon boot holds
// it; a nil spec removes the record. Only the annotations and the resource
// version of the object change, never its unsaved status.
func (run accessTokenRun) record(ctx context.Context, c client.Client, spec *kubeadp.AccessTokenSpec, bootID string) error {
	annotations := maps.Clone(run.obj.GetAnnotations())
	if annotations == nil {
		annotations = map[string]string{}
	}
	delete(annotations, accessTokenIssuedAtAnnotation)
	delete(annotations, accessTokenExpiresAtAnnotation)
	delete(annotations, accessTokenBootIDAnnotation)
	if spec != nil {
		annotations[accessTokenIssuedAtAnnotation] = time.Now().UTC().Format(time.RFC3339)
		annotations[accessTokenExpiresAtAnnotation] = spec.ExpiresAt
		if bootID != "" {
			annotations[accessTokenBootIDAnnotation] = bootID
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
	if err := run.record(ctx, c, nil, ""); err != nil && !apierrors.IsNotFound(err) {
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

	refused := firstRefusedAccessReason(run.status) != ""
	if !accessEnabled(run.spec) || refused {
		if !run.delivered() {
			return nil
		}
		clearRunAccessToken(ctx, c, run)
		message := "The access of the run was removed; its token was revoked"
		if refused {
			message = "The access of the run was refused; its token was revoked"
		}
		run.setCondition(metav1.ConditionFalse, accessTokenReasonRevoked, message)
		return save()
	}
	if !accessAllGranted(run.status) {
		return nil
	}
	if agent == nil || agent.Status.Worker == nil {
		return nil
	}
	if !AgentHasFeature(agent, accessTokenFeature) {
		run.setUnsupported()
		return save()
	}
	if worker == nil || meta.IsStatusConditionFalse(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable) {
		return nil
	}
	bootID := agentBootID(agent)
	if !accessTokenRenewalDue(run.obj.GetAnnotations(), bootID, time.Now()) {
		return nil
	}

	spec, err := issueRunAccessToken(ctx, c, run.obj.GetNamespace(), run.saName)
	if err != nil {
		logReconcileFailure(logger, err, "request the access token of the run", run.obj, logging.Action("retry"))
		run.setTokenRequestFailed()
		return save()
	}
	callCtx, cancel := context.WithTimeout(ctx, accessTokenCallTimeout)
	defer cancel()
	if err := run.put(callCtx, worker, *spec); err != nil {
		logReconcileFailure(logger, err, "deliver the access token of the run", run.obj, logging.Action("retry"))
		run.setCondition(metav1.ConditionFalse, accessTokenReasonDeliveryFailed,
			"Delivering the Kubernetes API token to the agent failed; retrying")
		return save()
	}
	run.setIssued()
	if err := save(); err != nil {
		return err
	}
	if err := run.record(ctx, c, spec, bootID); err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
		return err
	}
	return nil
}

// issueJobAccessToken issues the token of a Job about to start, so it exists
// before the run starts. It returns nil when the agent does not support access
// tokens: the run then starts without one.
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
	spec, err := issueRunAccessToken(ctx, r.Client, job.Namespace, run.saName)
	if err != nil {
		run.setTokenRequestFailed()
		return nil, err
	}
	return spec, nil
}

// reconcileJobAccessToken keeps the access token of a running Job delivered
// and renewed. It is a no-op for Jobs without access.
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
// must not start.
func (r *JobReconciler) restoreJobAccess(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if !accessEnabled(job.Spec.Access) {
		return nil
	}
	if !accessAllGranted(job.Status.Access) {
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
	if cond := meta.FindStatusCondition(job.Status.Conditions, AccessTokenCondition); cond != nil && cond.Status == metav1.ConditionFalse &&
		(cond.Reason == accessTokenReasonTokenRequestFailed || cond.Reason == accessTokenReasonDeliveryFailed) {
		return errors.New(cond.Message)
	}
	return nil
}

func (r *JobReconciler) syncJobAccessToken(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	run := jobAccessTokenRun(job)
	if !accessEnabled(job.Spec.Access) && !run.delivered() {
		return nil
	}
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

// reconcileSessionAccessToken keeps the access token of an AgentSession
// delivered and renewed. It is a no-op for sessions without access.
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
	credsHash       string
	effectiveStatus *kubeadpv1alpha1.RunEffectiveSettings
}

// sessionApplyBody renders the apply payload of a session. A session with
// granted access carries a fresh token, so its files exist before the process
// starts.
func (r *AgentSessionReconciler) sessionApplyBody(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	workspaceDir, hindsightBank string,
	turnSync bool,
) (sessionApplyRequest, error) {
	body := sessionApplyRequest{supervisorSession: renderSupervisorSessionWithHindsight(agent, session, workspaceDir, hindsightBank, turnSync)}
	if accessEnabled(session.Spec.Access) && accessAllGranted(session.Status.Access) && AgentHasFeature(agent, accessTokenFeature) {
		spec, err := issueRunAccessToken(ctx, r.Client, session.Namespace, a2a.SessionSAName(session.Name))
		if err != nil {
			sessionAccessTokenRun(session).setTokenRequestFailed()
			return body, err
		}
		body.AccessToken = spec
	}
	projectCreds, err := loadProjectCredentials(ctx, r.Client, session.Namespace, session.Spec.Project)
	if err != nil {
		return body, err
	}
	refs := mergeRunCredentials(projectCreds, session.Spec.Credentials, kubeadpv1alpha1.RunCredentialOriginSession)
	if len(refs) > 0 {
		run := sessionRunCredsRun(session)
		if !AgentHasFeature(agent, runCredsFeature) {
			msg := "The agent does not support per-run credentials yet; update its image"
			run.setCondition(metav1.ConditionFalse, runCredsReasonUnsupported, msg)
			return body, errors.New(msg)
		}
		if session.Spec.Sandbox != nil && !*session.Spec.Sandbox && hasMountPathCreds(refs) {
			msg := "This sandbox mode does not support mountPath credentials"
			run.setCondition(metav1.ConditionFalse, runCredsReasonMountUnsupp, msg)
			return body, errors.New(msg)
		}
		payload, statuses, hash, reason, resolveErr := resolveRunCredentials(ctx, r.Client, session.Namespace, refs)
		session.Status.Credentials = statuses
		if resolveErr != nil {
			run.setCondition(metav1.ConditionFalse, reason, resolveErr.Error())
			return body, resolveErr
		}
		body.Credentials = &payload
		body.credsHash = hash
	}
	if session.Spec.Project != "" {
		var proj kubeadpv1alpha1.Project
		if err := r.Get(ctx, types.NamespacedName{Namespace: session.Namespace, Name: session.Spec.Project}, &proj); err != nil {
			reason := "ProjectReadError"
			if apierrors.IsNotFound(err) {
				reason = "ProjectNotFound"
			}
			sessionRunCredsRun(session).setCondition(metav1.ConditionFalse, reason,
				fmt.Sprintf("Cannot read Project %q: %v", session.Spec.Project, err))
			return body, fmt.Errorf("cannot read Project %q: %w", session.Spec.Project, err)
		}
		resolved := resolveRunSettings(RunSettingsInput{
			RunOrigin:           kubeadpv1alpha1.RunSettingOriginSession,
			ProjectGrants:       proj.Spec.Grants,
			RunGrants:           session.Spec.Grants,
			ProjectCredentials:  proj.Spec.Credentials,
			RunCredentials:      session.Spec.Credentials,
			AgentContexts:       agent.Spec.Contexts,
			ProjectContexts:     projectContexts(&proj),
			RunContexts:         session.Spec.Contexts,
			AgentSkills:         agent.Spec.Skills,
			ProjectSkills:       projectSkills(&proj),
			RunSkills:           session.Spec.Skills,
			AgentMCPServers:     agent.Spec.MCPServers,
			ProjectMCPServers:   proj.Spec.MCPServers,
			RunMCPServers:       session.Spec.MCPServers,
			ProjectInstructions: proj.Spec.Instructions,
			RunInstructions:     session.Spec.Instructions,
		})
		payload := body.Credentials
		if payload == nil {
			payload = &kubeadp.RunCredsPayload{Items: []kubeadp.RunCredEntry{}}
		}
		if reason, err := populateRunSettingsPayload(ctx, r.Client, session.Namespace, resolved, payload); err != nil {
			sessionRunCredsRun(session).setCondition(metav1.ConditionFalse, reason, err.Error())
			return body, err
		}
		if !payload.IsEmpty() {
			body.Credentials = payload
		}
		// Hold effectiveStatus until the daemon confirms the live apply.
		body.effectiveStatus = resolved.Status
	}
	return body, nil
}
