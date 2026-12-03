// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// syncAgentWorker reads info, capabilities, models, quota, projects, auth status,
// and remote-control status from the worker via the internal/kubeadp client and mirrors
// them into agent.Status.Worker.
// Sync interval is 30s (5s until first success).
func (r *AgentReconciler) syncAgentWorker(ctx context.Context, agent *kubeadpv1alpha1.Agent) (time.Duration, error) {
	logger := log.FromContext(ctx)

	if agent.Status.URL == "" {
		return 5 * time.Second, nil
	}

	// Read Secret token with bounded deadline
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: agent.Namespace}
	token := ""
	secCtx, cancelSec := context.WithTimeout(ctx, workerCallTimeout)
	if err := r.Get(secCtx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}
	cancelSec()

	wclient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		logger.Error(err, "invalid worker client URL", "url", agent.Status.URL)
		return 30 * time.Second, nil
	}

	// 1. Info with bounded deadline
	infoCtx, cancelInfo := context.WithTimeout(ctx, workerCallTimeout)
	info, err := wclient.Info(infoCtx)
	cancelInfo()
	nowTime := r.now()
	var observedBootID string
	var lastSync *time.Time
	var unreachableSince *time.Time
	if agent.Status.Worker != nil {
		observedBootID = agent.Status.Worker.BootID
		if agent.Status.Worker.LastSyncTime != nil {
			t := agent.Status.Worker.LastSyncTime.Time
			lastSync = &t
		}
	}
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil && cond.Status == metav1.ConditionFalse {
		t := cond.LastTransitionTime.Time
		unreachableSince = &t
	}

	if err != nil {
		// Worker is unreachable
		logger.V(1).Info("worker unreachable during sync", "agent", agent.Name, "error", err)
		dec := decideAgentState(AgentStateInput{
			Now:              nowTime,
			Suspended:        agent.Spec.Suspend,
			Deleting:         !agent.DeletionTimestamp.IsZero(),
			DeploymentReady:  agent.Status.Ready,
			WorkerReachable:  false,
			LastSyncTime:     lastSync,
			UnreachableSince: unreachableSince,
		})
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeWorkerReachable,
			Status:  metav1.ConditionFalse,
			Reason:  "WorkerUnreachable",
			Message: err.Error(),
		})
		if dec.SyncStale {
			meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeWorkerSyncStale,
				Status:  metav1.ConditionTrue,
				Reason:  kubeadpv1alpha1.ReasonWorkerSyncStale,
				Message: "Worker sync is stale while worker is unreachable",
			})
		}
		if agent.Status.Worker == nil {
			agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{}
		}
		agent.Status.Worker.Ready = false
		return dec.RequeueAfter, nil
	}

	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeWorkerReachable,
		Status:  metav1.ConditionTrue,
		Reason:  "WorkerReachable",
		Message: "Worker responded to /api/v1/info",
	})
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeWorkerSyncStale,
		Status:  metav1.ConditionFalse,
		Reason:  kubeadpv1alpha1.ReasonWorkerSyncFresh,
		Message: "Worker sync is fresh",
	})

	if agent.Status.Worker == nil {
		agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{}
	}

	now := metav1.NewTime(nowTime)
	agent.Status.Worker.LastSyncTime = &now
	agent.Status.Worker.Ready = true

	// Parse server info snapshot
	if info != nil {
		if info.BootID != "" {
			agent.Status.Worker.BootID = info.BootID
		}
		if srv, ok := info.Server["version"].(string); ok {
			agent.Status.Worker.Version = srv
		}
		if capMap, ok := info.Capacity["max_parallel"].(float64); ok {
			if agent.Status.Worker.Capacity == nil {
				agent.Status.Worker.Capacity = &kubeadpv1alpha1.WorkerCapacityStatus{}
			}
			agent.Status.Worker.Capacity.MaxParallel = int32(capMap)
		}
		if runMap, ok := info.Capacity["running"].(float64); ok {
			if agent.Status.Worker.Capacity == nil {
				agent.Status.Worker.Capacity = &kubeadpv1alpha1.WorkerCapacityStatus{}
			}
			agent.Status.Worker.Capacity.Running = int32(runMap)
		}
		if disk := workspaceDisk(info.Disk); disk != nil {
			agent.Status.Worker.Disk = disk
		}
	}

	// 2. Capabilities
	syncCtx, cancelSync := context.WithTimeout(ctx, workerCallTimeout)
	defer cancelSync()
	if caps, err := wclient.Capabilities(syncCtx); err == nil && caps != nil {
		var list []kubeadpv1alpha1.WorkerCapability
		for _, c := range caps.Capabilities {
			list = append(list, kubeadpv1alpha1.WorkerCapability{
				Engine:    c.Engine,
				Transport: c.Transport,
				Endpoints: c.Endpoints,
			})
		}
		agent.Status.Worker.Capabilities = list
		agent.Status.Worker.Features = caps.Features
	}

	// 3. Models (capped at 200)
	if mods, err := wclient.Models(syncCtx); err == nil && mods != nil {
		var modelNames []string
		for i, m := range mods {
			if i >= 200 {
				break
			}
			modelNames = append(modelNames, m.ID)
		}
		agent.Status.Worker.Models = modelNames
	}

	// 4. Quota
	if q, err := wclient.Quota(syncCtx, false); err == nil && q != nil {
		var buckets []kubeadpv1alpha1.WorkerQuotaStatus
		for _, b := range q.Buckets {
			buckets = append(buckets, kubeadpv1alpha1.WorkerQuotaStatus{
				Group:            b.Name,
				RemainingPercent: int32(b.Percent),
			})
		}
		agent.Status.Worker.Quota = buckets

		// Mirror the provider quota snapshot (buckets plus windows/decision) into
		// agent.status.quota when the Agent (or its template) has a provider quota configured.
		// The dashboard and REST API read this cached copy; nothing ever refreshes it.
		var quotaProvider *kubeadpv1alpha1.QuotaProvider
		if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
			quotaProvider = agent.Spec.Quota.Provider
		} else if agent.Spec.TemplateRef != nil {
			if cfg, cfgErr := ResolveAgentConfigFromTemplate(ctx, r.Client, agent); cfgErr == nil && cfg.quota != nil {
				quotaProvider = cfg.quota.Provider
			}
		}
		if quotaProvider != nil {
			agent.Status.Quota = mirrorQuotaStatus(q, quotaProvider, nowTime)
		}
	}

	// 5. Projects
	if projs, err := wclient.Projects(syncCtx); err == nil && projs != nil {
		var list []kubeadpv1alpha1.WorkerProjectStatus
		for _, p := range projs {
			list = append(list, kubeadpv1alpha1.WorkerProjectStatus{
				Name:   p.Name,
				Branch: p.Branch,
				Head:   p.Head,
				Jobs:   int32(p.JobsCount),
			})
		}
		agent.Status.Worker.Projects = list
	}

	// 6. Auth status
	if auth, err := wclient.AuthStatus(syncCtx); err == nil && auth != nil {
		if agent.Status.Worker.Auth == nil {
			agent.Status.Worker.Auth = &kubeadpv1alpha1.WorkerAuthStatus{}
		}
		if auth.Authenticated {
			agent.Status.Worker.Auth.State = "authenticated"
		} else {
			agent.Status.Worker.Auth.State = "unauthenticated"
		}
	}

	// 7. Remote control status
	if rc, err := wclient.RemoteControlStatus(syncCtx); err == nil && rc != nil {
		agent.Status.Worker.RemoteControl = &kubeadpv1alpha1.WorkerRemoteControlStatus{
			Enabled: rc.Enabled,
			State:   rc.Status,
		}
	}

	if info != nil && info.BootID != "" && observedBootID != "" && info.BootID != observedBootID {
		logger.Info("worker boot_id changed", "agent", agent.Name, "oldBootId", observedBootID, "newBootId", info.BootID)
		if r.Recorder != nil {
			r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "WorkerBootIDChanged", "WorkerSync",
				"Worker boot_id changed from %s to %s", observedBootID, info.BootID)
		}
	}

	return 30 * time.Second, nil
}

// workspaceDisk reads the workspace volume usage from the worker's info
// snapshot, which reports one entry per sampled path
// ({"workspace_root": {"total_bytes", "available_bytes", ...}, ...}).
func workspaceDisk(disk map[string]any) *kubeadpv1alpha1.WorkerDiskStatus {
	root, ok := disk["workspace_root"].(map[string]any)
	if !ok {
		return nil
	}
	total, totalOK := root["total_bytes"].(float64)
	free, freeOK := root["available_bytes"].(float64)
	if !totalOK || !freeOK {
		return nil
	}
	return &kubeadpv1alpha1.WorkerDiskStatus{TotalBytes: int64(total), FreeBytes: int64(free)}
}
