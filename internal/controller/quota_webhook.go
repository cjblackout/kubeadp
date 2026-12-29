// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	cradmission "sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// webhookAgentTimeout bounds the provider refresh issued by the admission
// webhook. If the agent does not answer within this time the decision falls
// back to the stored snapshot, and when no reading is fresh the quota is
// unreadable: refused in Strict, warning and hold in Warn. The API server
// kills the whole webhook call at its timeout (webhook.timeoutSeconds), so
// this stays well below it.
var webhookAgentTimeout = 5 * time.Second

// JobQuotaWebhook re-reads the provider quota of a Job's Agent when the Job
// is submitted (CREATE), so the admission decision reflects the current
// quota, not the last mirrored reading.
//
// It only does anything for Agents that have a provider quota in Warn or
// Strict mode; every other Job passes without any call to the agent. In Warn
// mode a violation is returned as an admission warning (the Job is created
// and held by the start gate); in Strict mode it is a denial. The refusal
// message for Strict names when the next start is possible, the warning for
// Warn names the override annotation. When the quota cannot be read at all or
// the newest reading is stale, the same refusal/warning applies in Strict
// and Warn alike: no Job starts until a reading succeeds and allows it.
//
// Only a controller that is down lets the creation pass: the
// ValidatingWebhookConfiguration uses failurePolicy Ignore and every internal
// failure of the webhook itself fails open. An agent that does not answer
// does NOT fail open: the quota is unreadable, so Strict refuses the Job and
// Warn warns and holds it at the start gate, which starts it once a reading
// succeeds and allows it.
type JobQuotaWebhook struct {
	Client client.Client
	Gate   *QuotaGate
	Clock  clock.PassiveClock
}

// now returns the current time, using the injected clock when set.
func (w *JobQuotaWebhook) now() time.Time {
	if w.Clock != nil {
		return w.Clock.Now()
	}
	return time.Now()
}

// Handle implements admission.Handler.
func (w *JobQuotaWebhook) Handle(ctx context.Context, req cradmission.Request) cradmission.Response {
	log := log.FromContext(ctx)
	if req.Operation != admissionv1.Create {
		return cradmission.Allowed("")
	}
	var job kubeadpv1alpha1.Job
	if err := decodeJob(&req.Object, &job); err != nil {
		logging.Log(log, logging.LevelWarn, "decode the Job for the quota check", err, logging.Object("Job", req.Namespace, req.Name), logging.Action("ignored"), logging.Hint("the quota check is skipped and the job is allowed"))
		return cradmission.Allowed("")
	}
	if job.Spec.AgentRef == nil {
		return cradmission.Allowed("")
	}

	// Jobs created by a CronJob are only refused at submission when the
	// CronJob opted in (spec.skipOnFailure); otherwise the Job is created
	// and the provider-quota gate at job start applies.
	if cronJobName, ok := job.Labels[kubeadpv1alpha1.CronJobLabelKey]; ok && cronJobName != "" {
		cronJob := &kubeadpv1alpha1.CronJob{}
		if err := w.Client.Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: cronJobName}, cronJob); err != nil {
			log.Info("quota webhook: CronJob not found, allowing", "cronjob", cronJobName)
			return cradmission.Allowed("")
		}
		if !cronJob.Spec.SkipOnFailure {
			return cradmission.Allowed("")
		}
	}

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: job.Spec.AgentRef.Name}, agent); err != nil {
		log.Info("quota webhook: Agent not found, allowing", "agent", job.Spec.AgentRef.Name)
		return cradmission.Allowed("")
	}

	provider := w.providerFor(ctx, agent)
	if provider == nil {
		return cradmission.Allowed("")
	}
	mode := effectiveEnforcement(provider)
	if mode != kubeadpv1alpha1.QuotaEnforcementWarn && mode != kubeadpv1alpha1.QuotaEnforcementStrict {
		return cradmission.Allowed("")
	}

	// The override annotation applies in Warn mode only.
	if job.Annotations[kubeadpv1alpha1.AnnotationQuotaOverride] == "true" && mode == kubeadpv1alpha1.QuotaEnforcementWarn {
		return cradmission.Allowed("")
	}

	now := w.now()
	accountKey := provider.AccountKey
	if accountKey == "" {
		accountKey = "default"
	}
	engine := agentEngineString(agent)

	// Read the quota again: a refreshed snapshot from the agent, shared by
	// concurrent and recent submissions, falling back to the stored
	// snapshot when the agent does not answer.
	stored := heldQuotaSnapshotFromStatus(agent, engine, accountKey)
	var snap *kubeadp.QuotaSnapshot
	var readErr error
	dryRun := req.DryRun != nil && *req.DryRun
	worker, err := buildWorkerClientForAgent(ctx, w.Client, agent)
	if err != nil {
		readErr = err
	} else if fresh, rerr, ok := w.Gate.SubmissionRead(ctx, worker, agent, provider, stored, dryRun, now); ok {
		if rerr != nil {
			// The newest reading failed but a snapshot was returned: keep the
			// error, the message names it.
			readErr = rerr
		}
		snap = fresh
	} else if rerr != nil {
		readErr = rerr
	}
	if snap == nil {
		snap = stored
	}

	// The provider quota is unreadable when it cannot be read at all or the
	// newest reading is stale. If it cannot be read again, something is wrong
	// and no Job starts: in Strict mode the Job is refused here, in Warn mode
	// it is created with a warning and held by the start gate, and it starts
	// by itself once a reading succeeds and allows it. A snapshot without
	// windows means the engine has no provider quota: nothing can be violated,
	// so it is not unreadable.
	noQuotaSource := snap != nil && len(snap.Windows) == 0
	if !noQuotaSource && (snap == nil || snapshotFetchedStale(snap, quotaStaleAfter(provider), now) || anyWindowResetPassed(snap, now)) {
		msg := quotaUnreadableReason(agent.Name, readErr, snap)
		// A dry run never issues a refresh, so an unreadable or old snapshot
		// cannot be checked: allow the creation with a warning instead of a
		// refusal the real submission might not get.
		if dryRun {
			return cradmission.Allowed("").WithWarnings("The provider quota was not checked: " + msg)
		}
		if mode == kubeadpv1alpha1.QuotaEnforcementStrict {
			return cradmission.Denied(msg)
		}
		return cradmission.Allowed("").WithWarnings(asSentence(msg) + " The job is held until the quota allows again or the annotation kubeadp.io/quota-override=true is set.")
	}

	evals, _, violations := EvaluateQuota(provider, snap, now)
	if len(violations) == 0 {
		return cradmission.Allowed("")
	}

	message := quotaBlockedMessage(agent.Name, evals, now)
	if mode == kubeadpv1alpha1.QuotaEnforcementStrict {
		return cradmission.Denied(asSentence(message) + nextStartSuffix(provider, snap, now))
	}
	return cradmission.Allowed("").WithWarnings(asSentence(message) + " The job is held until the quota allows again or the annotation kubeadp.io/quota-override=true is set.")
}

// decodeJob decodes the Job from the admission request's object. The API
// server sends the object as raw JSON; a direct *Job reference is accepted as
// well so the handler can be exercised in-process by the unit tests.
func decodeJob(raw *runtime.RawExtension, job *kubeadpv1alpha1.Job) error {
	if len(raw.Raw) > 0 {
		return json.Unmarshal(raw.Raw, job)
	}
	if obj, ok := raw.Object.(*kubeadpv1alpha1.Job); ok {
		*job = *obj
		return nil
	}
	return fmt.Errorf("admission object is not a Job")
}

// providerFor resolves the provider quota of the agent from its own spec or
// its AgentTemplate, mirroring the worker sync.
func (w *JobQuotaWebhook) providerFor(ctx context.Context, agent *kubeadpv1alpha1.Agent) *kubeadpv1alpha1.QuotaProvider {
	if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
		return agent.Spec.Quota.Provider
	}
	if agent.Spec.TemplateRef != nil {
		if cfg, err := ResolveAgentConfigFromTemplate(ctx, w.Client, agent); err == nil && cfg.quota != nil {
			return cfg.quota.Provider
		}
	}
	return nil
}

// asSentence ends a message with a full stop, so that another sentence can follow.
func asSentence(message string) string {
	return strings.TrimRight(message, ". ") + "."
}

// nextStartSuffix appends when the next start is possible, based on the
// snapshot's violating windows: the time at which all of them allow a start
// again (a weekly pace violation names the next pace step, not the reset of
// an unrelated window).
func nextStartSuffix(provider *kubeadpv1alpha1.QuotaProvider, snap *kubeadp.QuotaSnapshot, now time.Time) string {
	evals, _, _ := EvaluateQuota(provider, snap, now)
	next, _ := violatedWindowTimes(evals, now)
	if next.IsZero() {
		return " The next start is possible once the quota allows again."
	}
	return fmt.Sprintf(" The next start is possible at %s.", next.UTC().Format(time.RFC3339))
}
