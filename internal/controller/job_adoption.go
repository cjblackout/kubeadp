// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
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
}

// SetupWithManager registers the controller, triggering both on Agent changes
// in a peer group and on Job changes (so an adopted or manually created Job for
// a worker job stops further adoption attempts promptly).
func (r *JobAdoptionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("job-adoption").
		For(&kubeadpv1alpha1.Agent{}).
		Watches(&kubeadpv1alpha1.Job{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			job, ok := obj.(*kubeadpv1alpha1.Job)
			if !ok || job.Spec.AgentRef == nil {
				return nil
			}
			agent := job.Spec.AgentRef.Name
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: agent, Namespace: job.Namespace}}}
		})).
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

	for _, w := range workers {
		_ = gcOrphanJobA2AIdentities(ctx, r.Client, w.Namespace, 30*time.Minute, time.Now())
		if err := r.reconcileWorkerAdoptions(ctx, w, orchestrators, adoption); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: AdoptionDefaultInterval}, nil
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
// orchestrators.
func (r *JobAdoptionReconciler) reconcileWorkerAdoptions(ctx context.Context, worker *kubeadpv1alpha1.Agent, orchestrators []*kubeadpv1alpha1.Agent, adoption *kubeadpv1alpha1.OrchestratorAdoptionConfig) error {
	workerTeam := ""
	if worker.Spec.TeamRef != nil {
		workerTeam = worker.Spec.TeamRef.Name
	}
	logger := log.FromContext(ctx).WithValues("worker", worker.Name, "team", workerTeam)
	if adoption.Enabled == nil || !*adoption.Enabled {
		r.setCappedCondition(ctx, orchestrators, metav1.ConditionFalse, AdoptionReasonWithinCap,
			fmt.Sprintf("job adoption is disabled for team %q", workerTeam))
		return nil
	}

	workerJobs, err := r.listWorkerJobs(ctx, worker)
	if err != nil {
		logger.Info("listing worker jobs failed; adoption deferred", "error", err.Error())
		return nil
	}

	existing, err := r.indexExistingJobs(ctx, worker)
	if err != nil {
		return err
	}
	tombstones, err := r.loadTombstones(ctx, worker)
	if err != nil {
		return err
	}

	now := time.Now()
	var pending []kubeadp.Job
	for _, j := range workerJobs {
		if existing[j.JobID] {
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

	alreadyAdopted := r.countAdoptedJobs(ctx, worker.Namespace, workerTeam)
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
				return err
			}
			created++
			headroom--
			if r.Recorder != nil {
				r.Recorder.Eventf(worker, nil, corev1.EventTypeNormal, "JobAdopted", "Adopt", "Adopted worker job %s as Job %s", j.JobID, adoptedJobName(worker.Name, j.JobID))
			}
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
	return nil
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

// indexExistingJobs returns a set of worker job ids that already have a Job CR
// bound to them (spec.attach.jobId or status.jobId), so they are never adopted
// twice.
func (r *JobAdoptionReconciler) indexExistingJobs(ctx context.Context, worker *kubeadpv1alpha1.Agent) (map[string]bool, error) {
	existing := map[string]bool{}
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
			existing[id] = true
		}
	}
	return existing, nil
}

// countAdoptedJobs returns how many active adopted Job CRs currently belong to
// the team (or namespace when team is empty).
func (r *JobAdoptionReconciler) countAdoptedJobs(ctx context.Context, namespace, team string) int {
	labels := client.MatchingLabels{AdoptionLabelApp: "true"}
	if team != "" {
		labels[teams.TeamLabel] = team
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list,
		client.InNamespace(namespace),
		labels); err != nil {
		return 0
	}
	active := 0
	for i := range list.Items {
		if !isJobFinished(list.Items[i].Status.Phase) {
			active++
		}
	}
	return active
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
// (agent, jobId): if the Job already exists nothing is done.
func (r *JobAdoptionReconciler) adopt(ctx context.Context, worker *kubeadpv1alpha1.Agent, j kubeadp.Job) error {
	name := adoptedJobName(worker.Name, j.JobID)
	existing := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: worker.Namespace}, existing); err == nil {
		return nil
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
	if origin == teams.OriginSession && j.JobsetID != "" && len(j.JobsetID) <= 63 {
		labels[teams.OriginSessionLabel] = j.JobsetID
	}
	annotations := map[string]string{
		kubeadpv1alpha1.AnnotationAdoptedPrompt: firstPromptLine(j.Prompt),
	}
	if j.JobsetID != "" {
		annotations[kubeadpv1alpha1.AnnotationAdoptedFrom] = j.JobsetID
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   worker.Namespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: worker.Name},
			Attach:   &kubeadpv1alpha1.JobAttach{JobID: j.JobID},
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
	if j.JobsetID != "" {
		return "session"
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
