// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// The operator issues a Kubernetes API token for every run (Job or
// AgentSession) whose spec.access was granted and hands it to the agent
// daemon, which places it in the run's private directory. The token is
// renewed before a third of its lifetime is left and removed when access is
// revoked or the run ends. The token value itself never appears in a
// condition, event, log or error message.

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

	// accessTokenLifetime is the requested token lifetime; the admission
	// policy for ServiceAccount token creation is aligned with it.
	accessTokenLifetime = int64(3600)
	// accessTokenRenewBefore renews the token when less than a third of the
	// lifetime is left.
	accessTokenRenewBefore = accessTokenLifetime / 3

	// accessTokenRetryBackoff requeues after a failed issuance or delivery.
	accessTokenRetryBackoff = 30 * time.Second

	accessTokenServiceAccountCA = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
	defaultKubernetesAudience   = "https://kubernetes.default.svc.cluster.local"
	defaultKubernetesServer     = "https://kubernetes.default.svc"

	// accessRuntimeVolumeName / accessRuntimeMountPath name the tmpfs volume
	// the agent pod provides as the daemon's per-run access token directory.
	accessRuntimeVolumeName = "kubeadp-access-runtime"
	accessRuntimeMountPath  = "/run/kubeadp-agent"
)

var (
	audienceOnce   sync.Once
	audienceCached string
)

// clusterAPIAudience returns the audience of the cluster API server. It reads
// the issuer the cluster reports in its OpenID configuration and falls back to
// the well-known in-cluster audience.
func clusterAPIAudience() string {
	audienceOnce.Do(func() {
		audienceCached = defaultKubernetesAudience
		cfg, err := rest.InClusterConfig()
		if err != nil || cfg == nil || cfg.Host == "" {
			return
		}
		httpClient, err := rest.HTTPClientFor(cfg)
		if err != nil {
			return
		}
		req, err := http.NewRequest(http.MethodGet, strings.TrimSuffix(cfg.Host, "/")+"/.well-known/openid-configuration", nil)
		if err != nil {
			return
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return
		}
		var doc struct {
			Issuer string `json:"issuer"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || doc.Issuer == "" {
			return
		}
		audienceCached = doc.Issuer
	})
	return audienceCached
}

// apiServerURL returns the API server address as reachable from the agent pod.
func apiServerURL() string {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return defaultKubernetesServer
	}
	return fmt.Sprintf("https://%s:%s", host, port)
}

// apiServerCA reads the cluster CA bundle the pod was started with.
func apiServerCA() string {
	ca, err := os.ReadFile(accessTokenServiceAccountCA)
	if err != nil || len(ca) == 0 {
		return ""
	}
	return string(ca)
}

// issueRunAccessToken requests a token for the run's own ServiceAccount.
func issueRunAccessToken(ctx context.Context, c client.Client, namespace, saName string) (*kubeadp.AccessTokenSpec, error) {
	lifetime := accessTokenLifetime
	req := &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{
			Audiences:         []string{clusterAPIAudience()},
			ExpirationSeconds: &lifetime,
		},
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
// run must be renewed: on a daemon boot change, when annotations are missing,
// or when less than a third of the lifetime is left.
func accessTokenRenewalDue(annotations map[string]string, bootID string, now time.Time) bool {
	issuedRaw, expiresRaw := annotations[accessTokenIssuedAtAnnotation], annotations[accessTokenExpiresAtAnnotation]
	if issuedRaw == "" || expiresRaw == "" {
		return true
	}
	issued, err1 := time.Parse(time.RFC3339, issuedRaw)
	expires, err2 := time.Parse(time.RFC3339, expiresRaw)
	if err1 != nil || err2 != nil {
		return true
	}
	if !expires.After(now) {
		return true
	}
	lifetime := expires.Sub(issued)
	if lifetime <= 0 {
		lifetime = time.Duration(accessTokenLifetime) * time.Second
	}
	// A changed daemon boot id means the token files are gone (or the daemon
	// was replaced); renew at once.
	if recorded := annotations[accessTokenBootIDAnnotation]; bootID != "" && recorded != bootID {
		return true
	}
	if bootID == "" && annotations[accessTokenBootIDAnnotation] != "" {
		return true
	}
	return !now.Before(expires.Add(-lifetime / 3))
}

// accessTokenJitter adds a small jitter to a retry backoff so tokens of runs
// created together do not renew in the same instant.
func accessTokenJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	return d + time.Duration(rand.Int63n(int64(d/10)+1))
}

// accessTokenWasDelivered reports whether the object carries token state that
// must be cleaned up when access goes away.
func accessTokenWasDelivered(annotations map[string]string, conditions []metav1.Condition) bool {
	for _, key := range []string{accessTokenIssuedAtAnnotation, accessTokenExpiresAtAnnotation, accessTokenBootIDAnnotation} {
		if annotations[key] != "" {
			return true
		}
	}
	if cond := findCondition(conditions, AccessTokenCondition); cond != nil && cond.Status == metav1.ConditionTrue {
		return true
	}
	return false
}

func findCondition(conditions []metav1.Condition, t string) *metav1.Condition {
	for i := range conditions {
		if conditions[i].Type == t {
			return &conditions[i]
		}
	}
	return nil
}

// clearRunAccessToken removes the delivered token best-effort and resets the
// token annotations and condition. The message never contains token material.
func clearRunAccessToken(ctx context.Context, c client.Client, obj client.Object, saName string) {
	logger := log.FromContext(ctx)
	annotations := obj.GetAnnotations()
	conditions := conditionsOf(obj)
	if !accessTokenWasDelivered(annotations, conditions) {
		return
	}
	if wclient, err := workerClientForObject(ctx, c, obj); err == nil && wclient != nil {
		var delErr error
		switch run := obj.(type) {
		case *kubeadpv1alpha1.Job:
			if run.Status.JobID != "" {
				delErr = wclient.DeleteJobAccessToken(ctx, run.Status.JobID)
			}
		case *kubeadpv1alpha1.AgentSession:
			delErr = wclient.DeleteSessionAccessToken(ctx, run.Name)
		}
		if delErr != nil && !kubeadp.IsNotFound(delErr) {
			logger.V(1).Info("removing the run access token on the daemon failed", "error", delErr)
		}
	}
	orig := obj.DeepCopyObject().(client.Object)
	delete(annotations, accessTokenIssuedAtAnnotation)
	delete(annotations, accessTokenExpiresAtAnnotation)
	delete(annotations, accessTokenBootIDAnnotation)
	obj.SetAnnotations(annotations)
	if patchErr := c.Patch(ctx, obj, client.MergeFrom(orig)); patchErr != nil && !apierrors.IsNotFound(patchErr) {
		logger.V(1).Info("clearing the access token annotations failed", "error", patchErr)
	}
}

// conditionsOf returns the status conditions of a Job or AgentSession.
func conditionsOf(obj client.Object) []metav1.Condition {
	switch run := obj.(type) {
	case *kubeadpv1alpha1.Job:
		return run.Status.Conditions
	case *kubeadpv1alpha1.AgentSession:
		return run.Status.Conditions
	}
	return nil
}

// workerClientForObject builds a daemon client for a Job or AgentSession via
// its Agent. A nil client with a nil error means the Agent is not readable.
func workerClientForObject(ctx context.Context, c client.Client, obj client.Object) (*kubeadp.Client, error) {
	var agentRef string
	switch run := obj.(type) {
	case *kubeadpv1alpha1.Job:
		if run.Spec.AgentRef == nil {
			return nil, nil
		}
		agentRef = run.Spec.AgentRef.Name
	case *kubeadpv1alpha1.AgentSession:
		agentRef = run.Spec.AgentRef.Name
	default:
		return nil, nil
	}
	if agentRef == "" {
		return nil, nil
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := c.Get(ctx, types.NamespacedName{Name: agentRef, Namespace: obj.GetNamespace()}, agent); err != nil {
		return nil, err
	}
	return buildWorkerClientForAgent(ctx, c, agent)
}

// deliverRunAccessToken issues the token and hands it to the daemon. It sets
// the AccessToken condition and returns the requeue for the next check.
func deliverRunAccessToken(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	saName string,
	wclient *kubeadp.Client,
	featureSupported bool,
	bootID string,
	put func(context.Context, *kubeadp.Client, kubeadp.AccessTokenSpec) error,
) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	ownerNS := obj.GetNamespace()

	setFailed := func(reason, message string) (ctrl.Result, error) {
		setStatusConditionSanitized(conditionsPtr(obj), metav1.Condition{
			Type:               AccessTokenCondition,
			Status:             metav1.ConditionFalse,
			Reason:             reason,
			Message:            message,
			ObservedGeneration: obj.GetGeneration(),
		})
		if err := c.Status().Update(ctx, obj); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, nil
	}

	if !featureSupported {
		setStatusConditionSanitized(conditionsPtr(obj), metav1.Condition{
			Type:               AccessTokenCondition,
			Status:             metav1.ConditionFalse,
			Reason:             accessTokenReasonUnsupported,
			Message:            "The agent daemon does not support run access tokens yet; update the agent image",
			ObservedGeneration: obj.GetGeneration(),
		})
		if err := c.Status().Update(ctx, obj); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	spec, err := issueRunAccessToken(ctx, c, ownerNS, saName)
	if err != nil {
		logger.V(1).Info("requesting the run access token failed", "error", err)
		return setFailed(accessTokenReasonTokenRequestFailed, "Requesting the Kubernetes API token for the run failed; retrying")
	}
	if wclient == nil {
		return setFailed(accessTokenReasonDeliveryFailed, "The run has no agent to deliver the token to")
	}
	if err := put(ctx, wclient, *spec); err != nil {
		logger.V(1).Info("delivering the run access token failed", "error", err)
		return setFailed(accessTokenReasonDeliveryFailed, "Delivering the Kubernetes API token to the agent daemon failed; retrying")
	}

	now := time.Now()
	orig := obj.DeepCopyObject().(client.Object)
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[accessTokenIssuedAtAnnotation] = now.UTC().Format(time.RFC3339)
	annotations[accessTokenExpiresAtAnnotation] = spec.ExpiresAt
	if bootID != "" {
		annotations[accessTokenBootIDAnnotation] = bootID
	} else {
		delete(annotations, accessTokenBootIDAnnotation)
	}
	obj.SetAnnotations(annotations)
	if patchErr := c.Patch(ctx, obj, client.MergeFrom(orig)); patchErr != nil && !apierrors.IsConflict(patchErr) && !apierrors.IsNotFound(patchErr) {
		logger.V(1).Info("recording the access token annotations failed", "error", patchErr)
	}

	setStatusConditionSanitized(conditionsPtr(obj), metav1.Condition{
		Type:               AccessTokenCondition,
		Status:             metav1.ConditionTrue,
		Reason:             accessTokenReasonIssued,
		Message:            "The run received its own Kubernetes API token",
		ObservedGeneration: obj.GetGeneration(),
	})
	if err := c.Status().Update(ctx, obj); err != nil {
		if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// conditionsPtr returns a pointer to the conditions slice of a Job or
// AgentSession so a condition can be set in place.
func conditionsPtr(obj client.Object) *[]metav1.Condition {
	switch run := obj.(type) {
	case *kubeadpv1alpha1.Job:
		return &run.Status.Conditions
	case *kubeadpv1alpha1.AgentSession:
		return &run.Status.Conditions
	}
	return nil
}

// attachJobAccessToken issues the token of a Job about to start and puts it
// into the start request, so it exists before the run starts. When the daemon
// does not support the feature the run proceeds fail-closed without a token.
// It returns stop=true when the submit must wait (for example after a failed
// token request).
func (r *JobReconciler) attachJobAccessToken(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	agent *kubeadpv1alpha1.Agent,
	req *kubeadp.StartRequest,
) (ctrl.Result, bool) {
	logger := log.FromContext(ctx)
	if !AgentHasFeature(agent, accessTokenFeature) {
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               AccessTokenCondition,
			Status:             metav1.ConditionFalse,
			Reason:             accessTokenReasonUnsupported,
			Message:            "The agent daemon does not support run access tokens yet; update the agent image",
			ObservedGeneration: job.Generation,
		})
		if err := r.Status().Update(ctx, job); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, true
		}
		return ctrl.Result{}, false
	}
	spec, err := issueRunAccessToken(ctx, r.Client, job.Namespace, a2a.JobSAName(job.Name))
	if err != nil {
		logger.V(1).Info("requesting the run access token failed", "error", err)
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               AccessTokenCondition,
			Status:             metav1.ConditionFalse,
			Reason:             accessTokenReasonTokenRequestFailed,
			Message:            "Requesting the Kubernetes API token for the run failed; retrying",
			ObservedGeneration: job.Generation,
		})
		if err := r.Status().Update(ctx, job); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, true
		}
		return ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, true
	}
	req.Access = spec
	return ctrl.Result{}, false
}

// patchJobAccessTokenAnnotations records when the delivered token expires so
// the reconcile loop can renew it in time.
func (r *JobReconciler) patchJobAccessTokenAnnotations(ctx context.Context, job *kubeadpv1alpha1.Job, spec *kubeadp.AccessTokenSpec) error {
	orig := job.DeepCopy()
	if job.Annotations == nil {
		job.Annotations = make(map[string]string)
	}
	job.Annotations[accessTokenIssuedAtAnnotation] = time.Now().UTC().Format(time.RFC3339)
	job.Annotations[accessTokenExpiresAtAnnotation] = spec.ExpiresAt
	if bootID := job.Status.Worker.BootID; bootID != "" {
		job.Annotations[accessTokenBootIDAnnotation] = bootID
	} else {
		delete(job.Annotations, accessTokenBootIDAnnotation)
	}
	return r.Patch(ctx, job, client.MergeFrom(orig))
}

// reconcileJobAccessToken keeps the access token of a running Job delivered
// and renewed. It is a no-op for Jobs without spec.access.
func (r *JobReconciler) reconcileJobAccessToken(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	if !accessEnabled(job.Spec.Access) {
		// Access was removed from the spec: drop a token that is still around.
		if job.Status.JobID != "" && accessTokenWasDelivered(job.Annotations, job.Status.Conditions) {
			clearRunAccessToken(ctx, r.Client, job, a2a.JobSAName(job.Name))
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               AccessTokenCondition,
				Status:             metav1.ConditionFalse,
				Reason:             accessTokenReasonRevoked,
				Message:            "Run access was removed; the token was revoked",
				ObservedGeneration: job.Generation,
			})
			if err := r.Status().Update(ctx, job); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}
	if job.Status.JobID == "" || isJobFinished(job.Status.Phase) || !job.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	if job.Spec.Access != nil && job.Spec.Access.HasAccess() && !accessAllGranted(job.Status.Access) {
		// Refused or pending access: the run must not keep a token.
		if firstRefusedAccessReason(job.Status.Access) != "" && accessTokenWasDelivered(job.Annotations, job.Status.Conditions) {
			clearRunAccessToken(ctx, r.Client, job, a2a.JobSAName(job.Name))
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               AccessTokenCondition,
				Status:             metav1.ConditionFalse,
				Reason:             accessTokenReasonRevoked,
				Message:            "Run access was refused; the token was revoked",
				ObservedGeneration: job.Generation,
			})
			if err := r.Status().Update(ctx, job); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}
	agent := &kubeadpv1alpha1.Agent{}
	if job.Spec.AgentRef != nil {
		if err := r.Get(ctx, types.NamespacedName{Name: job.Spec.AgentRef.Name, Namespace: job.Namespace}, agent); err != nil {
			return ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, nil
		}
	}
	bootID := job.Status.Worker.BootID
	if !accessTokenRenewalDue(job.Annotations, bootID, time.Now()) {
		return ctrl.Result{}, nil
	}
	wclient, err := workerClientForObject(ctx, r.Client, job)
	if err != nil || wclient == nil {
		return ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, nil
	}
	return deliverRunAccessToken(ctx, r.Client, job, a2a.JobSAName(job.Name), wclient, AgentHasFeature(agent, accessTokenFeature), bootID,
		func(ctx context.Context, wclient *kubeadp.Client, spec kubeadp.AccessTokenSpec) error {
			return wclient.PutJobAccessToken(ctx, job.Status.JobID, spec)
		})
}

// reconcileSessionAccessToken keeps the access token of an AgentSession
// delivered and renewed. It is a no-op for sessions without spec.access.
func (r *AgentSessionReconciler) reconcileSessionAccessToken(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	workerClient *kubeadp.Client,
) (ctrl.Result, error) {
	if !accessEnabled(session.Spec.Access) {
		if accessTokenWasDelivered(session.Annotations, session.Status.Conditions) {
			clearRunAccessToken(ctx, r.Client, session, a2a.SessionSAName(session.Name))
			setStatusConditionSanitized(&session.Status.Conditions, metav1.Condition{
				Type:               AccessTokenCondition,
				Status:             metav1.ConditionFalse,
				Reason:             accessTokenReasonRevoked,
				Message:            "Run access was removed; the token was revoked",
				ObservedGeneration: session.Generation,
			})
			if err := r.Status().Update(ctx, session); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}
	if session.Spec.Access != nil && session.Spec.Access.HasAccess() && !accessAllGranted(session.Status.Access) {
		if firstRefusedAccessReason(session.Status.Access) != "" && accessTokenWasDelivered(session.Annotations, session.Status.Conditions) {
			clearRunAccessToken(ctx, r.Client, session, a2a.SessionSAName(session.Name))
			setStatusConditionSanitized(&session.Status.Conditions, metav1.Condition{
				Type:               AccessTokenCondition,
				Status:             metav1.ConditionFalse,
				Reason:             accessTokenReasonRevoked,
				Message:            "Run access was refused; the token was revoked",
				ObservedGeneration: session.Generation,
			})
			if err := r.Status().Update(ctx, session); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}
	bootID := ""
	if agent != nil {
		bootID = agent.Status.Worker.BootID
	}
	if !accessTokenRenewalDue(session.Annotations, bootID, time.Now()) {
		return ctrl.Result{}, nil
	}
	feature := workerClient != nil && agent != nil && AgentHasFeature(agent, accessTokenFeature)
	return deliverRunAccessToken(ctx, r.Client, session, a2a.SessionSAName(session.Name), workerClient, feature, bootID,
		func(ctx context.Context, wclient *kubeadp.Client, spec kubeadp.AccessTokenSpec) error {
			return wclient.PutSessionAccessToken(ctx, session.Name, spec)
		})
}

// failRunAccessToken records an AccessToken failure on a run and persists it.
// The returned bool reports that persisting itself failed hard (the caller
// must requeue through the error path).
func failRunAccessToken(
	ctx context.Context,
	c client.Client,
	obj client.Object,
	reason, message string,
) (ctrl.Result, bool) {
	setStatusConditionSanitized(conditionsPtr(obj), metav1.Condition{
		Type:               AccessTokenCondition,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: obj.GetGeneration(),
	})
	if err := c.Status().Update(ctx, obj); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, true
	}
	return ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, false
}

// accessTokenBodyMap renders a token payload as a JSON object for embedding.
func accessTokenBodyMap(spec *kubeadp.AccessTokenSpec) (map[string]any, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	return body, nil
}

// sessionApplyBody renders the apply payload of a session and, when the run
// has granted access and the daemon supports the feature, embeds a fresh
// per-run token as the top-level `access_token` key so the files exist before
// the process starts. It returns the payload, the embedded spec (nil when
// none) and stop=true when the apply must wait (after a failed token
// request). The config hash never covers the embedded token: renewals ride
// the access-token route.
func (r *AgentSessionReconciler) sessionApplyBody(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	workspaceDir, hindsightBank string,
) (any, *kubeadp.AccessTokenSpec, ctrl.Result, bool) {
	rendered := RenderSupervisorSessionWithBank(agent, session, workspaceDir, hindsightBank)
	if !accessEnabled(session.Spec.Access) || session.Spec.Access == nil ||
		!session.Spec.Access.HasAccess() || !accessAllGranted(session.Status.Access) ||
		!AgentHasFeature(agent, accessTokenFeature) {
		return rendered, nil, ctrl.Result{}, false
	}
	var renderedMap map[string]any
	if raw, err := json.Marshal(rendered); err != nil {
		log.FromContext(ctx).V(1).Info("rendering the session payload failed", "error", err)
		res, hard := failRunAccessToken(ctx, r.Client, session, accessTokenReasonDeliveryFailed, "Preparing the run token for the session failed; retrying")
		return nil, nil, res, hard
	} else if err := json.Unmarshal(raw, &renderedMap); err != nil {
		log.FromContext(ctx).V(1).Info("rendering the session payload failed", "error", err)
		res, hard := failRunAccessToken(ctx, r.Client, session, accessTokenReasonDeliveryFailed, "Preparing the run token for the session failed; retrying")
		return nil, nil, res, hard
	}
	spec, err := issueRunAccessToken(ctx, r.Client, session.Namespace, a2a.SessionSAName(session.Name))
	if err != nil {
		log.FromContext(ctx).V(1).Info("requesting the run access token failed", "error", err)
		res, hard := failRunAccessToken(ctx, r.Client, session, accessTokenReasonTokenRequestFailed, "Requesting the Kubernetes API token for the run failed; retrying")
		return nil, nil, res, hard
	}
	tokenBody, err := accessTokenBodyMap(spec)
	if err != nil {
		log.FromContext(ctx).V(1).Info("embedding the run access token failed", "error", err)
		res, hard := failRunAccessToken(ctx, r.Client, session, accessTokenReasonDeliveryFailed, "Preparing the run token for the session failed; retrying")
		return nil, nil, res, hard
	}
	renderedMap["access_token"] = tokenBody
	return renderedMap, spec, ctrl.Result{}, false
}

// patchSessionAccessTokenAnnotations records when the delivered token
// expires so the reconcile loop can renew it in time.
func patchSessionAccessTokenAnnotations(
	ctx context.Context,
	c client.Client,
	session *kubeadpv1alpha1.AgentSession,
	spec *kubeadp.AccessTokenSpec,
	bootID string,
) error {
	orig := session.DeepCopy()
	if session.Annotations == nil {
		session.Annotations = make(map[string]string)
	}
	session.Annotations[accessTokenIssuedAtAnnotation] = time.Now().UTC().Format(time.RFC3339)
	session.Annotations[accessTokenExpiresAtAnnotation] = spec.ExpiresAt
	if bootID != "" {
		session.Annotations[accessTokenBootIDAnnotation] = bootID
	} else {
		delete(session.Annotations, accessTokenBootIDAnnotation)
	}
	return c.Patch(ctx, session, client.MergeFrom(orig))
}
