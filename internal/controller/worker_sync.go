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

const workerTokenRefusedReason = "WorkerTokenRefused"

type syncEvent struct{ typ, reason, action, msg string }

func emitIf(r *AgentReconciler, a *kubeadpv1alpha1.Agent, evs []syncEvent) {
	if r == nil || r.Recorder == nil {
		return
	}
	for _, e := range evs {
		r.Recorder.Eventf(a, nil, e.typ, e.reason, e.action, "%s", e.msg)
	}
}

// convertJSON converts between types sharing identical JSON tags.
func convertJSON[T any](in any) (T, error) {
	var out T
	raw, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

type agentWorkerRead struct {
	now           time.Time
	info          *kubeadp.ServerInfo
	infoErr       error
	caps          *kubeadp.CapabilitiesResponse
	capsRevision  string
	models        []kubeadp.ModelEntry
	quota         *kubeadp.QuotaResponse
	quotaErr      error
	quotaProvider *kubeadpv1alpha1.QuotaProvider
	projects      []kubeadp.ProjectEntry
	auth          *kubeadp.AuthStatusResponse
	mountFindings []string
	mountErr      error
	pvcActual     map[string]int64
	pvcReadErr    map[string]bool
}

// syncAgentWorker reads worker state, decides the next status purely, and emits events.
func (r *AgentReconciler) syncAgentWorker(ctx context.Context, agent *kubeadpv1alpha1.Agent) (time.Duration, error) {
	logger := log.FromContext(ctx)
	if agent.Status.URL == "" {
		return 5 * time.Second, nil
	}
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
	wclient, err := kubeadp.New(agent.Status.URL, strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey])))
	if err != nil {
		logging.Fail(logger, logging.LevelError, "agent-worker-client:"+agent.Namespace+"/"+agent.Name, "build the worker client", err,
			logging.Object("Agent", agent.Namespace, agent.Name), logging.Str("url", agent.Status.URL), logging.Action("retry"), logging.NextRetry(30*time.Second),
			logging.Hint("check the worker URL the agent reports in status"))
		return 30 * time.Second, nil
	}
	rd := r.readAgentWorker(ctx, agent, wclient)
	if rd.infoErr != nil {
		dec := decideAgentWorkerUnreachable(agent, rd)
		logging.Fail(logger, logging.LevelWarn, "agent-worker-unreachable:"+agent.Namespace+"/"+agent.Name, "read the worker info", rd.infoErr,
			logging.Object("Agent", agent.Namespace, agent.Name), logging.Target(agent.Status.URL, 0), logging.Action("retry"), logging.NextRetry(dec.RequeueAfter))
		return dec.RequeueAfter, nil
	}
	drainPendingJobCleanups(ctx, r.Client, r.Recorder, agent, wclient)
	if rd.mountErr != nil {
		logReconcileFailure(logger, rd.mountErr, "resolve the agent config for the mount visibility check", agent, logging.Action("retry"))
	}
	evs := decideAgentWorker(agent, rd)
	for _, e := range evs {
		if e.reason == "WorkerBootIDChanged" {
			logger.Info("worker boot_id changed", "agent", agent.Name, "message", e.msg)
		}
	}
	emitIf(r, agent, evs)
	return 30 * time.Second, nil
}

func (r *AgentReconciler) readAgentWorker(ctx context.Context, agent *kubeadpv1alpha1.Agent, wclient *kubeadp.Client) agentWorkerRead {
	rd := agentWorkerRead{now: r.now(), pvcActual: map[string]int64{}, pvcReadErr: map[string]bool{}}
	infoCtx, cancelInfo := context.WithTimeout(ctx, workerCallTimeout)
	rd.info, rd.infoErr = wclient.Info(infoCtx)
	cancelInfo()
	if rd.infoErr != nil {
		return rd
	}
	if rd.info != nil && len(rd.info.Storage) > 0 {
		for _, vol := range []string{"sessions", "workspace"} {
			if storageVolumeFromInfo(rd.info.Storage, vol) != nil {
				if n, ok := r.pvcActualBytes(ctx, agent, vol); ok {
					rd.pvcActual[vol] = n
				} else {
					rd.pvcReadErr[vol] = true
				}
			}
		}
	}
	if cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent); err != nil {
		rd.mountErr = err
	} else {
		rd.mountFindings = detectMountVisibility(cfg)
		if cfg.quota != nil {
			rd.quotaProvider = cfg.quota.Provider
		}
	}
	if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
		rd.quotaProvider = agent.Spec.Quota.Provider
	}
	syncCtx, cancelSync := context.WithTimeout(ctx, workerCallTimeout)
	defer cancelSync()
	bootID, cachedRev := "", ""
	if rd.info != nil {
		bootID = rd.info.BootID
	}
	if agent.Status.Worker != nil {
		cachedRev = agent.Status.Worker.CapabilitiesRevision
		if bootID == "" {
			bootID = agent.Status.Worker.BootID
		}
	}
	rd.capsRevision = workerCapabilitiesRevision(bootID, r.agentPodTemplate(ctx, agent))
	if shouldFetchCapabilities(cachedRev, rd.capsRevision) {
		rd.caps, _ = wclient.Capabilities(syncCtx)
	}
	rd.models, _ = wclient.Models(syncCtx)
	rd.quota, rd.quotaErr = wclient.Quota(syncCtx, false)
	rd.projects, _ = wclient.Projects(syncCtx)
	rd.auth, _ = wclient.AuthStatus(syncCtx)
	return rd
}

func decideAgentWorkerUnreachable(agent *kubeadpv1alpha1.Agent, rd agentWorkerRead) AgentStateDecision {
	var lastSync, unreachableSince *time.Time
	if agent.Status.Worker != nil && agent.Status.Worker.LastSyncTime != nil {
		t := agent.Status.Worker.LastSyncTime.Time
		lastSync = &t
	}
	if c := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); c != nil && c.Status == metav1.ConditionFalse {
		t := c.LastTransitionTime.Time
		unreachableSince = &t
	}
	dec := decideAgentState(AgentStateInput{
		Now: rd.now, Suspended: agent.Spec.Suspend, Deleting: !agent.DeletionTimestamp.IsZero(),
		DeploymentReady: agent.Status.Ready, LastSyncTime: lastSync, UnreachableSince: unreachableSince,
	})
	reason, msg := "WorkerUnreachable", rd.infoErr.Error()
	if kubeadp.IsUnauthorized(rd.infoErr) {
		reason, msg = workerTokenRefusedReason, "The agent refuses the token of its Secret; it restarts with the current one"
	}
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeWorkerReachable, Status: metav1.ConditionFalse, Reason: reason, Message: msg})
	if dec.SyncStale {
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeWorkerSyncStale, Status: metav1.ConditionTrue, Reason: kubeadpv1alpha1.ReasonWorkerSyncStale, Message: "Status is stale while the agent is unreachable"})
	}
	ensureAgentWorker(agent).Ready = false
	return dec
}

func ensureAgentWorker(agent *kubeadpv1alpha1.Agent) *kubeadpv1alpha1.WorkerStatus {
	if agent.Status.Worker == nil {
		agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{}
	}
	return agent.Status.Worker
}

func decideAgentWorker(agent *kubeadpv1alpha1.Agent, rd agentWorkerRead) []syncEvent {
	var evs []syncEvent
	w := ensureAgentWorker(agent)
	observedBootID, nowMeta := w.BootID, metav1.NewTime(rd.now)
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeWorkerReachable, Status: metav1.ConditionTrue, Reason: "WorkerReachable", Message: "The agent responded to /api/v1/info"})
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeWorkerSyncStale, Status: metav1.ConditionFalse, Reason: kubeadpv1alpha1.ReasonWorkerSyncFresh, Message: "Status is fresh"})
	w.LastSyncTime, w.Ready = &nowMeta, true

	if info := rd.info; info != nil {
		if info.BootID != "" {
			w.BootID = info.BootID
		}
		if srv, ok := info.Server["version"].(string); ok {
			w.Version = srv
		}
		if mp, ok := info.Capacity["max_parallel"].(float64); ok {
			if w.Capacity == nil {
				w.Capacity = &kubeadpv1alpha1.WorkerCapacityStatus{}
			}
			w.Capacity.MaxParallel = int32(mp)
		}
		if run, ok := info.Capacity["running"].(float64); ok {
			if w.Capacity == nil {
				w.Capacity = &kubeadpv1alpha1.WorkerCapacityStatus{}
			}
			w.Capacity.Running = int32(run)
		}
		if disk := workspaceDisk(info.Disk); disk != nil {
			w.Disk = disk
		}
		w.Instructions = instructionsStatusFromInfo(info.Instructions)
		evs = append(evs, decideInstructionsCondition(agent, info.Instructions)...)
		evs = append(evs, decideSandboxCondition(agent, info.Sandbox)...)
		evs = append(evs, decideEngineSetupCondition(agent, info.EngineSetup)...)
		evs = append(evs, decideStorageCondition(agent, info.Storage, rd.pvcActual, rd.pvcReadErr)...)
		agent.Status.HindsightMemory = hindsightMemoryStatus(info.HindsightMemory)
		syncMemoryCondition(nil, agent, info.HindsightMemory)
	}
	if rd.mountErr == nil {
		evs = append(evs, decideMountVisibilityCondition(agent, rd.mountFindings)...)
	}
	if rd.caps != nil {
		w.Capabilities = make([]kubeadpv1alpha1.WorkerCapability, 0, len(rd.caps.Capabilities))
		for _, c := range rd.caps.Capabilities {
			w.Capabilities = append(w.Capabilities, kubeadpv1alpha1.WorkerCapability{Engine: c.Engine, Transport: c.Transport, Endpoints: c.Endpoints})
		}
		w.Features, w.CapabilitiesRevision = rd.caps.Features, rd.capsRevision
	}
	a2a := metav1.Condition{Type: "A2AReady", Status: metav1.ConditionFalse, Reason: "DaemonTooOld", Message: "The agent does not advertise a2a.mesh; upgrade the agent image"}
	if slices.Contains(w.Features, "a2a.mesh") || (rd.info != nil && slices.Contains(rd.info.Features, "a2a.mesh")) {
		a2a.Status, a2a.Reason, a2a.Message = metav1.ConditionTrue, "MeshReady", "The agent advertises a2a.mesh"
	}
	meta.SetStatusCondition(&agent.Status.Conditions, a2a)
	if rd.models != nil {
		w.Models = make([]string, 0, min(len(rd.models), 200))
		for i := 0; i < len(rd.models) && i < 200; i++ {
			w.Models = append(w.Models, rd.models[i].ID)
		}
	}
	decideAgentQuota(agent, rd.quota, rd.quotaErr, rd.quotaProvider, rd.now)
	if rd.projects != nil {
		w.Projects = make([]kubeadpv1alpha1.WorkerProjectStatus, 0, len(rd.projects))
		for _, p := range rd.projects {
			w.Projects = append(w.Projects, kubeadpv1alpha1.WorkerProjectStatus{Name: p.Name, Branch: p.Branch, Head: p.Head, Jobs: int32(p.JobsCount)})
		}
	}
	if rd.auth != nil {
		if w.Auth == nil {
			w.Auth = &kubeadpv1alpha1.WorkerAuthStatus{}
		}
		w.Auth.State = map[bool]string{true: "authenticated", false: "unauthenticated"}[rd.auth.Authenticated]
	}
	if rd.info != nil {
		applyModelsProbeStatus(w, rd.info.Auth)
		if rd.info.BootID != "" && observedBootID != "" && rd.info.BootID != observedBootID {
			evs = append(evs, syncEvent{corev1.EventTypeWarning, "WorkerBootIDChanged", "WorkerSync", fmt.Sprintf("Worker boot_id changed from %s to %s", observedBootID, rd.info.BootID)})
		}
	}
	return evs
}

func decideAgentQuota(agent *kubeadpv1alpha1.Agent, q *kubeadp.QuotaResponse, err error, provider *kubeadpv1alpha1.QuotaProvider, now time.Time) {
	w := agent.Status.Worker
	switch {
	case err == nil && q != nil:
		if len(q.Buckets) > 0 {
			w.Quota = make([]kubeadpv1alpha1.WorkerQuotaStatus, 0, len(q.Buckets))
			for _, b := range q.Buckets {
				w.Quota = append(w.Quota, kubeadpv1alpha1.WorkerQuotaStatus{Group: b.Name, RemainingPercent: int32(b.Percent)})
			}
		} else if len(q.Snapshots) > 0 {
			w.Quota = workerQuotaFromSnapshots(q.Snapshots, provider, now)
		} else {
			w.Quota = nil
		}
		if provider != nil {
			prev, engine := agent.Status.Quota, agentEngineString(agent)
			agent.Status.Quota = mirrorQuotaStatus(q, provider, engine, agent.Name, now)
			snap := selectQuotaSnapshot(q.Snapshots, engine, defaultString(provider.AccountKey, "default"))
			if agent.Status.Quota != nil && prev != nil {
				agent.Status.Quota.DenyCount, agent.Status.Quota.HoldCount = prev.DenyCount, prev.HoldCount
				agent.Status.Quota.AuditWouldDenyCount, agent.Status.Quota.OverrideCount = prev.AuditWouldDenyCount, prev.OverrideCount
				if snap == nil || snapshotFetchedStale(snap, quotaStaleAfter(provider), now) || anyWindowResetPassed(snap, now) {
					agent.Status.Quota.LastReadError, agent.Status.Quota.LastFailedReadAt = prev.LastReadError, prev.LastFailedReadAt
				}
			}
			setQuotaOKCondition(agent, snap, engine, quotaStaleAfter(provider), now)
		}
	case provider != nil && err != nil:
		if agent.Status.Quota == nil {
			agent.Status.Quota = &kubeadpv1alpha1.QuotaStatus{}
		}
		agent.Status.Quota.LastReadError, agent.Status.Quota.LastFailedReadAt = err.Error(), &metav1.Time{Time: now}
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeQuotaOK, Status: metav1.ConditionFalse, Reason: "ProviderQuotaUnreadable", Message: quotaUnreadableReason(agent.Name, err, nil)})
	case provider == nil:
		meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaOK)
	}
}

func (r *AgentReconciler) agentPodTemplate(ctx context.Context, agent *kubeadpv1alpha1.Agent) corev1.PodTemplateSpec {
	var dep appsv1.Deployment
	if err := r.Get(ctx, types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace}, &dep); err != nil {
		return corev1.PodTemplateSpec{}
	}
	return dep.Spec.Template
}

func workerCapabilitiesRevision(bootID string, template corev1.PodTemplateSpec) string {
	raw, _ := json.Marshal(template)
	return fmt.Sprintf("%s|%x", bootID, sha256.Sum256(raw))
}

func shouldFetchCapabilities(cached, current string) bool { return cached == "" || cached != current }

func workspaceDisk(disk map[string]any) *kubeadpv1alpha1.WorkerDiskStatus {
	root, _ := disk["workspace_root"].(map[string]any)
	total, tOK := root["total_bytes"].(float64)
	free, fOK := root["available_bytes"].(float64)
	if !tOK || !fOK {
		return nil
	}
	return &kubeadpv1alpha1.WorkerDiskStatus{TotalBytes: int64(total), FreeBytes: int64(free)}
}

var pvcVolumeSpecs = map[string]struct {
	defaultSize string
	nameFn      func(string) string
	specSize    func(*kubeadpv1alpha1.PersistenceConfig) string
}{
	"sessions": {DefaultSessionPVCSize, ServerSessionPVCName, func(p *kubeadpv1alpha1.PersistenceConfig) string {
		if p.Sessions != nil {
			return p.Sessions.Size
		}
		return ""
	}},
	"workspace": {DefaultWorkspacePVCSize, ServerWorkspacePVCName, func(p *kubeadpv1alpha1.PersistenceConfig) string {
		if p.Workspace != nil {
			return p.Workspace.Size
		}
		return ""
	}},
}

func pvcRequestedBytes(agent *kubeadpv1alpha1.Agent, volume string) int64 {
	spec, ok := pvcVolumeSpecs[volume]
	if !ok {
		spec = pvcVolumeSpecs["workspace"]
	}
	size := spec.defaultSize
	if agent.Spec.Persistence != nil {
		size = defaultString(spec.specSize(agent.Spec.Persistence), size)
	}
	q, err := resource.ParseQuantity(size)
	if err != nil {
		return 0
	}
	return q.Value()
}

func storageVolumeFromInfo(storage map[string]any, volume string) *kubeadpv1alpha1.WorkerVolumeStorage {
	volumes, _ := storage["volumes"].(map[string]any)
	vol, _ := volumes[volume].(map[string]any)
	if used, ok := numericValue(vol["used_bytes"]); ok {
		return &kubeadpv1alpha1.WorkerVolumeStorage{UsedBytes: used}
	}
	return nil
}

func storageMapFromInfo(storage map[string]any, key string) map[string]int64 {
	raw, _ := storage[key].(map[string]any)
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

func gibibytes(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }

func claimSizeBytes(pvc *corev1.PersistentVolumeClaim) int64 {
	if pvc == nil {
		return 0
	}
	for _, m := range []corev1.ResourceList{pvc.Status.Capacity, pvc.Spec.Resources.Requests} {
		if qty, ok := m[corev1.ResourceStorage]; ok && qty.Value() > 0 {
			return qty.Value()
		}
	}
	return 0
}

func (r *AgentReconciler) pvcActualBytes(ctx context.Context, agent *kubeadpv1alpha1.Agent, volume string) (int64, bool) {
	if spec, ok := pvcVolumeSpecs[volume]; r.Client != nil && ok {
		var pvc corev1.PersistentVolumeClaim
		if err := r.Get(ctx, types.NamespacedName{Namespace: agent.Namespace, Name: spec.nameFn(agent.Name)}, &pvc); err == nil {
			if size := claimSizeBytes(&pvc); size > 0 {
				return size, true
			}
		} else if !apierrors.IsNotFound(err) {
			return 0, false
		}
	}
	return pvcRequestedBytes(agent, volume), true
}

func decideStorageCondition(agent *kubeadpv1alpha1.Agent, storage map[string]any, actual map[string]int64, readErr map[string]bool) []syncEvent {
	w := ensureAgentWorker(agent)
	if len(storage) == 0 {
		w.Storage = nil
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeStorageBounded, Status: metav1.ConditionUnknown, Reason: "NotReported", Message: "The agent does not report volume storage usage"})
		return nil
	}
	prev := w.Storage
	if prev == nil {
		prev = &kubeadpv1alpha1.WorkerStorageStatus{}
	}
	cur := &kubeadpv1alpha1.WorkerStorageStatus{Sessions: storageVolumeFromInfo(storage, "sessions"), Workspace: storageVolumeFromInfo(storage, "workspace"), Engines: storageMapFromInfo(storage, "engines")}
	cur.TotalBytes, _ = numericValue(storage["total_bytes"])
	cur.MeasuredAt = parseTimePtr(stringValue(storage["measured_at"]))
	vols := []struct {
		name     string
		dst, old *kubeadpv1alpha1.WorkerVolumeStorage
	}{{"sessions", cur.Sessions, prev.Sessions}, {"workspace", cur.Workspace, prev.Workspace}}
	readFailed := false
	for _, v := range vols {
		if v.dst == nil {
			continue
		}
		if readErr[v.name] {
			readFailed = true
			if v.old != nil {
				v.dst.RequestedBytes = v.old.RequestedBytes
			}
		} else {
			v.dst.RequestedBytes = actual[v.name]
		}
	}
	w.Storage = cur
	if readFailed {
		return nil
	}
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeStorageBounded, Status: metav1.ConditionTrue, Reason: kubeadpv1alpha1.ReasonStorageBounded, Message: "Both volumes are within their claim size"}
	for _, v := range vols {
		if v.dst != nil && v.dst.RequestedBytes > 0 && v.dst.UsedBytes > v.dst.RequestedBytes {
			cond.Status, cond.Reason = metav1.ConditionFalse, kubeadpv1alpha1.ReasonStorageExceeded
			cond.Message = fmt.Sprintf("The %s volume uses %s, more than the claim size %s", v.name, gibibytes(v.dst.UsedBytes), gibibytes(v.dst.RequestedBytes))
			break
		}
	}
	pc := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeStorageBounded)
	newlyExceeded := cond.Status == metav1.ConditionFalse && !(pc != nil && pc.Status == metav1.ConditionFalse && pc.Reason == kubeadpv1alpha1.ReasonStorageExceeded)
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
	if newlyExceeded {
		return []syncEvent{{corev1.EventTypeWarning, kubeadpv1alpha1.ReasonStorageExceeded, "WorkerSync", "Storage exceeds the requested volume size: " + cond.Message}}
	}
	return nil
}

func (r *AgentReconciler) syncStorageCondition(ctx context.Context, agent *kubeadpv1alpha1.Agent, storage map[string]any) {
	actual, readErr := map[string]int64{}, map[string]bool{}
	for _, vol := range []string{"sessions", "workspace"} {
		if storageVolumeFromInfo(storage, vol) != nil {
			if n, ok := r.pvcActualBytes(ctx, agent, vol); ok {
				actual[vol] = n
			} else {
				readErr[vol] = true
			}
		}
	}
	emitIf(r, agent, decideStorageCondition(agent, storage, actual, readErr))
}

func instructionsStatusFromInfo(info map[string]any) *kubeadpv1alpha1.WorkerInstructionsStatus {
	if len(info) == 0 {
		return nil
	}
	st := &kubeadpv1alpha1.WorkerInstructionsStatus{State: stringValue(info["state"]), Path: stringValue(info["path"]), Reason: stringValue(info["reason"])}
	st.SizeBytes, _ = numericValue(info["size_bytes"])
	st.LimitBytes, _ = numericValue(info["limit_bytes"])
	if *st == (kubeadpv1alpha1.WorkerInstructionsStatus{}) {
		return nil
	}
	return st
}

func hindsightMemoryStatus(info map[string]any) *kubeadpv1alpha1.HindsightMemoryStatus {
	if len(info) == 0 || stringValue(info["state"]) == "skipped" {
		return nil
	}
	st := &kubeadpv1alpha1.HindsightMemoryStatus{Bank: stringValue(info["bank"]), LastSuccessfulSave: stringValue(info["last_success_at"]), LastError: stringValue(info["last_error"])}
	if n, ok := numericValue(info["waiting"]); ok {
		st.WaitingItems = int(n)
	}
	if *st == (kubeadpv1alpha1.HindsightMemoryStatus{}) {
		return nil
	}
	return st
}

func syncMemoryCondition(_ *AgentReconciler, agent *kubeadpv1alpha1.Agent, info map[string]any) {
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeMemoryReady, Status: metav1.ConditionTrue, Reason: kubeadpv1alpha1.ReasonMemoryReady}
	switch lastErr, lastSave := stringValue(info["last_error"]), stringValue(info["last_success_at"]); {
	case len(info) == 0:
		cond.Message = "No Hindsight memory activity to report"
	case lastErr != "" && !recentMemorySave(lastSave, 10*time.Minute):
		cond.Status, cond.Reason = metav1.ConditionFalse, kubeadpv1alpha1.ReasonMemorySavesFailing
		cond.Message = fmt.Sprintf("Hindsight memory saves failing for more than 10 minutes: %s", lastErr)
	case lastSave != "":
		cond.Message = fmt.Sprintf("Hindsight memory last saved at %s", lastSave)
	default:
		cond.Message = "Hindsight memory saves are succeeding"
	}
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
}

func recentMemorySave(s string, w time.Duration) bool {
	t := parseTimePtr(s)
	return t != nil && time.Since(t.Time) < w
}

func decideInstructionsCondition(agent *kubeadpv1alpha1.Agent, info map[string]any) []syncEvent {
	state, path, reason := stringValue(info["state"]), stringValue(info["path"]), stringValue(info["reason"])
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeInstructionsLoaded}
	switch state {
	case "loaded":
		size, _ := numericValue(info["size_bytes"])
		limit, _ := numericValue(info["limit_bytes"])
		cond.Status, cond.Reason = metav1.ConditionTrue, kubeadpv1alpha1.ReasonInstructionsLoaded
		cond.Message = fmt.Sprintf("The agent loaded global instructions from %s (%d bytes)", path, size)
		if limit > 0 && size > limit {
			cond.Reason = kubeadpv1alpha1.ReasonInstructionsExceedLimit
			cond.Message = fmt.Sprintf("The agent loaded global instructions from %s (%d bytes, exceeds engine limit of %d bytes)", path, size, limit)
		}
	case "", "not_configured":
		cond.Status, cond.Reason = metav1.ConditionFalse, kubeadpv1alpha1.ReasonInstructionsNotConfigured
		cond.Message = "No global instructions are configured for this worker; jobs run without a global instructions block"
		meta.SetStatusCondition(&agent.Status.Conditions, cond)
		return nil
	default:
		cond.Status, cond.Reason = metav1.ConditionFalse, kubeadpv1alpha1.ReasonInstructionsMissing
		src := ""
		if agent.Spec.Instructions != nil && agent.Spec.Instructions.Global != nil {
			g := agent.Spec.Instructions.Global
			src = fmt.Sprintf(" (ConfigMap %q key %q)", g.Name, g.Key)
		}
		cond.Message = fmt.Sprintf("Global instructions are configured but %s at %s%s", state, path, src)
		if reason != "" {
			cond.Message += fmt.Sprintf(" (%s)", reason)
		}
	}
	prev := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeInstructionsLoaded)
	newlyMissing := !(prev != nil && prev.Status == metav1.ConditionFalse && prev.Reason == kubeadpv1alpha1.ReasonInstructionsMissing)
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
	if cond.Status == metav1.ConditionFalse && cond.Reason == kubeadpv1alpha1.ReasonInstructionsMissing && newlyMissing {
		return []syncEvent{{corev1.EventTypeWarning, "InstructionsMissing", "WorkerSync", fmt.Sprintf("Global instructions %s: %s", state, cond.Message)}}
	}
	return nil
}

func syncInstructionsCondition(r *AgentReconciler, a *kubeadpv1alpha1.Agent, i map[string]any) {
	emitIf(r, a, decideInstructionsCondition(a, i))
}

func decideMountVisibilityCondition(agent *kubeadpv1alpha1.Agent, findings []string) []syncEvent {
	if len(findings) == 0 {
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeMountsVisible, Status: metav1.ConditionTrue, Reason: kubeadpv1alpha1.ReasonMountsVisible, Message: "All mounted files and environment variables are visible to jobs"})
		return nil
	}
	prev := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeMountsVisible)
	newlyInvisible := !(prev != nil && prev.Status == metav1.ConditionFalse && prev.Reason == kubeadpv1alpha1.ReasonMountsVisibleInvisible)
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeMountsVisible, Status: metav1.ConditionFalse, Reason: kubeadpv1alpha1.ReasonMountsVisibleInvisible, Message: "Some mounted files or environment variables are invisible to jobs: " + strings.Join(findings, "; ")})
	if newlyInvisible {
		return []syncEvent{{corev1.EventTypeWarning, "MountsInvisible", "WorkerSync", fmt.Sprintf("%d mount(s) or env var(s) are invisible to job sandboxes", len(findings))}}
	}
	return nil
}

func applyModelsProbeStatus(worker *kubeadpv1alpha1.WorkerStatus, infoAuth map[string]any) {
	rawProbe, ok := infoAuth["models_probe"].(map[string]any)
	if worker == nil || !ok || rawProbe == nil {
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

func stringValue(v any) string { s, _ := v.(string); return s }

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

func decideSandboxCondition(agent *kubeadpv1alpha1.Agent, sandbox map[string]any) []syncEvent {
	probeError, reported := sandbox["error"]
	if !reported {
		meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeSandboxReady)
		return nil
	}
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeSandboxReady, Status: metav1.ConditionTrue, Reason: kubeadpv1alpha1.ReasonSandboxProbePassed, Message: "Jobs and sessions run in a sandbox"}
	if probeError != nil {
		cond.Status, cond.Reason = metav1.ConditionFalse, kubeadpv1alpha1.ReasonSandboxProbeFailed
		cond.Message = fmt.Sprintf("The sandbox cannot start on this node, so jobs wait: %v. On gVisor, set podSpec.securityContext.seccompProfile to Unconfined", probeError)
	}
	wasFailing := meta.IsStatusConditionFalse(agent.Status.Conditions, cond.Type)
	meta.SetStatusCondition(&agent.Status.Conditions, sanitizeCondition(cond))
	if cond.Status == metav1.ConditionFalse && !wasFailing {
		return []syncEvent{{corev1.EventTypeWarning, "SandboxNotReady", "SandboxProbe", cond.Message}}
	}
	return nil
}

func syncSandboxCondition(r *AgentReconciler, a *kubeadpv1alpha1.Agent, s map[string]any) {
	emitIf(r, a, decideSandboxCondition(a, s))
}

var engineSetupTable = map[string]struct {
	status      metav1.ConditionStatus
	reason, msg string
}{
	"ready":    {metav1.ConditionFalse, kubeadpv1alpha1.ReasonEngineSetupReady, "Engine setup is complete"},
	"required": {metav1.ConditionTrue, kubeadpv1alpha1.ReasonEngineSetupRequired, "Engine setup is required before sessions or jobs can start"},
	"blocked":  {metav1.ConditionTrue, kubeadpv1alpha1.ReasonEngineSetupBlocked, "Engine startup is blocked on an interactive screen"},
}

func decideEngineSetupCondition(agent *kubeadpv1alpha1.Agent, setup *kubeadp.EngineSetupInfo) []syncEvent {
	if setup == nil || setup.State == "" {
		meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired)
		return nil
	}
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeEngineSetupRequired}
	if row, ok := engineSetupTable[setup.State]; ok {
		cond.Status, cond.Reason, cond.Message = row.status, row.reason, defaultString(setup.Reason, row.msg)
	} else {
		cond.Status, cond.Reason = metav1.ConditionUnknown, kubeadpv1alpha1.ReasonEngineSetupRequired
		cond.Message = fmt.Sprintf("Unknown engine setup state %q: %s", setup.State, setup.Reason)
	}
	wasRequired := meta.IsStatusConditionTrue(agent.Status.Conditions, cond.Type)
	meta.SetStatusCondition(&agent.Status.Conditions, sanitizeCondition(cond))
	if cond.Status == metav1.ConditionTrue && !wasRequired {
		return []syncEvent{{corev1.EventTypeWarning, cond.Reason, "EngineSetup", cond.Message}}
	}
	return nil
}

func syncEngineSetupCondition(r *AgentReconciler, a *kubeadpv1alpha1.Agent, s *kubeadp.EngineSetupInfo) {
	emitIf(r, a, decideEngineSetupCondition(a, s))
}

func setQuotaOKCondition(agent *kubeadpv1alpha1.Agent, snap *kubeadp.QuotaSnapshot, engine string, staleAfter time.Duration, now time.Time) {
	cond := metav1.Condition{Type: kubeadpv1alpha1.ConditionTypeQuotaOK, Status: metav1.ConditionFalse, Reason: "ProviderQuotaUnreadable", Message: quotaUnreadableReason(agent.Name, nil, snap)}
	switch {
	case snap == nil:
	case len(snap.Windows) == 0:
		cond.Reason, cond.Message = "NoProviderQuota", fmt.Sprintf("Agent %s has no provider quota on engine %s: the engine has no quota source", agent.Name, engine)
	case snapshotFetchedStale(snap, staleAfter, now) || anyWindowResetPassed(snap, now):
	case agent.Status.Quota != nil && agent.Status.Quota.Blocked:
		cond.Reason, cond.Message = "ProviderQuotaExceeded", agent.Status.Quota.BlockedMessage
	default:
		cond.Status, cond.Reason, cond.Message = metav1.ConditionTrue, "ProviderQuotaOK", "The provider quota is within its limits"
	}
	meta.SetStatusCondition(&agent.Status.Conditions, cond)
}
