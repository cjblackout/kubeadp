// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	workerTimeoutGrace              = time.Minute
	directSubmitMaxAttempts         = 5
	directSubmitBaseBackoff         = 5 * time.Second
	directSubmitMaxBackoff          = 30 * time.Second
	directSubmitPreparingRequeue    = 2 * time.Second
	directSubmitAttemptsAnnotation  = "kubeadp.io/submit-attempts"
	directSubmitNextRetryAnnotation = "kubeadp.io/submit-next-retry"

	reasonSubmitRefused    = "SubmitRefused"
	reasonSubmitRetrying   = "SubmitRetrying"
	reasonSubmitFailed     = "SubmitFailed"
	reasonWorkerJobStarted = "WorkerJobStarted"
	reasonAgentPreparing   = "AgentPreparing"

	// codeStartInProgress is the worker API code of the 409 a repeated start
	// gets while the first start with the same idempotency key is still in
	// progress on the agent.
	codeStartInProgress = "start_in_progress"
)

// directSubmitTimeout bounds one start request to the worker. A variable so
// tests can shrink it.
var directSubmitTimeout = 15 * time.Second

// isFinalSubmitRefusal reports whether err is a worker HTTP 4xx refusal that
// should immediately fail the Job without retrying (408, 409, and 429 remain
// retryable). A parallel-limit refusal is NOT final: the worker is busy, not
// refusing, so the Job waits for a free slot instead of failing.
func isFinalSubmitRefusal(err error) (*kubeadp.APIError, bool) {
	if isWorkerAtParallelLimit(err) {
		return nil, false
	}
	var apiErr *kubeadp.APIError
	if !errors.As(err, &apiErr) {
		return nil, false
	}
	if apiErr.Status < 400 || apiErr.Status >= 500 {
		return apiErr, false
	}
	switch apiErr.Status {
	case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooManyRequests:
		return apiErr, false
	default:
		return apiErr, true
	}
}

// isTransientSubmitError reports whether err means the worker is not ready or
// still working (connection errors, client timeouts, a parallel-limit
// refusal, and HTTP 408/409/429/502/503/504). Transient errors are retried
// indefinitely with capped backoff and never count toward
// directSubmitMaxAttempts.
func isTransientSubmitError(err error) bool {
	if isWorkerAtParallelLimit(err) {
		return true
	}
	var apiErr *kubeadp.APIError
	if !errors.As(err, &apiErr) {
		return true
	}
	switch apiErr.Status {
	case http.StatusRequestTimeout,
		http.StatusConflict,
		http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// isAgentPreparingError reports whether err means the agent has the start and
// is still preparing the job: the submit context expired while the agent was
// working, or the agent answered 409 with code start_in_progress to a repeat.
// Such errors requeue quickly (directSubmitPreparingRequeue) instead of the
// transient backoff, because the start keeps running on the agent and the
// repeated request, sent with the same idempotency key, binds the Job as soon
// as the agent answers.
func isAgentPreparingError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var apiErr *kubeadp.APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && apiErr.Code == codeStartInProgress
}

// setSubmitWaitCondition sets Ready=False with the given reason only when the
// condition or observedGeneration actually changed, avoiding needless status
// writes and watch-triggered reconciles.
func setSubmitWaitCondition(job *kubeadpv1alpha1.Job, reason, msg string) bool {
	c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c != nil && c.Status == metav1.ConditionFalse && c.Reason == reason && c.Message == msg && job.Status.ObservedGeneration == job.Generation {
		return false
	}
	job.Status.ObservedGeneration = job.Generation
	meta.SetStatusCondition(&job.Status.Conditions, sanitizeCondition(metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeReady,
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: msg,
	}))
	return true
}

// reportPreparingState reports the "the agent prepares the job" logging state
// of one Job: one begin line on entry, one end line on exit, silent in
// between and when not open, so a wait that spans many reconciles produces
// two lines instead of one per reconcile.
func reportPreparingState(logger logr.Logger, job *kubeadpv1alpha1.Job, active bool, endMsg string) {
	logging.State(logger, "job-submit-preparing:"+job.Namespace+"/"+job.Name, active,
		"The agent prepares the job after the start request",
		endMsg,
		"the start answers, the job is refused, or the job is resolved",
		logging.Object("Job", job.Namespace, job.Name))
}

func directSubmitBackoff(attempt int) time.Duration {
	if attempt <= 1 {
		return directSubmitBaseBackoff
	}
	d := directSubmitBaseBackoff
	for i := 1; i < attempt; i++ {
		d *= 2
		if d >= directSubmitMaxBackoff {
			return directSubmitMaxBackoff
		}
	}
	return d
}

func directSubmitAttemptCount(job *kubeadpv1alpha1.Job) int {
	if job.Annotations == nil {
		return 0
	}
	raw := strings.TrimSpace(job.Annotations[directSubmitAttemptsAnnotation])
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func directSubmitRefusalMessage(apiErr *kubeadp.APIError) string {
	if apiErr.Message != "" {
		return apiErr.Error()
	}
	return fmt.Sprintf("The agent refused the job (status %d)", apiErr.Status)
}

// buildStartRequest constructs the worker StartRequest for an agentRef Job,
// using the Job UID as the idempotency key so timed-out submits can be retried
// safely without starting duplicate worker jobs. repository is the resolved
// repository (worker project name) the Job runs on.
func buildStartRequest(job *kubeadpv1alpha1.Job, cfg agentConfig, repository string) kubeadp.StartRequest {
	engine := "opencode"
	if cfg.engine != nil && *cfg.engine != "" {
		engine = string(*cfg.engine)
	}

	var prompt string
	if job.Spec.Description != nil {
		prompt = *job.Spec.Description
	}

	req := kubeadp.StartRequest{
		Project:        repository,
		Prompt:         prompt,
		IdempotencyKey: string(job.UID),
		GitRef:         job.Spec.GitRef,
		Model:          job.Spec.Model,
		Effort:         job.Spec.Effort,
		AddDirs:        job.Spec.AddDirs,
		Proxy:          job.Spec.Proxy,
		FromWorktree:   job.Spec.FromWorktree,
		Engine:         engine,
	}
	if job.Labels[kubeadpv1alpha1.LabelReviewedFrom] != "" && job.Spec.FromWorktree != "" {
		req.ReviewOf = job.Spec.FromWorktree
	}
	if job.Spec.FromPatch != nil && job.Spec.FromPatch.Text != "" {
		req.FromPatchContent = job.Spec.FromPatch.Text
	}

	if job.Spec.Sandbox != nil {
		req.Sandbox = *job.Spec.Sandbox
	}
	if job.Spec.Plan != nil {
		req.Plan = *job.Spec.Plan
	}
	if job.Spec.PrintTimeout != nil && job.Spec.PrintTimeout.Duration > 0 {
		req.PrintTimeout = job.Spec.PrintTimeout.Duration.String()
	}
	if job.Spec.MaxRuntime != nil && job.Spec.MaxRuntime.Duration > 0 {
		req.MaxRuntime = job.Spec.MaxRuntime.Duration.String()
	} else if job.Spec.Timeout != nil && job.Spec.Timeout.Duration > 0 {
		// The controller stops the job at its timeout; the worker does it when the controller is down.
		req.MaxRuntime = (job.Spec.Timeout.Duration + workerTimeoutGrace).String()
	}
	if job.Spec.Hindsight != nil {
		if job.Spec.Hindsight.Enabled != nil {
			if *job.Spec.Hindsight.Enabled {
				req.Hindsight = "on"
			} else {
				req.Hindsight = "off"
			}
		}
		req.HindsightQuery = job.Spec.Hindsight.Query
		req.HindsightTurnSync = job.Spec.Hindsight.TurnSync
	}
	if job.Status.HindsightBank != "" {
		req.HindsightBank = job.Status.HindsightBank
	}

	// The Job may override the Agent's compaction.beforeRetry for this Job alone.
	if job.Spec.Compaction != nil && job.Spec.Compaction.BeforeRetry != nil {
		req.CompactBeforeRetry = job.Spec.Compaction.BeforeRetry
	}

	return req
}

// applyProjectHindsight gives the job the memory settings of its own Project;
// the worker configuration is shared by all Projects of the Agent.
func applyProjectHindsight(req *kubeadp.StartRequest, job *kubeadpv1alpha1.Job, project kubeadpv1alpha1.ProjectHindsight) {
	if enabled := jobHindsightEnabled(job, project); enabled != nil {
		req.Hindsight = "off"
		if *enabled {
			req.Hindsight = "on"
		} else {
			// The worker refuses a query for a memory that is off.
			req.HindsightQuery, req.HindsightBank = "", ""
		}
	}
	if req.HindsightTurnSync == nil {
		req.HindsightTurnSync = project.TurnSync
	}
}

// applyJobDefaults fills what neither the Job nor its Agent sets with the
// cluster-wide defaults of the KubeadpConfig.
func applyJobDefaults(req *kubeadp.StartRequest, job *kubeadpv1alpha1.Job, cfg agentConfig, d *kubeadpv1alpha1.JobDefaultsConfig) {
	if d == nil {
		return
	}
	worker := cfg.worker
	if worker == nil {
		worker = &kubeadpv1alpha1.WorkerConfig{}
	}
	if req.Effort == "" && worker.DefaultEffort == "" {
		req.Effort = d.Effort
	}
	if req.Proxy == "" && cfg.proxy == nil && worker.Proxy == nil {
		req.Proxy = d.Proxy
	}
	if job.Spec.Sandbox == nil && d.Sandbox != nil {
		req.Sandbox = *d.Sandbox
	}
	if h := d.Hindsight; h != nil {
		agentDecides := worker.Hindsight != nil && worker.Hindsight.Enabled != nil
		if req.Hindsight == "" && h.Enabled != nil && !agentDecides {
			req.Hindsight = map[bool]string{true: "on", false: "off"}[*h.Enabled]
		}
		if req.HindsightQuery == "" {
			req.HindsightQuery = h.Query
		}
		if req.HindsightTurnSync == nil {
			req.HindsightTurnSync = h.TurnSync
		}
	}
}

// submitJobToWorker submits the Job to the worker API of its Agent.
// Uses a bounded timeout and Job UID idempotency.
func (r *JobReconciler) submitJobToWorker(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	cfg agentConfig,
) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// The "agent preparing the job" state is reported on every exit: open only
	// when this start attempt found the agent preparing, closed (silently when
	// not open) on every other exit, so the state always ends with one line.
	preparing := false
	preparingEnd := ""
	defer func() {
		if !preparing {
			reportPreparingState(logger, job, false, preparingEnd)
		}
	}()

	if job.Status.JobID != "" {
		return ctrl.Result{}, nil
	}

	// Reuse the Agent's WorkerReachable condition (owned by worker_sync) as the
	// single reachability source: when the worker is reported unreachable, wait
	// without probing or burning retry attempts.
	if job.Spec.AgentRef == nil {
		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentRequired, fmt.Errorf("a job runs on an Agent; name one in spec.agentRef"))
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Spec.AgentRef.Name, Namespace: job.Namespace}, agent); err != nil {
		if apierrors.IsNotFound(err) {
			logging.Log(logger, logging.LevelInfo, "read the agent to submit the job", err, logging.Object("Job", job.Namespace, job.Name),
				logging.Action("retry"), logging.NextRetry(directSubmitBaseBackoff))
		} else {
			logging.Fail(logger, logging.LevelWarn, "job-submit-agent:"+job.Namespace+"/"+job.Name, "read the agent to submit the job", err,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(directSubmitBaseBackoff))
		}
		return ctrl.Result{RequeueAfter: directSubmitBaseBackoff}, nil
	}
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil && cond.Status == metav1.ConditionFalse {
		logger.V(1).Info("agent reports worker unreachable; waiting to submit job")
		if setSubmitWaitCondition(job, reasonSubmitRetrying, "Agent reports worker unreachable; waiting to submit job") {
			if updateErr := r.Status().Update(ctx, job); updateErr != nil {
				if apierrors.IsConflict(updateErr) {
					return ctrl.Result{Requeue: true}, nil
				}
				return ctrl.Result{}, updateErr
			}
		}
		return ctrl.Result{RequeueAfter: directSubmitMaxBackoff}, nil
	}

	// A Project that is not attached or does not lead to one repository fails the
	// Job; any other error is retried.
	repository, repoBaseBranch, err := resolveJobRepositoryWithBaseBranch(ctx, r.Client, job, agent)
	if err != nil {
		if reason := projectErrorReason(err); reason != "" {
			return r.updateJobFailed(ctx, job, reason, err)
		}
		logging.Fail(logger, logging.LevelWarn, "job-submit-repository:"+job.Namespace+"/"+job.Name, "resolve the job repository", err,
			logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(directSubmitBaseBackoff))
		return ctrl.Result{RequeueAfter: directSubmitBaseBackoff}, nil
	}

	nowTime := r.now()
	if job.Annotations != nil {
		if raw := strings.TrimSpace(job.Annotations[directSubmitNextRetryAnnotation]); raw != "" {
			if nextAt, err := time.Parse(time.RFC3339Nano, raw); err == nil && nowTime.Before(nextAt) {
				remaining := nextAt.Sub(nowTime)
				if remaining > directSubmitMaxBackoff {
					remaining = directSubmitMaxBackoff
				}
				return ctrl.Result{RequeueAfter: remaining}, nil
			}
		}
	}

	wclient, err := r.workerClientForJob(ctx, job)
	if err != nil {
		logging.Fail(logger, logging.LevelWarn, "job-submit-client:"+job.Namespace+"/"+job.Name, "build the worker client to submit the job", err,
			logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(directSubmitBaseBackoff))
		return ctrl.Result{RequeueAfter: directSubmitBaseBackoff}, nil
	}

	req := buildStartRequest(job, cfg, WorkerRepository(agent, job.Spec.Project, repository))
	if job.Spec.Project != "" {
		_, memory, err := resolveProjectHindsight(ctx, r.Client, job.Namespace, job.Spec.Project)
		if err != nil {
			return ctrl.Result{}, err
		}
		applyProjectHindsight(&req, job, memory)
	}
	req.GitRef = resolveJobGitRef(job.Spec.GitRef, repoBaseBranch)
	if clusterCfg := r.getSystemConfig(ctx).clusterConfig; clusterCfg != nil {
		applyJobDefaults(&req, job, cfg, clusterCfg.Spec.JobDefaults)
	}
	withProjects := cfg
	if len(job.Spec.Contexts) > 0 {
		if err := applyProjects(ctx, r.Client, agent, &withProjects); err != nil {
			return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonContextError, err)
		}
	}
	if err := r.jobInputs(ctx, job, withProjects, &req); err != nil {
		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonContextError, err)
	}
	if req.Contexts != nil && !AgentHasFeature(agent, jobContextsFeature) {
		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonContextError,
			fmt.Errorf("the kubeadp-agent of Agent %q does not support contexts of a job yet; update its image", agent.Name))
	}
	spec, err := r.issueJobAccessToken(ctx, job, agent)
	if err != nil {
		logging.Fail(logger, logging.LevelError, "job-access-token:"+job.Namespace+"/"+job.Name, "request the token of the job", err,
			logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(accessTokenRetryBackoff))
		if statusErr := r.Status().Update(ctx, job); statusErr != nil && !apierrors.IsConflict(statusErr) {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, nil
	}
	req.Access = spec
	runCreds, runCredsHash, effectiveStatus, credErr := r.resolveJobStartCreds(ctx, job, agent)
	if credErr != nil {
		if statusErr := r.Status().Update(ctx, job); statusErr != nil && !apierrors.IsConflict(statusErr) {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{RequeueAfter: runCredsRetryBackoff}, nil
	}
	req.Credentials = runCreds
	held, err := r.holdForWorkerJob(ctx, job)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !held {
		return ctrl.Result{Requeue: true}, nil
	}
	submitCtx, cancel := context.WithTimeout(ctx, directSubmitTimeout)
	defer cancel()

	started, err := wclient.Start(submitCtx, req)
	if err != nil {
		now := metav1.NewTime(r.now())
		// The worker is at its max-parallel limit: it answers with HTTP 400
		// and code parallel_limit, but this is not a refusal -- the Job is
		// admitted and simply waits for a free slot. Keep it Pending with a
		// condition that says the agent is busy and requeue; it starts once a
		// slot frees. This is checked before the final-refusal test because
		// 400 would otherwise be treated as a permanent refusal and fail the
		// Job.
		if isWorkerAtParallelLimit(err) {
			msg := fmt.Sprintf("Agent is at its parallel limit; waiting for a free slot: %s", err.Error())
			logger.Info("worker at parallel limit; keeping job pending until a slot frees", "retryAfter", directSubmitMaxBackoff)
			if setSubmitWaitCondition(job, reasonSubmitRetrying, msg) {
				if updateErr := r.Status().Update(ctx, job); updateErr != nil {
					if apierrors.IsConflict(updateErr) {
						return ctrl.Result{Requeue: true}, nil
					}
					return ctrl.Result{}, updateErr
				}
			}
			return ctrl.Result{RequeueAfter: directSubmitMaxBackoff}, nil
		}
		if apiErr, final := isFinalSubmitRefusal(err); final {
			preparingEnd = "The agent refused the job"
			msg := directSubmitRefusalMessage(apiErr)
			logger.Info("direct worker submit refused, failing job", "status", apiErr.Status, "code", apiErr.Code, "error", msg)
			job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
			job.Status.CompletionTime = &now
			job.Status.ObservedGeneration = job.Generation
			meta.SetStatusCondition(&job.Status.Conditions, sanitizeCondition(metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeReady,
				Status:  metav1.ConditionFalse,
				Reason:  reasonSubmitRefused,
				Message: msg,
			}))
			if updateErr := r.Status().Update(ctx, job); updateErr != nil {
				if apierrors.IsConflict(updateErr) {
					return ctrl.Result{Requeue: true}, nil
				}
				return ctrl.Result{}, updateErr
			}
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, "Warning", reasonSubmitRefused, "StartJob", "%s", msg)
			}
			return ctrl.Result{}, nil
		}

		// The agent has the start and is preparing the job: the submit context
		// expired while it was working, or the agent answered 409
		// start_in_progress to a repeat. The start keeps running on the agent,
		// and the repeated request carries the same idempotency key, so the
		// Job binds as soon as the agent answers. Requeue quickly instead of
		// the 30-second transient backoff.
		if isAgentPreparingError(err) {
			preparing = true
			reportPreparingState(logger, job, true, "The agent stopped preparing the job")
			if setSubmitWaitCondition(job, reasonAgentPreparing, "The agent is preparing the job; the start request is already in progress.") {
				if updateErr := r.Status().Update(ctx, job); updateErr != nil {
					if apierrors.IsConflict(updateErr) {
						return ctrl.Result{Requeue: true}, nil
					}
					return ctrl.Result{}, updateErr
				}
			}
			return ctrl.Result{RequeueAfter: directSubmitPreparingRequeue}, nil
		}

		if isTransientSubmitError(err) {
			msg := fmt.Sprintf("Waiting to submit the job to the agent (retrying): %s", err.Error())
			logger.Info("direct worker submit hit transient error, retrying with same idempotency key", "retryAfter", directSubmitMaxBackoff, "error", err)
			if setSubmitWaitCondition(job, reasonSubmitRetrying, msg) {
				if updateErr := r.Status().Update(ctx, job); updateErr != nil {
					if apierrors.IsConflict(updateErr) {
						return ctrl.Result{Requeue: true}, nil
					}
					return ctrl.Result{}, updateErr
				}
			}
			return ctrl.Result{RequeueAfter: directSubmitMaxBackoff}, nil
		}

		attempts := directSubmitAttemptCount(job) + 1
		if attempts >= directSubmitMaxAttempts {
			msg := fmt.Sprintf("Direct agent submit failed after %d attempts: %s", attempts, err.Error())
			logger.Info("direct worker submit reached retry limit, failing job", "attempts", attempts, "error", err)
			job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
			job.Status.CompletionTime = &now
			job.Status.ObservedGeneration = job.Generation
			meta.SetStatusCondition(&job.Status.Conditions, sanitizeCondition(metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeReady,
				Status:  metav1.ConditionFalse,
				Reason:  reasonSubmitFailed,
				Message: msg,
			}))
			if updateErr := r.Status().Update(ctx, job); updateErr != nil {
				if apierrors.IsConflict(updateErr) {
					return ctrl.Result{Requeue: true}, nil
				}
				return ctrl.Result{}, updateErr
			}
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, "Warning", reasonSubmitFailed, "StartJob", "%s", msg)
			}
			return ctrl.Result{}, nil
		}

		delay := directSubmitBackoff(attempts)
		nextRetry := now.Time.Add(delay)
		msg := fmt.Sprintf("Direct agent submit attempt %d/%d failed, retrying in %s: %s", attempts, directSubmitMaxAttempts, delay, err.Error())
		logger.Info("direct worker submit failed, scheduling retry", "attempt", attempts, "maxAttempts", directSubmitMaxAttempts, "retryAfter", delay, "error", err)

		orig := job.DeepCopy()
		if job.Annotations == nil {
			job.Annotations = make(map[string]string)
		}
		job.Annotations[directSubmitAttemptsAnnotation] = strconv.Itoa(attempts)
		job.Annotations[directSubmitNextRetryAnnotation] = nextRetry.UTC().Format(time.RFC3339Nano)
		if patchErr := r.Patch(ctx, job, client.MergeFrom(orig)); patchErr != nil {
			if apierrors.IsConflict(patchErr) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, patchErr
		}

		setSubmitWaitCondition(job, reasonSubmitRetrying, msg)
		if updateErr := r.Status().Update(ctx, job); updateErr != nil {
			if apierrors.IsConflict(updateErr) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, updateErr
		}
		return ctrl.Result{RequeueAfter: delay}, nil
	}

	preparingEnd = "The agent started the job"

	// The start happened: record the override (event and Agent counter) if
	// admission flagged it, once per start.
	r.recordQuotaOverrideStart(ctx, job)

	if job.Annotations != nil {
		_, hasAttempts := job.Annotations[directSubmitAttemptsAnnotation]
		_, hasNext := job.Annotations[directSubmitNextRetryAnnotation]
		if hasAttempts || hasNext {
			orig := job.DeepCopy()
			delete(job.Annotations, directSubmitAttemptsAnnotation)
			delete(job.Annotations, directSubmitNextRetryAnnotation)
			if patchErr := r.Patch(ctx, job, client.MergeFrom(orig)); patchErr != nil && !apierrors.IsConflict(patchErr) {
				logging.Fail(logger, logging.LevelWarn, "job-submit-clear-annotations:"+job.Namespace+"/"+job.Name, "clear the direct submit retry annotations", patchErr,
					logging.Object("Job", job.Namespace, job.Name), logging.Action("ignored"), logging.Hint("the stale annotations are cleared on the next submit"))
			}
		}
	}

	job.Status.JobID = started.JobID
	// Stored on Job.status.effective only after the daemon confirms start.
	if effectiveStatus != nil {
		job.Status.Effective = effectiveStatus
	}
	if req.Access != nil {
		run := jobAccessTokenRun(job)
		withAccess := accessEnabled(job.Spec.Access) &&
			firstRefusedAccessReason(job.Status.Access) == "" &&
			accessAllGranted(job.Status.Access)
		if req.Access.Token != "" || req.Access.ServerToken != "" {
			run.setIssued(withAccess)
		}
		if err := run.record(ctx, r.Client, req.Access, withAccess, agentBootID(agent)); err != nil && !isHarmlessWriteError(err) {
			logging.Fail(logger, logging.LevelWarn, "job-access-token-record:"+job.Namespace+"/"+job.Name, "record the access token annotations", err,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("degraded"), logging.Hint("the token is delivered; its issuance is recorded on the next reconcile"))
		}
	}
	if req.Credentials != nil {
		run := jobRunCredsRun(job)
		run.setCondition(metav1.ConditionTrue, runCredsReasonDelivered, "Per-run credentials were delivered")
		if err := run.record(ctx, r.Client, runCredsHash, agentBootID(agent)); err != nil && !isHarmlessWriteError(err) {
			logging.Fail(logger, logging.LevelWarn, "job-run-creds-record:"+job.Namespace+"/"+job.Name, "record the per-run credential annotations", err,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("degraded"), logging.Hint("the credentials were delivered; their fingerprint is recorded on the next reconcile"))
		}
	}
	job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
	job.Status.ObservedGeneration = job.Generation
	job.Status.QueuedAt = nil
	if job.Status.StartTime == nil {
		now := metav1.NewTime(r.now())
		job.Status.StartTime = &now
	}
	meta.SetStatusCondition(&job.Status.Conditions, sanitizeCondition(metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeReady,
		Status:  metav1.ConditionTrue,
		Reason:  reasonWorkerJobStarted,
		Message: fmt.Sprintf("Job started (ID %s)", started.JobID),
	}))
	if err := r.Status().Update(ctx, job); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	if err := r.recordJobStart(ctx, agent, job, cfg.quota); err != nil {
		logReconcileFailure(logger, err, "record the start of the job for the quota", job, logging.Action("degraded"), logging.Hint("the job runs without the quota start being recorded"))
	}

	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, "Normal", reasonWorkerJobStarted, "StartJob", "Started worker job %s", started.JobID)
	}
	return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}
