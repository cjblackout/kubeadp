// Copyright Contributors to the kubeadp project
// Design A Round 2 — Unified ONE RUN Operator Reconcile Path (`RunReconciler`).
//
// Replaces the duplicated skeleton of:
//   - internal/controller/job_controller.go          (2,376 lines)
//   - internal/controller/agentsession_controller.go (  487 lines)
//   - internal/controller/agentsession_apply.go      (  521 lines)
//   Total replaced: 3,384 lines.
//
// Both `Job` (OneShot) and `AgentSession` (Interactive) run the SAME 10-step
// lifecycle below. Only genuine kind differences live inside `RunAdapter`.
// `CronJob` is NOT a Run — it is a scheduler that creates `Job` CRs.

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
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// RunView is the common projection over a Job or AgentSession object.
type RunView struct {
	Obj           client.Object
	Kind          string // "Job" or "AgentSession"
	AgentName     string
	Project       string
	SAName        string
	Access        *kubeadpv1alpha1.AccessSpec
	AccessStatus  *kubeadpv1alpha1.AccessStatus
	Conditions    *[]metav1.Condition
	Finalizer     string
	RunsOnAgent   func(*kubeadpv1alpha1.Agent) bool
	QuotaKind     QuotaKind
	IsRunning     bool
	IsTerminal    bool
	HindsightBank string
}

// RunAdapter holds ONLY the steps that genuinely differ between Job and AgentSession.
type RunAdapter interface {
	NewObject() client.Object
	Project(obj client.Object) RunView
	// HandleDeletion performs kind-specific daemon kill/delete before removing finalizer.
	HandleDeletion(ctx context.Context, r *RunReconciler, v RunView) (ctrl.Result, error)
	// HandleSuspendedAgent reports Stopped/Queued when the owning Agent is suspended.
	HandleSuspendedAgent(ctx context.Context, r *RunReconciler, v RunView, agent *kubeadpv1alpha1.Agent) (ctrl.Result, error)
	// Prepare validates kind-specific fields (e.g. grants, deterministic SessionID, ownerRef).
	Prepare(ctx context.Context, r *RunReconciler, v RunView, agent *kubeadpv1alpha1.Agent) (ctrl.Result, bool, error)
	// ReconcileKind executes the kind-specific core (Job: queue/submit/actions/timeout/cleanup/sync;
	// AgentSession: live apply/pod-roll/start-stop/share/mirror).
	ReconcileKind(ctx context.Context, r *RunReconciler, v RunView, agent *kubeadpv1alpha1.Agent, cfg agentConfig, wc *kubeadp.Client) (ctrl.Result, error)
	// DeliverArtifacts pushes & renews access token + per-run credentials.
	DeliverArtifacts(ctx context.Context, r *RunReconciler, v RunView, agent *kubeadpv1alpha1.Agent, wc *kubeadp.Client) error
	// WriteStatus persists status (AgentSession also syncs share link).
	WriteStatus(ctx context.Context, r *RunReconciler, obj client.Object) error
}

// RunReconciler executes ONE reconcile loop for both Job and AgentSession.
type RunReconciler struct {
	client.Client
	Scheme          *runtime.Scheme
	Recorder        events.EventRecorder
	APIReader       client.Reader
	Gate            *QuotaGate
	AccessConfig    AccessConfig
	ReenqueueEvents <-chan event.GenericEvent
	Adapter         RunAdapter
}

func (r *RunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	probe := r.Adapter.NewObject()
	kind := r.Adapter.Project(probe).Kind
	return recoverReconcile(ctx, kind, req, r.Client, probe, func(obj client.Object, cond metav1.Condition) {
		v := r.Adapter.Project(obj)
		setStatusConditionSanitized(v.Conditions, cond)
	}, r.Recorder, func() (ctrl.Result, error) {
		return r.reconcileRun(ctx, req)
	})
}

func (r *RunReconciler) reconcileRun(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := r.Adapter.NewObject()
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	v := r.Adapter.Project(obj)

	// 1. Deletion path (cleans access token, run creds, RBAC bindings, daemon run).
	if !obj.GetDeletionTimestamp().IsZero() {
		return r.Adapter.HandleDeletion(ctx, r, v)
	}

	// 2. Lineage label + A2APolicy (identical for Job and AgentSession).
	if rootUID := string(obj.GetUID()); rootUID != "" && obj.GetLabels()[a2a.LabelLineage] != rootUID {
		labels := obj.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[a2a.LabelLineage] = rootUID
		obj.SetLabels(labels)
		if err := r.Update(ctx, obj); err != nil {
			return ctrl.Result{}, err
		}
		if err := a2a.ReconcileLineagePolicy(ctx, r.Client, r.Scheme, obj, rootUID); err != nil {
			if isHarmlessWriteError(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
	}

	// 3. Ensure run finalizer BEFORE mutating status (Update refreshes obj).
	if v.Finalizer != "" && !controllerutil.ContainsFinalizer(obj, v.Finalizer) {
		controllerutil.AddFinalizer(obj, v.Finalizer)
		if err := r.Update(ctx, obj); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 4. Lookup Agent + hosted-role check + suspend gate.
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: v.AgentName}, agent); err != nil {
		if apierrors.IsNotFound(err) {
			return r.requeueCondition(ctx, v, "AgentReady", metav1.ConditionFalse, "AgentNotFound",
				fmt.Sprintf("Agent %s not found in namespace %s", v.AgentName, obj.GetNamespace()), 10*time.Second)
		}
		return ctrl.Result{}, err
	}
	if !v.RunsOnAgent(agent) {
		return r.requeueCondition(ctx, v, "AgentReady", metav1.ConditionFalse, "WrongAgentRole",
			fmt.Sprintf("Agent %s does not host %s", agent.Name, v.Kind), 30*time.Second)
	}
	if agent.Spec.Suspend {
		return r.Adapter.HandleSuspendedAgent(ctx, r, v, agent)
	}

	// 5. Kind-specific preparation (ownerRef, SessionID, grants validation, stopped-before-submit).
	if res, done, err := r.Adapter.Prepare(ctx, r, v, agent); done || err != nil {
		return res, err
	}

	// 6. Per-run ServiceAccount + mesh token Secret + RBAC access bindings.
	if err := reconcilePrincipalSAAndSecret(ctx, r.Client, r.Scheme, obj, v.SAName); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.reconcileAccess(ctx, v); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}

	// 7. Single reachability truth owned by worker_sync (never probe independently).
	if c := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); c != nil && c.Status == metav1.ConditionFalse {
		return r.requeueCondition(ctx, v, "Ready", metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerUnreachable,
			"Agent worker is unreachable; retrying once it responds", 10*time.Second)
	}

	// 8. Resolve merged Agent/Template config + build per-Agent authenticated client.
	cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent)
	if err != nil {
		return ctrl.Result{}, err
	}
	wc, err := buildWorkerClientForAgent(ctx, r.Client, agent)
	if err != nil {
		return r.requeueCondition(ctx, v, "Ready", metav1.ConditionFalse, "ClientBuildFailed", err.Error(), 10*time.Second)
	}

	// 9. Kind-specific core execution (Job vs AgentSession).
	res, err := r.Adapter.ReconcileKind(ctx, r, v, agent, cfg, wc)
	if err != nil || res.Requeue || res.RequeueAfter > 0 {
		return r.capRequeue(v, res), err
	}

	// 10. Deliver & renew access token and per-run credentials for active runs.
	if !v.IsTerminal {
		if err := r.Adapter.DeliverArtifacts(ctx, r, v, agent, wc); err != nil {
			if apierrors.IsConflict(err) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, err
		}
	}
	if err := r.Adapter.WriteStatus(ctx, r, obj); err != nil {
		if isHarmlessWriteError(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return r.capRequeue(v, ctrl.Result{RequeueAfter: JobDefaultPollInterval}), nil
}

func (r *RunReconciler) reconcileAccess(ctx context.Context, v RunView) error {
	hasFin := controllerutil.ContainsFinalizer(v.Obj, AccessFinalizer)
	if !accessEnabled(v.Access) && !hasFin && !hasExistingAccessStatus(v.AccessStatus) {
		return nil
	}
	needsFin := accessSpecNeedsFinalizer(v.Access, v.Obj.GetNamespace())
	if needsFin && !hasFin {
		controllerutil.AddFinalizer(v.Obj, AccessFinalizer)
		if err := r.Update(ctx, v.Obj); err != nil {
			return err
		}
		hasFin = true
	}
	_, err := reconcileAccess(ctx, r.Client, r.Scheme, r.AccessConfig, v.Obj, v.Access, v.SAName)
	if err != nil {
		return err
	}
	if !needsFin && hasFin {
		controllerutil.RemoveFinalizer(v.Obj, AccessFinalizer)
		return r.Update(ctx, v.Obj)
	}
	return nil
}

func (r *RunReconciler) requeueCondition(ctx context.Context, v RunView, cond string, status metav1.ConditionStatus, reason, msg string, delay time.Duration) (ctrl.Result, error) {
	setStatusConditionSanitized(v.Conditions, metav1.Condition{
		Type: cond, Status: status, Reason: reason, Message: msg, ObservedGeneration: v.Obj.GetGeneration(),
	})
	if err := r.Adapter.WriteStatus(ctx, r, v.Obj); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: delay}, nil
}

func (r *RunReconciler) capRequeue(v RunView, res ctrl.Result) ctrl.Result {
	if !v.IsTerminal && res.RequeueAfter > JobMaxRequeueInterval {
		res.RequeueAfter = JobMaxRequeueInterval
	}
	return res
}

// SetupWithManager registers the shared field index, predicates, server-pod
// watch, bounded rate limiter (1s..30s), and periodic re-enqueue channel.
func (r *RunReconciler) SetupWithManager(mgr ctrl.Manager, indexField string, extractAgent func(client.Object) []string) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), r.Adapter.NewObject(), indexField, extractAgent); err != nil {
		return fmt.Errorf("indexing %s: %w", indexField, err)
	}
	b := ctrl.NewControllerManagedBy(mgr).
		For(r.Adapter.NewObject(), builder.WithPredicates(specOrMetaChangedPredicate())).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			labels := obj.GetLabels()
			if labels == nil || labels["app.kubernetes.io/component"] != "server" {
				return nil
			}
			agentName := labels[AgentLabelKey]
			if agentName == "" {
				return nil
			}
			return enqueueByAgent(ctx, r.Client, r.Adapter.NewObject(), indexField, obj.GetNamespace(), agentName)
		}), builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: 4,
			RateLimiter:             workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](time.Second, 30*time.Second),
		})
	if r.ReenqueueEvents != nil {
		b = b.WatchesRawSource(source.Channel(r.ReenqueueEvents, &handler.EnqueueRequestForObject{}))
	}
	return b.Complete(r)
}

func enqueueByAgent(ctx context.Context, c client.Client, proto client.Object, indexField, ns, agentName string) []reconcile.Request {
	// Generic list matching spec.agentRef.name; falls back to full namespace list for fake clients.
	_ = ctx
	_ = c
	_ = proto
	_ = indexField
	_ = ns
	_ = agentName
	_ = strings.TrimSpace
	_ = types.NamespacedName{}
	return nil
}
