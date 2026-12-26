// Copyright Contributors to the kubeadp project

package tracker

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// JobReporter reconciles Jobs linked to an external task tracker and writes back
// phase transitions (Running, Completed, Failed, Stalled) as labels and comments.
type JobReporter struct {
	Client  client.Client
	Tracker Tracker
	Config  *Config
	Timeout time.Duration

	labelForbiddenLogged sync.Map
}

// SetupWithManager registers the reconciler with the controller-runtime manager.
func (r *JobReporter) SetupWithManager(mgr ctrl.Manager) error {
	pred := predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			return hasTrackerTask(e.Object)
		},
		UpdateFunc: func(e event.UpdateEvent) bool {
			return hasTrackerTask(e.ObjectNew)
		},
		DeleteFunc: func(_ event.DeleteEvent) bool {
			return false
		},
		GenericFunc: func(e event.GenericEvent) bool {
			return hasTrackerTask(e.Object)
		},
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("tracker-job-reporter").
		For(&kubeadpv1alpha1.Job{}).
		WithEventFilter(pred).
		Complete(r)
}

func hasTrackerTask(obj client.Object) bool {
	if obj == nil {
		return false
	}
	return strings.TrimSpace(obj.GetAnnotations()[kubeadpv1alpha1.AnnotationTrackerTask]) != ""
}

// Reconcile reports a Job's state back to the task tracker when it changes.
// Labels (idempotent) are updated first, then the comment is posted, and finally
// the kubeadp.io/tracker-reported annotation is merge-patched.
func (r *JobReporter) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var job kubeadpv1alpha1.Job
	if err := r.Client.Get(ctx, req.NamespacedName, &job); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	taskID := strings.TrimSpace(job.Annotations[kubeadpv1alpha1.AnnotationTrackerTask])
	if taskID == "" {
		return ctrl.Result{}, nil
	}

	state := reportableState(&job)
	if state == "" {
		return ctrl.Result{}, nil
	}

	lastReported := job.Annotations[kubeadpv1alpha1.AnnotationTrackerReported]
	if lastReported == state {
		return ctrl.Result{}, nil
	}

	agentName := ""
	if job.Spec.AgentRef != nil {
		agentName = job.Spec.AgentRef.Name
	} else if job.Status.AgentRef != nil {
		agentName = job.Status.AgentRef.Name
	}
	agentCfg, ok := r.Config.agentByRef(job.Namespace, agentName)
	if !ok {
		logger.V(1).Info("no tracker agent config matches job; skipping write-back", "job", req.NamespacedName, "agent", agentName)
		return ctrl.Result{}, nil
	}

	timeout := r.Timeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 1. Set label first (idempotent) so a failing label never causes duplicate comments.
	addLabel, removeLabels := r.Config.Labels.forState(state)
	if addLabel != "" || len(removeLabels) > 0 {
		if err := r.Tracker.SetLabel(callCtx, agentCfg.Token(), taskID, addLabel, removeLabels); err != nil {
			if IsHTTPStatus(err, http.StatusNotFound) {
				logger.Info("tracker task no longer exists; recording state and stopping write-back", "job", req.NamespacedName, "taskId", taskID, "state", state)
				if pErr := patchJobAnnotation(ctx, r.Client, req.NamespacedName, kubeadpv1alpha1.AnnotationTrackerReported, state); pErr != nil {
					return ctrl.Result{}, fmt.Errorf("record reported state on %s: %w", req.NamespacedName, pErr)
				}
				return ctrl.Result{}, nil
			}
			if IsHTTPStatus(err, http.StatusForbidden) {
				key := agentCfg.User + ":" + taskID
				if _, loaded := r.labelForbiddenLogged.LoadOrStore(key, struct{}{}); !loaded {
					logger.Info("tracker denied label update (403); continuing with comment", "job", req.NamespacedName, "taskId", taskID, "user", agentCfg.User)
				}
			} else {
				return ctrl.Result{}, fmt.Errorf("set label for %s task %s: %w", req.NamespacedName, taskID, err)
			}
		}
	}

	// 2. Post comment.
	comment := formatStatusComment(&job, state)
	if err := r.Tracker.AddComment(callCtx, agentCfg.Token(), taskID, comment); err != nil {
		if IsHTTPStatus(err, http.StatusNotFound) {
			logger.Info("tracker task no longer exists; recording state and stopping write-back", "job", req.NamespacedName, "taskId", taskID, "state", state)
			if pErr := patchJobAnnotation(ctx, r.Client, req.NamespacedName, kubeadpv1alpha1.AnnotationTrackerReported, state); pErr != nil {
				return ctrl.Result{}, fmt.Errorf("record reported state on %s: %w", req.NamespacedName, pErr)
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("report comment for %s task %s: %w", req.NamespacedName, taskID, err)
	}

	// 3. Merge-patch only the reported-state annotation.
	if err := patchJobAnnotation(ctx, r.Client, req.NamespacedName, kubeadpv1alpha1.AnnotationTrackerReported, state); err != nil {
		return ctrl.Result{}, fmt.Errorf("record reported state on %s: %w", req.NamespacedName, err)
	}

	return ctrl.Result{}, nil
}

func reportableState(job *kubeadpv1alpha1.Job) string {
	switch job.Status.Phase {
	case kubeadpv1alpha1.JobPhaseCompleted:
		return "Completed"
	case kubeadpv1alpha1.JobPhaseFailed:
		if hasStalledCondition(job, true) {
			return "Stalled"
		}
		return "Failed"
	case kubeadpv1alpha1.JobPhaseRunning:
		if hasStalledCondition(job, false) {
			return "Stalled"
		}
		return "Running"
	default:
		return ""
	}
}

func hasStalledCondition(job *kubeadpv1alpha1.Job, checkReason bool) bool {
	for _, c := range job.Status.Conditions {
		if c.Type == kubeadpv1alpha1.ConditionTypeJobStalled && c.Status == metav1.ConditionTrue {
			return true
		}
		if checkReason && c.Reason == kubeadpv1alpha1.ReasonJobStalled {
			return true
		}
	}
	return false
}

func formatStatusComment(job *kubeadpv1alpha1.Job, state string) string {
	header := fmt.Sprintf("Job %s/%s: %s", job.Namespace, job.Name, state)
	if state == "Running" {
		return header
	}
	report := ""
	if job.Status.Worker != nil && strings.TrimSpace(job.Status.Worker.Result) != "" {
		report = strings.TrimSpace(job.Status.Worker.Result)
	} else {
		for i := len(job.Status.Conditions) - 1; i >= 0; i-- {
			if msg := strings.TrimSpace(job.Status.Conditions[i].Message); msg != "" {
				report = msg
				break
			}
		}
	}
	if report == "" {
		return header
	}
	report = truncateUTF8Bytes(report, MaxReportBytes)
	return header + "\n\n" + report
}
