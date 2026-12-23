// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/teams"
)

// Adoption constants and defaults.
const (
	// AdoptionConfigMapSuffix is appended to an agent name to form the name of
	// the ConfigMap holding the adoption tombstones for that worker.
	AdoptionConfigMapSuffix = "-adoption-tombstones"
	// AdoptionDefaultInterval is how often the adoption reconciler re-checks a
	// worker's jobs.
	AdoptionDefaultInterval = 30 * time.Second
	// AdoptionLookback is the window in which a worker job created outside of a
	// Job CR is considered adoptable, even when it already finished.
	AdoptionLookback = 24 * time.Hour
	// AdoptionMaxTombstones bounds the tombstone ConfigMap entry count; the
	// oldest entries are dropped first.
	AdoptionMaxTombstones = 2000

	// AdoptionConditionAdoptionCapped is set on orchestrator Agents when the
	// peer group's adopted-job cap is reached.
	AdoptionConditionAdoptionCapped = "AdoptionCapped"
	// AdoptionReasonCapReached is the reason for AdoptionCapped True.
	AdoptionReasonCapReached = "CapReached"
	// AdoptionReasonWithinCap is the reason for AdoptionCapped False.
	AdoptionReasonWithinCap = "WithinCap"

	// AdoptionLabelApp marks a Job CR created by the adoption reconciler.
	AdoptionLabelApp = "kubeadp.io/adopted"

	// adoptionHardCap is a safety ceiling on adopted Jobs per worker independent
	// of the per-team configured cap.
	adoptionHardCap = 1000

	// adoptionMaxNameLen bounds the generated Job/ConfigMap name.
	adoptionMaxNameLen = 63

	// adoptionDefaultMaxActiveJobs is the default per-team adoption cap.
	adoptionDefaultMaxActiveJobs = 200
)

type workerPollState struct {
	lastPoll time.Time
	failing  bool
	lastErr  string
}

// JobAdoptionReconciler mirrors worker jobs that were started outside of a Job
// CR (typically by an orchestrator session via kubeadp-cli start, i.e. the jobset
// identity) into Job resources, so the dashboard, quota, retention, kubectl and
// RBAC see them. It only considers worker Agents that belong to a peer group
// containing at least one orchestrator Agent in the same namespace, and adopts
// a worker job only when no Job CR is bound to it yet.
//
// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agents,verbs=get;list;watch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agents/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
type JobAdoptionReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
	// Clock provides current time (defaults to clock.RealClock{}).
	Clock clock.PassiveClock

	pollMu    sync.Mutex
	pollState map[types.NamespacedName]*workerPollState
}

func (r *JobAdoptionReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return time.Now()
}

func (r *JobAdoptionReconciler) ensurePollStateLocked(key types.NamespacedName) *workerPollState {
	if r.pollState == nil {
		r.pollState = make(map[types.NamespacedName]*workerPollState)
	}
	st := r.pollState[key]
	if st == nil {
		st = &workerPollState{}
		r.pollState[key] = st
	}
	return st
}

func (r *JobAdoptionReconciler) getPollState(key types.NamespacedName) workerPollState {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	if st := r.pollState[key]; st != nil {
		return *st
	}
	return workerPollState{}
}

func (r *JobAdoptionReconciler) markPolled(key types.NamespacedName, at time.Time) {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	r.ensurePollStateLocked(key).lastPoll = at
}

func (r *JobAdoptionReconciler) clearLastPoll(key types.NamespacedName) {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	if st := r.pollState[key]; st != nil {
		st.lastPoll = time.Time{}
	}
}

func (r *JobAdoptionReconciler) recordPollOutcome(key types.NamespacedName, err error) (logFailing, logRecovered bool) {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	st := r.ensurePollStateLocked(key)
	if err != nil {
		if !st.failing {
			st.failing = true
			st.lastErr = err.Error()
			return true, false
		}
		st.lastErr = err.Error()
		return false, false
	}
	if st.failing {
		st.failing = false
		st.lastErr = ""
		return false, true
	}
	return false, false
}

func agentReachableStatus(a *kubeadpv1alpha1.Agent) metav1.ConditionStatus {
	if cond := meta.FindStatusCondition(a.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil {
		return cond.Status
	}
	return metav1.ConditionUnknown
}

func shouldSkipWorkerForAdoption(worker *kubeadpv1alpha1.Agent) (bool, string) {
	if worker.Spec.Suspend {
		return true, "suspended"
	}
	if !worker.DeletionTimestamp.IsZero() {
		return true, "deleting"
	}
	if cond := meta.FindStatusCondition(worker.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil && cond.Status == metav1.ConditionFalse {
		return true, "unreachable"
	}
	return false, ""
}

func jobBoundID(j *kubeadpv1alpha1.Job) string {
	if j.Spec.Attach != nil && j.Spec.Attach.JobID != "" {
		return j.Spec.Attach.JobID
	}
	return j.Status.JobID
}

func adoptionAgentPredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return true
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return false
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return false
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldAgent, okOld := e.ObjectOld.(*kubeadpv1alpha1.Agent)
			newAgent, okNew := e.ObjectNew.(*kubeadpv1alpha1.Agent)
			if !okOld || !okNew {
				return false
			}
			if oldAgent.GetGeneration() != newAgent.GetGeneration() {
				return true
			}
			if oldAgent.GetDeletionTimestamp().IsZero() != newAgent.GetDeletionTimestamp().IsZero() {
				return true
			}
			if oldAgent.Status.URL != newAgent.Status.URL {
				return true
			}
			return agentReachableStatus(oldAgent) != agentReachableStatus(newAgent)
		},
	}
}

func adoptionJobPredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return true
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return true
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return false
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldJob, okOld := e.ObjectOld.(*kubeadpv1alpha1.Job)
			newJob, okNew := e.ObjectNew.(*kubeadpv1alpha1.Job)
			if !okOld || !okNew {
				return false
			}
			return jobBoundID(oldJob) != jobBoundID(newJob) ||
				jobAgentName(oldJob) != jobAgentName(newJob) ||
				isJobFinished(oldJob.Status.Phase) != isJobFinished(newJob.Status.Phase)
		},
	}
}

// SetupWithManager registers the controller, triggering both on adoption-relevant
// Agent changes in a peer group and on Job changes (so an adopted or manually
// created Job for a worker job stops further adoption attempts promptly).
func (r *JobAdoptionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("job-adoption").
		For(&kubeadpv1alpha1.Agent{}, builder.WithPredicates(adoptionAgentPredicate())).
		Watches(&kubeadpv1alpha1.Job{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			job, ok := obj.(*kubeadpv1alpha1.Job)
			if !ok || job.Spec.AgentRef == nil {
				return nil
			}
			agent := job.Spec.AgentRef.Name
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: agent, Namespace: job.Namespace}}}
		}), builder.WithPredicates(adoptionJobPredicate())).
		Complete(r)
}

// Reconcile lists the worker jobs of every eligible worker Agent of a peer
// group and creates a Job CR for each worker job that has none yet, subject to
// the adoption tombstone set and the peer group's adoption cap. It returns a
// periodic requeue so new jobs started by an orchestrator are picked up within
// ~30 seconds, and it also runs whenever a Job or Agent event triggers it.
func (r *JobAdoptionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if req.Name == "" {
		// A cluster-wide trigger during startup has no specific agent.
		return ctrl.Result{RequeueAfter: AdoptionDefaultInterval}, nil
	}

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, req.NamespacedName, agent); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if agent.Spec.TeamRef == nil || agent.Spec.TeamRef.Name == "" {
		return ctrl.Result{}, nil
	}

	group := agent.Spec.TeamRef.Name

	var all kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &all, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, err
	}

	var orchestrators []*kubeadpv1alpha1.Agent
	var workers []*kubeadpv1alpha1.Agent
	for i := range all.Items {
		m := &all.Items[i]
		if m.Spec.TeamRef == nil || m.Spec.TeamRef.Name != group {
			continue
		}
		if IsOrchestrator(m) {
			orchestrators = append(orchestrators, m)
		} else {
			workers = append(workers, m)
		}
	}
	if len(orchestrators) == 0 || len(workers) == 0 {
		// No valid team: nothing to adopt. Never gate on conditions.
		return ctrl.Result{RequeueAfter: AdoptionDefaultInterval}, nil
	}

	adoption := adoptionConfig(orchestrators)

	// Scope worker reconciles to the requested worker so an event on one worker
	// does not fan out and poll every other member of the team. Orchestrator
	// events may change team-wide adoption settings, so they evaluate all workers
	// (still rate-limited per worker by pollState).
	targets := workers
	if !IsOrchestrator(agent) {
		targets = []*kubeadpv1alpha1.Agent{agent}
	}

	_ = gcOrphanJobA2AIdentities(ctx, r.Client, req.Namespace, 30*time.Minute, r.now())

	var nextRequeue time.Duration
	for _, w := range targets {
		requeue, err := r.reconcileWorkerAdoptions(ctx, w, orchestrators, adoption)
		if err != nil {
			return ctrl.Result{}, err
		}
		if requeue > 0 && (nextRequeue == 0 || requeue < nextRequeue) {
			nextRequeue = requeue
		}
	}
	return ctrl.Result{RequeueAfter: nextRequeue}, nil
}

// adoptionConfig derives the effective adoption settings of the peer group
// from its orchestrator Agents. The first orchestrator that sets an option
// wins; otherwise the documented defaults apply.
func adoptionConfig(orchestrators []*kubeadpv1alpha1.Agent) *kubeadpv1alpha1.OrchestratorAdoptionConfig {
	out := &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: adoptionDefaultMaxActiveJobs}
	var seenEnabled, seenMax bool
	for _, o := range orchestrators {
		cfg := orchestratorSpec(o).Adoption
		if cfg == nil {
			continue
		}
		if !seenEnabled && cfg.Enabled != nil {
			out.Enabled = cfg.Enabled
			seenEnabled = true
		}
		if !seenMax && cfg.MaxActiveJobs > 0 {
			out.MaxActiveJobs = cfg.MaxActiveJobs
			seenMax = true
		}
	}
	return out
}

// reconcileWorkerAdoptions lists one worker's jobs and creates Job CRs for the
// adoptable ones, then updates the AdoptionCapped condition on the group's
// orchestrators. It returns the desired requeue delay for this worker (0 when
// the worker is skipped because it is suspended, deleting, or unreachable).
func (r *JobAdoptionReconciler) reconcileWorkerAdoptions(ctx context.Context, worker *kubeadpv1alpha1.Agent, orchestrators []*kubeadpv1alpha1.Agent, adoption *kubeadpv1alpha1.OrchestratorAdoptionConfig) (time.Duration, error) {
	workerTeam := ""
	if worker.Spec.TeamRef != nil {
		workerTeam = worker.Spec.TeamRef.Name
	}
	logger := log.FromContext(ctx).WithValues("worker", worker.Name, "team", workerTeam)
	key := types.NamespacedName{Name: worker.Name, Namespace: worker.Namespace}

	if skip, reason := shouldSkipWorkerForAdoption(worker); skip {
		// Clear lastPoll so the worker is polled promptly once resumed or reachable again.
		r.clearLastPoll(key)
		logger.V(1).Info("skipping worker adoption", "reason", reason)
		return 0, nil
	}

	if adoption.Enabled == nil || !*adoption.Enabled {
		r.setCappedCondition(ctx, orchestrators, metav1.ConditionFalse, AdoptionReasonWithinCap,
			fmt.Sprintf("job adoption is disabled for team %q", workerTeam))
		return AdoptionDefaultInterval, nil
	}

	if worker.Status.URL == "" {
		return AdoptionDefaultInterval, nil
	}

	now := r.now()
	st := r.getPollState(key)
	if !st.lastPoll.IsZero() {
		if elapsed := now.Sub(st.lastPoll); elapsed < AdoptionDefaultInterval {
			return AdoptionDefaultInterval - elapsed, nil
		}
	}
	r.markPolled(key, now)

	workerJobs, err := r.listWorkerJobs(ctx, worker)
	logFailing, logRecovered := r.recordPollOutcome(key, err)
	if err != nil {
		if logFailing {
			logger.Info("listing worker jobs failed; adoption deferred", "error", err.Error())
		}
		return AdoptionDefaultInterval, nil
	}
	if logRecovered {
		logger.Info("listing worker jobs recovered")
	}

	existing, err := r.indexExistingJobs(ctx, worker)
	if err != nil {
		return 0, err
	}
	tombstones, err := r.loadTombstones(ctx, worker)
	if err != nil {
		return 0, err
	}

	// pending are worker jobs without a Job CR yet; repair are worker jobs
	// whose Job CR already exists but was created by adoption and still lacks
	// its A2A identity (the first attempt failed after the Create).
	var pending, repair []kubeadp.Job
	for _, j := range workerJobs {
		if ex := existing[j.JobID]; ex != nil {
			if ex.Labels[AdoptionLabelApp] == "true" {
				repair = append(repair, j)
			}
			continue
		}
		// The worker job was started with an idempotency key that matches an
		// existing Job's UID: an existing Job already owns it, so never adopt a
		// second Job object for it (covers the pre-status.jobId window).
		if j.IdempotencyKey != "" && existing[j.IdempotencyKey] != nil {
			continue
		}
		if tombstones[j.JobID] {
			continue
		}
		if !adoptable(j, now) {
			continue
		}
		pending = append(pending, j)
	}

	alreadyAdopted, err := r.countAdoptedJobs(ctx, worker.Namespace, workerTeam)
	if err != nil {
		return 0, err
	}
	cap := adoptionMaxActive(adoption)
	headroom := int(cap) - alreadyAdopted
	created := 0
	capped := headroom <= 0
	if !capped {
		for _, j := range pending {
			if headroom <= 0 || created >= adoptionHardCap {
				capped = true
				break
			}
			if err := r.adopt(ctx, worker, j); err != nil {
				if apierrors.IsAlreadyExists(err) {
					continue
				}
				return 0, err
			}
			created++
			headroom--
			if r.Recorder != nil {
				r.Recorder.Eventf(worker, nil, corev1.EventTypeNormal, "JobAdopted", "Adopt", "Adopted worker job %s as Job %s", j.JobID, adoptedJobName(worker.Name, j.JobID))
			}
		}
	}

	// Attaching the identity of an already adopted Job does not count against
	// the cap, so it happens regardless of the cap state.
	for _, j := range repair {
		if err := r.adopt(ctx, worker, j); err != nil {
			if apierrors.IsAlreadyExists(err) {
				continue
			}
			return 0, err
		}
	}

	if capped {
		r.setCappedCondition(ctx, orchestrators, metav1.ConditionTrue, AdoptionReasonCapReached,
			fmt.Sprintf("adopted-job cap of %d reached for team %q", cap, workerTeam))
	} else {
		r.setCappedCondition(ctx, orchestrators, metav1.ConditionFalse, AdoptionReasonWithinCap,
			fmt.Sprintf("%d adopted Job(s) under the cap of %d", alreadyAdopted+created, cap))
	}
	logger.V(1).Info("reconciled adoptions", "pending", len(pending), "created", created, "alreadyAdopted", alreadyAdopted, "cap", cap)
	return AdoptionDefaultInterval, nil
}

// setCappedCondition writes the AdoptionCapped condition onto every
// orchestrator of the peer group. Informational only: it never blocks jobs
// that are already adopted.
func (r *JobAdoptionReconciler) setCappedCondition(ctx context.Context, orchestrators []*kubeadpv1alpha1.Agent, status metav1.ConditionStatus, reason, message string) {
	for _, o := range orchestrators {
		cur := meta.FindStatusCondition(o.Status.Conditions, AdoptionConditionAdoptionCapped)
		if cur != nil && cur.Status == status && cur.Reason == reason {
			continue
		}
		setAgentCondition(o, AdoptionConditionAdoptionCapped, status, reason, message)
		if err := r.Client.Status().Update(ctx, o); err != nil {
			if apierrors.IsConflict(err) {
				continue
			}
			log.FromContext(ctx).Info("updating AdoptionCapped condition failed", "orchestrator", o.Name, "error", err.Error())
		}
	}
}

// listWorkerJobs returns the worker's job listing via the kubeadp client. A
// worker without a URL is skipped.
func (r *JobAdoptionReconciler) listWorkerJobs(ctx context.Context, worker *kubeadpv1alpha1.Agent) ([]kubeadp.Job, error) {
	if worker.Status.URL == "" {
		return nil, nil
	}
	wc, err := buildWorkerClientForAgent(ctx, r.Client, worker)
	if err != nil {
		return nil, err
	}
	return wc.List(ctx, kubeadp.ListFilter{})
}

// indexExistingJobs returns the Job CRs bound to worker job ids, so they are
// never adopted twice. A Job CR is bound to a worker job two ways:
//
//   - directly, via spec.attach.jobId or status.jobId; and
//   - indirectly, via the idempotency key: the worker persists the idempotency
//     key a start request carried (the controller sets it to the Job's UID), so
//     a worker job whose idempotency_key equals an existing Job's UID is owned
//     by that Job even before status.jobId has been written. This closes the
//     window between the worker accepting a submit and the controller writing
//     status.jobId, in which the job was previously seen as unbound and a
//     second, adopted Job object was created for it.
//
// Workers that predate the idempotency_key field in the job list simply omit it,
// so the key match is a no-op for them (safe fallback: they are covered by the
// direct link once status.jobId lands).
func (r *JobAdoptionReconciler) indexExistingJobs(ctx context.Context, worker *kubeadpv1alpha1.Agent) (map[string]*kubeadpv1alpha1.Job, error) {
	existing := map[string]*kubeadpv1alpha1.Job{}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace(worker.Namespace)); err != nil {
		return nil, err
	}
	for i := range list.Items {
		j := &list.Items[i]
		var id string
		if j.Spec.Attach != nil {
			id = j.Spec.Attach.JobID
		}
		if id == "" {
			id = j.Status.JobID
		}
		if id != "" {
			existing[id] = j
		}
		if len(j.UID) > 0 {
			existing[string(j.UID)] = j
		}
	}
	return existing, nil
}

// countAdoptedJobs returns how many active adopted Job CRs currently belong to
// the team (or namespace when team is empty). A failed list is an error: it
// must not read as an empty cap.
func (r *JobAdoptionReconciler) countAdoptedJobs(ctx context.Context, namespace, team string) (int, error) {
	labels := client.MatchingLabels{AdoptionLabelApp: "true"}
	if team != "" {
		labels[teams.TeamLabel] = team
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list,
		client.InNamespace(namespace),
		labels); err != nil {
		return 0, err
	}
	active := 0
	for i := range list.Items {
		if !isJobFinished(list.Items[i].Status.Phase) {
			active++
		}
	}
	return active, nil
}

// loadTombstones returns the set of worker job ids recorded as deleted by the
// user, held in the worker's tombstone ConfigMap. Deleted adopted Jobs must not
// be re-adopted while the worker job still exists.
func (r *JobAdoptionReconciler) loadTombstones(ctx context.Context, worker *kubeadpv1alpha1.Agent) (map[string]bool, error) {
	cm := &corev1.ConfigMap{}
	key := types.NamespacedName{Name: adoptionTombstoneName(worker.Name), Namespace: worker.Namespace}
	if err := r.Get(ctx, key, cm); err != nil {
		if apierrors.IsNotFound(err) {
			return map[string]bool{}, nil
		}
		return nil, err
	}
	out := map[string]bool{}
	for k := range cm.Data {
		out[k] = true
	}
	return out, nil
}

// adopt creates the Job CR for a worker job. It is idempotent by
// (agent, jobId): if the Job already exists, only its A2A identity is attached
// again, because the first attempt may have failed right after the Create.
func (r *JobAdoptionReconciler) adopt(ctx context.Context, worker *kubeadpv1alpha1.Agent, j kubeadp.Job) error {
	name := adoptedJobName(worker.Name, j.JobID)
	existing := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: worker.Namespace}, existing); err == nil {
		return adoptJobA2AIdentity(ctx, r.Client, r.Scheme, existing, j.JobID)
	} else if !apierrors.IsNotFound(err) {
		return err
	}

	origin := adoptionOrigin(j)
	labels := map[string]string{
		AgentLabelKey:     worker.Name,
		AdoptionLabelApp:  "true",
		teams.OriginLabel: origin,
	}
	if worker.Spec.TeamRef != nil && worker.Spec.TeamRef.Name != "" {
		labels[teams.TeamLabel] = worker.Spec.TeamRef.Name
	}
	annotations := map[string]string{
		kubeadpv1alpha1.AnnotationAdoptedPrompt: firstPromptLine(j.Prompt),
	}

	project, repository, err := projectOfWorkerRepo(ctx, r.Client, worker, j.Project)
	if err != nil {
		return err
	}
	if project == "" {
		// An Agent stored before spec.projects was required: a Job without a
		// Project cannot be created.
		return nil
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   worker.Namespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:   &kubeadpv1alpha1.AgentReference{Name: worker.Name},
			Attach:     &kubeadpv1alpha1.JobAttach{JobID: j.JobID},
			Project:    project,
			Repository: repository,
		},
	}
	if err := r.Create(ctx, job); err != nil {
		return err
	}
	return adoptJobA2AIdentity(ctx, r.Client, r.Scheme, job, j.JobID)
}

// adoptionTombstoneName returns the ConfigMap name holding an agent's tombstones.
func adoptionTombstoneName(agent string) string {
	return trimmedName(agent + AdoptionConfigMapSuffix)
}

// adoptedJobName builds a DNS-1123-safe Job name for an adopted worker job.
func adoptedJobName(agent, jobID string) string {
	return strings.ToLower(trimmedName("adopted-" + agent + "-" + jobID))
}

// trimmedName normalizes a name to a safe length without leading/trailing dashes.
func trimmedName(s string) string {
	s = strings.Trim(s, "-")
	if len(s) <= adoptionMaxNameLen {
		return s
	}
	return strings.Trim(s[:adoptionMaxNameLen], "-")
}

// adoptionOrigin labels the origin of the worker job: "session" when the
// worker reports it (jobset identity), "external" otherwise.
func adoptionOrigin(j kubeadp.Job) string {
	if j.Origin != "" {
		return j.Origin
	}
	return "external"
}

// firstPromptLine returns the first non-empty line of the prompt for the
// adopted Job annotation.
func firstPromptLine(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if i := strings.IndexByte(p, '\n'); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimSpace(p)
	if len(p) > 200 {
		p = p[:200]
	}
	return p
}

// adoptable reports whether a worker job should be adopted: adopt only jobs
// created in the last AdoptionLookback (24h) or still running; adopted finished
// jobs older than the worker's retention are not adopted.
func adoptable(j kubeadp.Job, now time.Time) bool {
	if !isTerminalJobStatus(j.Status) {
		return true
	}
	created, err := time.Parse(time.RFC3339, j.CreatedAt)
	if err != nil {
		return false
	}
	return now.Sub(created) <= AdoptionLookback
}

// adoptionMaxActive returns the effective maximum of adopted Jobs for the peer
// group.
func adoptionMaxActive(a *kubeadpv1alpha1.OrchestratorAdoptionConfig) int32 {
	if a == nil || a.MaxActiveJobs <= 0 {
		return adoptionDefaultMaxActiveJobs
	}
	return a.MaxActiveJobs
}
