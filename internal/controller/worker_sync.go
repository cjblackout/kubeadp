// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// workerTokenRefusedReason is the reason of WorkerReachable when the agent runs
// with another token than its Secret holds, for example after the Secret was
// deleted and created again.
const workerTokenRefusedReason = "WorkerTokenRefused"

// syncAgentWorker reads info, capabilities, models, quota, projects, auth status,
// and auth status from the worker via the internal/kubeadp client and mirrors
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
	secCtx, cancelSec := context.WithTimeout(ctx, workerCallTimeout)
	err := r.Get(secCtx, secretKey, secret)
	cancelSec()
	if err != nil {
		if apierrors.IsNotFound(err) {
			logging.Log(logger, logging.LevelInfo, "read the worker token secret", err, logging.Object("Agent", agent.Namespace, agent.Name),
				logging.Str("secret", secretKey.Name), logging.Action("retry"), logging.NextRetry(5*time.Second))
			return 5 * time.Second, nil
		}
		return 0, fmt.Errorf("reading worker token secret %s: %w", secretKey.Name, err)
	}
	token := strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))

	wclient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		logging.Fail(logger, logging.LevelError, "agent-worker-client:"+agent.Namespace+"/"+agent.Name, "build the worker client", err,
			logging.Object("Agent", agent.Namespace, agent.Name), logging.Str("url", agent.Status.URL), logging.Action("retry"), logging.NextRetry(30*time.Second),
			logging.Hint("check the worker URL the agent reports in status"))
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
		dec := decideAgentState(AgentStateInput{
			Now:              nowTime,
			Suspended:        agent.Spec.Suspend,
			Deleting:         !agent.DeletionTimestamp.IsZero(),
			DeploymentReady:  agent.Status.Ready,
			WorkerReachable:  false,
			LastSyncTime:     lastSync,
			UnreachableSince: unreachableSince,
		})
		logging.Fail(logger, logging.LevelWarn, "agent-worker-unreachable:"+agent.Namespace+"/"+agent.Name, "read the worker info", err,
			logging.Object("Agent", agent.Namespace, agent.Name), logging.Target(agent.Status.URL, 0), logging.Action("retry"), logging.NextRetry(dec.RequeueAfter))
		reason, message := "WorkerUnreachable", err.Error()
		if kubeadp.IsUnauthorized(err) {
			reason = workerTokenRefusedReason
			message = "The agent refuses the token of its Secret; it restarts with the current one"
		}
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeWorkerReachable,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: message,
		})
		if dec.SyncStale {
			meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeWorkerSyncStale,
				Status:  metav1.ConditionTrue,
				Reason:  kubeadpv1alpha1.ReasonWorkerSyncStale,
				Message: "Status is stale while the agent is unreachable",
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
		Message: "The agent responded to /api/v1/info",
	})
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeWorkerSyncStale,
		Status:  metav1.ConditionFalse,
		Reason:  kubeadpv1alpha1.ReasonWorkerSyncFresh,
		Message: "Status is fresh",
	})

	// Clean up worker jobs whose Job objects were deleted while this Agent was unreachable.
	drainPendingJobCleanups(ctx, r.Client, r.Recorder, agent, wclient)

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
		agent.Status.Worker.Instructions = instructionsStatusFromInfo(info.Instructions)

		// Report the global-instructions state on the Agent as a condition.
		syncInstructionsCondition(r, agent, info.Instructions)
		syncSandboxCondition(r, agent, info.Sandbox)
		syncEngineSetupCondition(r, agent, info.EngineSetup)

		// Report the measured volume use on the Agent as a condition and mirror
		// it into status.worker.storage.
		r.syncStorageCondition(ctx, agent, info.Storage)

		// Mirror the worker's Hindsight memory save status and report it as a
		// condition (MemoryReady).
		agent.Status.HindsightMemory = hindsightMemoryStatus(info.HindsightMemory)
		syncMemoryCondition(r, agent, info.HindsightMemory)
	}

	// Report mounts and environment variables that a job sandbox cannot see.
	r.syncMountVisibilityCondition(ctx, agent)

	// 2. Capabilities, cached per Agent revision. The revision is the worker
	// boot id plus the hash of the server Deployment's Pod template; while
	// neither part changes the cached matrix and features are reused and the
	// capabilities endpoint is not refetched. A failed fetch leaves the
	// revision unset, so the next sync retries.
	syncCtx, cancelSync := context.WithTimeout(ctx, workerCallTimeout)
	defer cancelSync()
	revision := workerCapabilitiesRevision(agent.Status.Worker.BootID, r.agentPodTemplate(ctx, agent))
	if shouldFetchCapabilities(agent.Status.Worker.CapabilitiesRevision, revision) {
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
			agent.Status.Worker.CapabilitiesRevision = revision
		}
	}

	if slices.Contains(agent.Status.Worker.Features, "a2a.mesh") || (info != nil && slices.Contains(info.Features, "a2a.mesh")) {
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    "A2AReady",
			Status:  metav1.ConditionTrue,
			Reason:  "MeshReady",
			Message: "The agent advertises a2a.mesh",
		})
	} else {
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    "A2AReady",
			Status:  metav1.ConditionFalse,
			Reason:  "DaemonTooOld",
			Message: "The agent does not advertise a2a.mesh; upgrade the agent image",
		})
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
	var quotaProvider *kubeadpv1alpha1.QuotaProvider
	if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
		quotaProvider = agent.Spec.Quota.Provider
	} else if agent.Spec.TemplateRef != nil {
		if cfg, cfgErr := ResolveAgentConfigFromTemplate(ctx, r.Client, agent); cfgErr == nil && cfg.quota != nil {
			quotaProvider = cfg.quota.Provider
		}
	}
	if q, err := wclient.Quota(syncCtx, false); err == nil && q != nil {
		// Mirror the worker's quota view into agent.status.worker.quota. Older
		// workers report plain buckets; current workers report normalised
		// provider snapshots (their buckets field is always empty), so derive
		// the entries from the snapshot windows when there are no buckets.
		// Each entry carries the window's reset time and whether it is stale
		// (reset time already passed), so consumers never present a finished
		// period as current.
		if len(q.Buckets) > 0 {
			buckets := make([]kubeadpv1alpha1.WorkerQuotaStatus, 0, len(q.Buckets))
			for _, b := range q.Buckets {
				buckets = append(buckets, kubeadpv1alpha1.WorkerQuotaStatus{
					Group:            b.Name,
					RemainingPercent: int32(b.Percent),
				})
			}
			agent.Status.Worker.Quota = buckets
		} else if len(q.Snapshots) > 0 {
			agent.Status.Worker.Quota = workerQuotaFromSnapshots(q.Snapshots, quotaProvider, nowTime)
		} else {
			agent.Status.Worker.Quota = nil
		}

		// Mirror the provider quota snapshot (buckets plus windows/decision) into
		// agent.status.quota when the Agent (or its template) has a provider quota configured.
		// The dashboard and REST API read this cached copy; nothing ever refreshes it.
		// The blocked fact and message are derived here from the Agent's own
		// snapshot, so they stay current as time passes (pace grows daily,
		// windows reset) without any extra provider request.
		if quotaProvider != nil {
			prev := agent.Status.Quota
			agent.Status.Quota = mirrorQuotaStatus(q, quotaProvider, agentEngineString(agent), agent.Name, nowTime)
			accountKey := quotaProvider.AccountKey
			if accountKey == "" {
				accountKey = "default"
			}
			engine := agentEngineString(agent)
			snap := selectQuotaSnapshot(q.Snapshots, engine, accountKey)
			// Carry the decision counters maintained by the Job controller over
			// the mirror update so they are not reset on every sync.
			if agent.Status.Quota != nil && prev != nil {
				agent.Status.Quota.DenyCount = prev.DenyCount
				agent.Status.Quota.HoldCount = prev.HoldCount
				agent.Status.Quota.AuditWouldDenyCount = prev.AuditWouldDenyCount
				agent.Status.Quota.OverrideCount = prev.OverrideCount
				// Carry the failed-read record over too, unless this reading is
				// fresh: a fresh reading clears it.
				if snap == nil || snapshotFetchedStale(snap, quotaStaleAfter(quotaProvider), nowTime) ||
					anyWindowResetPassed(snap, nowTime) {
					agent.Status.Quota.LastReadError = prev.LastReadError
					agent.Status.Quota.LastFailedReadAt = prev.LastFailedReadAt
				}
			}
			setQuotaOKCondition(agent, snap, engine, quotaStaleAfter(quotaProvider), nowTime)
		}
	} else if quotaProvider != nil && err != nil {
		// The provider quota cannot be read: record the error and when it
		// happened so the console and held Jobs can show it.
		if agent.Status.Quota == nil {
			agent.Status.Quota = &kubeadpv1alpha1.QuotaStatus{}
		}
		agent.Status.Quota.LastReadError = err.Error()
		agent.Status.Quota.LastFailedReadAt = &metav1.Time{Time: nowTime}
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeQuotaOK,
			Status:  metav1.ConditionFalse,
			Reason:  "ProviderQuotaUnreadable",
			Message: quotaUnreadableReason(agent.Name, err, nil),
		})
	} else if quotaProvider == nil {
		meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaOK)
	}

	// 5. Projects
	if projs, err := wclient.Projects(syncCtx); err == nil && projs != nil {
		var list []kubeadpv1alpha1.WorkerProjectStatus
		var repoNotes []string
		for _, p := range projs {
			list = append(list, kubeadpv1alpha1.WorkerProjectStatus{
				Name:   p.Name,
				Branch: p.Branch,
				Head:   p.Head,
				Jobs:   int32(p.JobsCount),
			})
			if p.Note != "" {
				repoNotes = append(repoNotes, fmt.Sprintf("%s: %s", p.Name, p.Note))
			}
		}
		agent.Status.Worker.Projects = list
		r.syncRepositoriesCondition(agent, repoNotes)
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
	if info != nil {
		applyModelsProbeStatus(agent.Status.Worker, info.Auth)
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

// syncRepositoriesCondition mirrors the checked-out state of the Agent's
// repositories onto an Agent condition. A repository whose checkout could not
// be made yet is reported as False (reason RepositoryUnavailable) with a
// "<project>/<repository>: <reason>" message; once every repository is
// checked out the condition is removed. It never changes Ready.
func (r *AgentReconciler) syncRepositoriesCondition(agent *kubeadpv1alpha1.Agent, notes []string) {
	if len(notes) == 0 {
		meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionRepositoriesReady)
		return
	}
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    AgentConditionRepositoriesReady,
		Status:  metav1.ConditionFalse,
		Reason:  ReasonRepositoryUnavailable,
		Message: strings.Join(notes, "; "),
	})
}

// agentPodTemplate returns the server Deployment's Pod template spec for the
// Agent. It is read from the cache (the Deployment is reconciled before the
// worker sync) and an empty template when it cannot be read yet.
func (r *AgentReconciler) agentPodTemplate(ctx context.Context, agent *kubeadpv1alpha1.Agent) corev1.PodTemplateSpec {
	deployment := &appsv1.Deployment{}
	if err := r.Get(ctx, types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace}, deployment); err != nil {
		return corev1.PodTemplateSpec{}
	}
	return deployment.Spec.Template
}

// workerCapabilitiesRevision combines the worker boot id and the hash of the
// server Deployment's Pod template into the revision the capabilities matrix
// and features were fetched for.
func workerCapabilitiesRevision(bootID string, template corev1.PodTemplateSpec) string {
	raw, err := json.Marshal(template)
	if err != nil {
		raw = []byte{}
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%s|%x", bootID, sum)
}

// shouldFetchCapabilities reports whether the capabilities endpoint must be
// fetched: there is no cached revision yet or the cached revision differs
// from the current one.
func shouldFetchCapabilities(cachedRevision, currentRevision string) bool {
	return cachedRevision == "" || cachedRevision != currentRevision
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

// pvcRequestedBytes resolves the size requested on the Agent's persistent
// volume claim for one volume (sessions or workspace), mirroring exactly how
// the controller builds the claim (agent.Spec.Persistence size or the default).
func pvcRequestedBytes(agent *kubeadpv1alpha1.Agent, volume string) int64 {
	size := ""
	if agent.Spec.Persistence != nil {
		switch volume {
		case "sessions":
			if agent.Spec.Persistence.Sessions != nil {
				size = agent.Spec.Persistence.Sessions.Size
			}
		case "workspace":
			if agent.Spec.Persistence.Workspace != nil {
				size = agent.Spec.Persistence.Workspace.Size
			}
		}
	}
	if size == "" {
		switch volume {
		case "sessions":
			size = DefaultSessionPVCSize
		default:
			size = DefaultWorkspacePVCSize
		}
	}
	quantity, err := resource.ParseQuantity(size)
	if err != nil {
		return 0
	}
	return quantity.Value()
}

// storageVolumeFromInfo reads one volume's measured use ({"used_bytes": N})
// from the worker's info storage snapshot.
func storageVolumeFromInfo(storage map[string]any, volume string) *kubeadpv1alpha1.WorkerVolumeStorage {
	volumes, ok := storage["volumes"].(map[string]any)
	if !ok {
		return nil
	}
	vol, ok := volumes[volume].(map[string]any)
	if !ok {
		return nil
	}
	used, ok := numericValue(vol["used_bytes"])
	if !ok {
		return nil
	}
	return &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: used}
}

// storageMapFromInfo reads the byte count of every engine from
// the worker's info storage snapshot.
func storageMapFromInfo(storage map[string]any, key string) map[string]int64 {
	raw, ok := storage[key].(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]int64, len(raw))
	for name, val := range raw {
		if n, ok := numericValue(val); ok {
			out[name] = n
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func gibibytes(n int64) string {
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}

// claimSizeBytes returns the real size of a PVC: status.capacity[storage] when
// positive, otherwise spec.resources.requests[storage].
func claimSizeBytes(pvc *corev1.PersistentVolumeClaim) int64 {
	if pvc == nil {
		return 0
	}
	if qty, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok && qty.Value() > 0 {
		return qty.Value()
	}
	if qty, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok && qty.Value() > 0 {
		return qty.Value()
	}
	return 0
}

// pvcActualBytes resolves the real size of the Agent's persistent volume claim
// for one volume (sessions or workspace): status.capacity[storage] if set,
// otherwise spec.resources.requests[storage]. When the claim does not exist yet
// or no client is configured, it falls back to pvcRequestedBytes. It returns
// ok=false when reading the claim fails with any error other than NotFound so
// the caller keeps the last known size and condition unchanged.
func (r *AgentReconciler) pvcActualBytes(ctx context.Context, agent *kubeadpv1alpha1.Agent, volume string) (int64, bool) {
	if r.Client != nil {
		var pvcName string
		switch volume {
		case "sessions":
			pvcName = ServerSessionPVCName(agent.Name)
		case "workspace":
			pvcName = ServerWorkspacePVCName(agent.Name)
		}
		if pvcName != "" {
			var pvc corev1.PersistentVolumeClaim
			if err := r.Get(ctx, types.NamespacedName{Namespace: agent.Namespace, Name: pvcName}, &pvc); err == nil {
				if size := claimSizeBytes(&pvc); size > 0 {
					return size, true
				}
			} else if !apierrors.IsNotFound(err) {
				return 0, false
			}
		}
	}
	return pvcRequestedBytes(agent, volume), true
}

// syncStorageCondition mirrors the worker's measured volume use into
// agent.status.worker.storage and reflects it as the StorageBounded
// condition. Usage is compared against the real claim size (status.capacity,
// else spec.resources.requests), not against the Agent spec. When reading a
// claim fails with a transient error, the last known size and StorageBounded
// condition are kept unchanged. When the worker does not report storage usage
// yet (an older daemon), the condition is set to Unknown without a warning.
func (r *AgentReconciler) syncStorageCondition(ctx context.Context, agent *kubeadpv1alpha1.Agent, storage map[string]any) {
	// An older worker that does not report storage: mark Unknown, no warning.
	if len(storage) == 0 {
		if agent.Status.Worker == nil {
			agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{}
		}
		agent.Status.Worker.Storage = nil
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeStorageBounded,
			Status:  metav1.ConditionUnknown,
			Reason:  "NotReported",
			Message: "The agent does not report volume storage usage",
		})
		return
	}

	if agent.Status.Worker == nil {
		agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{}
	}

	prevStorage := agent.Status.Worker.Storage
	current := &kubeadpv1alpha1.WorkerStorageStatus{
		Sessions:  storageVolumeFromInfo(storage, "sessions"),
		Workspace: storageVolumeFromInfo(storage, "workspace"),
		Engines:   storageMapFromInfo(storage, "engines"),
	}
	if total, ok := numericValue(storage["total_bytes"]); ok {
		current.TotalBytes = total
	}
	if measuredAt := stringValue(storage["measured_at"]); measuredAt != "" {
		if t, err := time.Parse(time.RFC3339, measuredAt); err == nil {
			current.MeasuredAt = &metav1.Time{Time: t}
		}
	}
	readFailed := false
	if current.Sessions != nil {
		if actual, ok := r.pvcActualBytes(ctx, agent, "sessions"); ok {
			current.Sessions.RequestedBytes = actual
		} else {
			readFailed = true
			if prevStorage != nil && prevStorage.Sessions != nil {
				current.Sessions.RequestedBytes = prevStorage.Sessions.RequestedBytes
			}
		}
	}
	if current.Workspace != nil {
		if actual, ok := r.pvcActualBytes(ctx, agent, "workspace"); ok {
			current.Workspace.RequestedBytes = actual
		} else {
			readFailed = true
			if prevStorage != nil && prevStorage.Workspace != nil {
				current.Workspace.RequestedBytes = prevStorage.Workspace.RequestedBytes
			}
		}
	}

	agent.Status.Worker.Storage = current
	if readFailed {
		// Keep the existing StorageBounded condition unchanged when a claim
		// read failed so a transient error never reports the volume as bounded.
		return
	}

	exceeded := false
	var message string
	if vol := current.Sessions; vol != nil && vol.RequestedBytes > 0 && vol.UsedBytes > vol.RequestedBytes {
		exceeded = true
		message = fmt.Sprintf("The sessions volume uses %s, more than the claim size %s", gibibytes(vol.UsedBytes), gibibytes(vol.RequestedBytes))
	} else if vol := current.Workspace; vol != nil && vol.RequestedBytes > 0 && vol.UsedBytes > vol.RequestedBytes {
		exceeded = true
		message = fmt.Sprintf("The workspace volume uses %s, more than the claim size %s", gibibytes(vol.UsedBytes), gibibytes(vol.RequestedBytes))
	} else {
		message = "Both volumes are within their claim size"
	}

	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeStorageBounded}
	if exceeded {
		cond.Status = metav1.ConditionFalse
		cond.Reason = kubeadpv1alpha1.ReasonStorageExceeded
		cond.Message = message
	} else {
		cond.Status = metav1.ConditionTrue
		cond.Reason = kubeadpv1alpha1.ReasonStorageBounded
		cond.Message = message
	}

	prev := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeStorageBounded)
	newlyExceeded := cond.Status == metav1.ConditionFalse && !(prev != nil && prev.Status == metav1.ConditionFalse && prev.Reason == kubeadpv1alpha1.ReasonStorageExceeded)
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
	if newlyExceeded && r.Recorder != nil {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, kubeadpv1alpha1.ReasonStorageExceeded, "WorkerSync",
			"Storage exceeds the requested volume size: %s", message)
	}
}

// instructionsStatusFromInfo mirrors the worker's global-instructions state
// (from its /api/v1/info "instructions" section) into the Agent status. File
// contents are never mirrored, only state, path, reason and size.
func instructionsStatusFromInfo(info map[string]any) *kubeadpv1alpha1.WorkerInstructionsStatus {
	if len(info) == 0 {
		return nil
	}
	st := &kubeadpv1alpha1.WorkerInstructionsStatus{
		State:  stringValue(info["state"]),
		Path:   stringValue(info["path"]),
		Reason: stringValue(info["reason"]),
	}
	if n, ok := numericValue(info["size_bytes"]); ok {
		st.SizeBytes = n
	}
	if n, ok := numericValue(info["limit_bytes"]); ok {
		st.LimitBytes = n
	}
	if st.State == "" && st.Path == "" && st.Reason == "" && st.SizeBytes == 0 && st.LimitBytes == 0 {
		return nil
	}
	return st
}

// hindsightMemoryStatus converts the worker's `hindsight_memory` info section
// into an Agent/Job/Session memory status.
func hindsightMemoryStatus(info map[string]any) *kubeadpv1alpha1.HindsightMemoryStatus {
	if len(info) == 0 {
		return nil
	}
	if stringValue(info["state"]) == "skipped" {
		return nil
	}
	st := &kubeadpv1alpha1.HindsightMemoryStatus{
		Bank:               stringValue(info["bank"]),
		LastSuccessfulSave: stringValue(info["last_success_at"]),
		LastError:          stringValue(info["last_error"]),
	}
	if n, ok := numericValue(info["waiting"]); ok {
		st.WaitingItems = int(n)
	}
	if st.Bank == "" && st.LastSuccessfulSave == "" && st.WaitingItems == 0 && st.LastError == "" {
		return nil
	}
	return st
}

// syncMemoryCondition reflects the worker's Hindsight memory save status as the
// MemoryReady condition: True when saves are succeeding; False with reason
// SavesFailing when a save error has persisted for more than 10 minutes.
func syncMemoryCondition(r *AgentReconciler, agent *kubeadpv1alpha1.Agent, info map[string]any) {
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeMemoryReady}
	if len(info) == 0 {
		cond.Status = metav1.ConditionTrue
		cond.Reason = kubeadpv1alpha1.ReasonMemoryReady
		cond.Message = "No Hindsight memory activity to report"
		meta.SetStatusCondition(&agent.Status.Conditions, cond)
		return
	}
	lastErr := stringValue(info["last_error"])
	lastSave := stringValue(info["last_success_at"])
	if lastErr != "" && !recentMemorySave(lastSave, 10*time.Minute) {
		cond.Status = metav1.ConditionFalse
		cond.Reason = kubeadpv1alpha1.ReasonMemorySavesFailing
		cond.Message = fmt.Sprintf("Hindsight memory saves failing for more than 10 minutes: %s", lastErr)
		meta.SetStatusCondition(&agent.Status.Conditions, cond)
		return
	}
	cond.Status = metav1.ConditionTrue
	cond.Reason = kubeadpv1alpha1.ReasonMemoryReady
	if lastSave != "" {
		cond.Message = fmt.Sprintf("Hindsight memory last saved at %s", lastSave)
	} else {
		cond.Message = "Hindsight memory saves are succeeding"
	}
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
}

// recentMemorySave reports whether the RFC3339 save timestamp is within the
// given window of now (or the worker has not reported a save time yet, which is
// treated as not recent).
func recentMemorySave(rfc3339 string, within time.Duration) bool {
	if rfc3339 == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		return false
	}
	return time.Since(t) < within
}

// syncInstructionsCondition reflects the worker's global-instructions state as
// the InstructionsLoaded condition: True when the worker loaded the file; False
// with reason NotConfigured (informational, no event) when nothing is
// configured; False with reason Missing plus a Warning event when instructions
// were configured but are missing or unreadable.
func syncInstructionsCondition(r *AgentReconciler, agent *kubeadpv1alpha1.Agent, info map[string]any) {
	state := stringValue(info["state"])
	path := stringValue(info["path"])
	reason := stringValue(info["reason"])

	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeInstructionsLoaded}
	switch state {
	case "loaded":
		size := int64(0)
		if n, ok := numericValue(info["size_bytes"]); ok {
			size = n
		}
		limit := int64(0)
		if n, ok := numericValue(info["limit_bytes"]); ok {
			limit = n
		}
		cond.Status = metav1.ConditionTrue
		if limit > 0 && size > limit {
			cond.Reason = kubeadpv1alpha1.ReasonInstructionsExceedLimit
			cond.Message = fmt.Sprintf("The agent loaded global instructions from %s (%d bytes, exceeds engine limit of %d bytes)", path, size, limit)
		} else {
			cond.Reason = kubeadpv1alpha1.ReasonInstructionsLoaded
			cond.Message = fmt.Sprintf("The agent loaded global instructions from %s (%d bytes)", path, size)
		}
	case "", "not_configured":
		cond.Status = metav1.ConditionFalse
		cond.Reason = kubeadpv1alpha1.ReasonInstructionsNotConfigured
		cond.Message = "No global instructions are configured for this worker; jobs run without a global instructions block"
		meta.SetStatusCondition(&agent.Status.Conditions, cond)
		return
	default: // "missing" or "unreadable"
		cond.Status = metav1.ConditionFalse
		cond.Reason = kubeadpv1alpha1.ReasonInstructionsMissing
		source := ""
		if agent.Spec.Instructions != nil && agent.Spec.Instructions.Global != nil {
			g := agent.Spec.Instructions.Global
			source = fmt.Sprintf(" (ConfigMap %q key %q)", g.Name, g.Key)
		}
		if reason != "" {
			cond.Message = fmt.Sprintf("Global instructions are configured but %s at %s%s (%s)", state, path, source, reason)
		} else {
			cond.Message = fmt.Sprintf("Global instructions are configured but %s at %s%s", state, path, source)
		}
	}

	prev := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeInstructionsLoaded)
	newlyMissing := !(prev != nil && prev.Status == metav1.ConditionFalse && prev.Reason == kubeadpv1alpha1.ReasonInstructionsMissing)
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
	if cond.Status == metav1.ConditionFalse && cond.Reason == kubeadpv1alpha1.ReasonInstructionsMissing && newlyMissing {
		if r.Recorder != nil {
			r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "InstructionsMissing", "WorkerSync",
				"Global instructions %s: %s", state, cond.Message)
		}
	}
}

// syncMountVisibilityCondition inspects the resolved Agent configuration for
// mounts and environment variables a job sandbox cannot see, and reports the
// result as the MountsVisible condition.
func (r *AgentReconciler) syncMountVisibilityCondition(ctx context.Context, agent *kubeadpv1alpha1.Agent) {
	logger := log.FromContext(ctx)
	cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent)
	if err != nil {
		logReconcileFailure(logger, err, "resolve the agent config for the mount visibility check", agent, logging.Action("retry"))
		return
	}
	findings := detectMountVisibility(cfg)

	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeMountsVisible}
	if len(findings) == 0 {
		cond.Status = metav1.ConditionTrue
		cond.Reason = kubeadpv1alpha1.ReasonMountsVisible
		cond.Message = "All mounted files and environment variables are visible to jobs"
		meta.SetStatusCondition(&agent.Status.Conditions, cond)
		return
	}
	cond.Status = metav1.ConditionFalse
	cond.Reason = kubeadpv1alpha1.ReasonMountsVisibleInvisible
	cond.Message = "Some mounted files or environment variables are invisible to jobs: " + strings.Join(findings, "; ")

	prev := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeMountsVisible)
	newlyInvisible := !(prev != nil && prev.Status == metav1.ConditionFalse && prev.Reason == kubeadpv1alpha1.ReasonMountsVisibleInvisible)
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
	if newlyInvisible {
		if r.Recorder != nil {
			r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "MountsInvisible", "WorkerSync",
				"%d mount(s) or env var(s) are invisible to job sandboxes", len(findings))
		}
	}
}

// applyModelsProbeStatus mirrors the worker's `/api/v1/info` `auth.models_probe`
// snapshot (signed-out flag, last error, next try timestamp) into
// `worker.Auth` so operators and the dashboard can inspect backoff state.
func applyModelsProbeStatus(worker *kubeadpv1alpha1.WorkerStatus, infoAuth map[string]any) {
	if worker == nil || len(infoAuth) == 0 {
		return
	}
	rawProbe, ok := infoAuth["models_probe"].(map[string]any)
	if !ok || rawProbe == nil {
		return
	}
	if worker.Auth == nil {
		worker.Auth = &kubeadpv1alpha1.WorkerAuthStatus{}
	}
	if signedOut, ok := rawProbe["signed_out"].(bool); ok {
		worker.Auth.SignedOut = signedOut
	}
	worker.Auth.LastError = stringValue(rawProbe["last_error"])
	if nextTry, ok := numericValue(rawProbe["next_try_unix"]); ok {
		worker.Auth.NextTryUnix = nextTry
	}
}

// stringValue returns the string value of a JSON map entry without a bool ok.
func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// numericValue returns the int64 value of a JSON map entry that may be a
// float64 (JSON numbers) or an int.
func numericValue(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	}
	return 0, false
}

// syncSandboxCondition reports whether the sandbox can start in the Pod of the
// Agent. A worker that does not report it leaves no condition.
func syncSandboxCondition(r *AgentReconciler, agent *kubeadpv1alpha1.Agent, sandbox map[string]any) {
	probeError, reported := sandbox["error"]
	if !reported {
		meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeSandboxReady)
		return
	}
	cond := metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeSandboxReady,
		Status:  metav1.ConditionTrue,
		Reason:  kubeadpv1alpha1.ReasonSandboxProbePassed,
		Message: "Jobs and sessions run in a sandbox",
	}
	if probeError != nil {
		cond.Status = metav1.ConditionFalse
		cond.Reason = kubeadpv1alpha1.ReasonSandboxProbeFailed
		cond.Message = fmt.Sprintf("The sandbox cannot start on this node, so jobs wait: %v. "+
			"On gVisor, set podSpec.securityContext.seccompProfile to Unconfined", probeError)
	}
	wasFailing := meta.IsStatusConditionFalse(agent.Status.Conditions, cond.Type)
	meta.SetStatusCondition(&agent.Status.Conditions, sanitizeCondition(cond))
	if cond.Status == metav1.ConditionFalse && !wasFailing && r.Recorder != nil {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "SandboxNotReady", "SandboxProbe", "%s", cond.Message)
	}
}

// syncEngineSetupCondition writes EngineSetupRequired from the optional
// engine_setup field reported by GET /api/v1/info. Older agent programs that
// omit the field leave no condition.
func syncEngineSetupCondition(r *AgentReconciler, agent *kubeadpv1alpha1.Agent, setup *kubeadp.EngineSetupInfo) {
	if setup == nil || setup.State == "" {
		meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired)
		return
	}
	var cond metav1.Condition
	switch setup.State {
	case "ready":
		cond = metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeEngineSetupRequired,
			Status:  metav1.ConditionFalse,
			Reason:  kubeadpv1alpha1.ReasonEngineSetupReady,
			Message: defaultString(setup.Reason, "Engine setup is complete"),
		}
	case "required":
		cond = metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeEngineSetupRequired,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonEngineSetupRequired,
			Message: defaultString(setup.Reason, "Engine setup is required before sessions or jobs can start"),
		}
	case "blocked":
		cond = metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeEngineSetupRequired,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonEngineSetupBlocked,
			Message: defaultString(setup.Reason, "Engine startup is blocked on an interactive screen"),
		}
	default:
		cond = metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeEngineSetupRequired,
			Status:  metav1.ConditionUnknown,
			Reason:  kubeadpv1alpha1.ReasonEngineSetupRequired,
			Message: fmt.Sprintf("Unknown engine setup state %q: %s", setup.State, setup.Reason),
		}
	}
	wasRequired := meta.IsStatusConditionTrue(agent.Status.Conditions, cond.Type)
	meta.SetStatusCondition(&agent.Status.Conditions, sanitizeCondition(cond))
	if cond.Status == metav1.ConditionTrue && !wasRequired && r != nil && r.Recorder != nil {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, cond.Reason, "EngineSetup", "%s", cond.Message)
	}
}

// setQuotaOKCondition reports the provider quota of the Agent: OK only when a
// current reading exists and no window blocks a start.
func setQuotaOKCondition(agent *kubeadpv1alpha1.Agent, snap *kubeadp.QuotaSnapshot, engine string, staleAfter time.Duration, now time.Time) {
	cond := metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeQuotaOK,
		Status:  metav1.ConditionFalse,
		Reason:  "ProviderQuotaUnreadable",
		Message: quotaUnreadableReason(agent.Name, nil, snap),
	}
	switch {
	case snap == nil:
	case len(snap.Windows) == 0:
		cond.Reason = "NoProviderQuota"
		cond.Message = fmt.Sprintf("Agent %s has no provider quota on engine %s: the engine has no quota source", agent.Name, engine)
	case snapshotFetchedStale(snap, staleAfter, now) || anyWindowResetPassed(snap, now):
	case agent.Status.Quota != nil && agent.Status.Quota.Blocked:
		cond.Reason = "ProviderQuotaExceeded"
		cond.Message = agent.Status.Quota.BlockedMessage
	default:
		cond.Status = metav1.ConditionTrue
		cond.Reason = "ProviderQuotaOK"
		cond.Message = "The provider quota is within its limits"
	}
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
}
