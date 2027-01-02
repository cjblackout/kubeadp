// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// upsertConfigMap creates or updates an owned ConfigMap.
func (r *AgentReconciler) upsertConfigMap(ctx context.Context, agent *kubeadpv1alpha1.Agent, desired *corev1.ConfigMap) error {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: desired.Name, Namespace: desired.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Labels, cm.Data = desired.Labels, desired.Data
		return controllerutil.SetControllerReference(agent, cm, r.Scheme)
	})
	return err
}

// deleteIfExists asks the cache first: most Agents never had the object, and a
// reconcile runs every half minute.
func (r *AgentReconciler) deleteIfExists(ctx context.Context, obj client.Object) error {
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	return client.IgnoreNotFound(r.Delete(ctx, obj))
}

// reconcileRepoSync keeps the ConfigMap <agent>-repo-sync in step with the Git
// contexts and returns its content hash ("" when there is nothing to sync).
func (r *AgentReconciler) reconcileRepoSync(ctx context.Context, agent *kubeadpv1alpha1.Agent, cfg agentConfig, gms []gitMount) (string, error) {
	plan := planRepoSync(cfg.workspaceDir, gms)
	if IsOrchestrator(agent) {
		if agent.Status.Orchestrator == nil {
			agent.Status.Orchestrator = &kubeadpv1alpha1.OrchestratorStatus{}
		}
		agent.Status.Orchestrator.RepoSyncRepos = int32(len(plan.repos))
	}
	if len(plan.repos) == 0 {
		return "", r.deleteIfExists(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: RepoSyncConfigMapName(agent.Name), Namespace: agent.Namespace}})
	}
	config := plan.renderConfig()
	if err := r.upsertConfigMap(ctx, agent, BuildRepoSyncConfigMap(agent, config)); err != nil {
		return "", fmt.Errorf("failed to reconcile repo-sync ConfigMap: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(config))), nil
}

// sessionsOf lists the AgentSessions of an Agent.
func (r *AgentReconciler) sessionsOf(ctx context.Context, agent *kubeadpv1alpha1.Agent) ([]kubeadpv1alpha1.AgentSession, error) {
	return listSessionsForAgent(ctx, r.Client, agent)
}

// listSessionsForAgent lists the usable AgentSessions of an Agent: sessions in
// its namespace that reference it, are not being deleted and pass grant
// validation. It is shared between the Agent reconciler (which renders the
// orchestrator config) and the AgentSession reconciler (which needs the same
// session set to decide whether an instructions change has rolled the pod).
func listSessionsForAgent(ctx context.Context, c client.Client, agent *kubeadpv1alpha1.Agent) ([]kubeadpv1alpha1.AgentSession, error) {
	var list kubeadpv1alpha1.AgentSessionList
	if err := c.List(ctx, &list, client.InNamespace(agent.Namespace)); err != nil {
		return nil, fmt.Errorf("failed to list AgentSessions: %w", err)
	}
	var out []kubeadpv1alpha1.AgentSession
	for _, s := range list.Items {
		if s.Spec.AgentRef.Name == agent.Name && s.DeletionTimestamp.IsZero() && ValidateSessionGrants(&s.Spec) == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

// reconcileOrchestrator renders the supervisor configuration ConfigMap from the
// AgentSessions and returns the function that turns the worker Deployment into
// the orchestrator Deployment.
func (r *AgentReconciler) reconcileOrchestrator(ctx context.Context, agent *kubeadpv1alpha1.Agent, cfg agentConfig) (func(*appsv1.Deployment), error) {
	sessions, err := r.sessionsOf(ctx, agent)
	if err != nil {
		return nil, err
	}
	config := RenderOrchestratorConfigWithTerms(agent, sessions, cfg.workspaceDir, cfg.engineTerms)
	if err := r.upsertConfigMap(ctx, agent, BuildOrchestratorConfigMap(agent, config)); err != nil {
		return nil, fmt.Errorf("failed to reconcile orchestrator ConfigMap: %w", err)
	}
	insHash, err := r.instructionsHash(ctx, agent, sessions)
	if err != nil {
		return nil, err
	}
	configHash := fmt.Sprintf("%x", sha256.Sum256(config))
	podConfigHash := configHash
	if AgentHasFeature(agent, kubeadp.FeatureSessionsApply) {
		// When sessions.apply is active, sessions are managed live via the
		// daemon API. Hash only the agent-level orchestrator config on the pod
		// template so creating/updating/deleting bare sessions does not roll
		// the orchestrator Deployment.
		baseConfig := RenderOrchestratorConfigWithTerms(agent, nil, cfg.workspaceDir, cfg.engineTerms)
		podConfigHash = fmt.Sprintf("%x", sha256.Sum256(baseConfig))
	}

	if agent.Status.Orchestrator == nil {
		agent.Status.Orchestrator = &kubeadpv1alpha1.OrchestratorStatus{}
	}
	st := agent.Status.Orchestrator
	st.ConfigHash, st.Sessions, st.PreviewServiceName, st.A2AURL = configHash, int32(len(sessions)), "", ""
	if a2aEnabled(orchestratorSpec(agent)) {
		st.A2AURL = fmt.Sprintf("http://%s.%s.svc:%d", ServerServiceName(agent.Name), agent.Namespace, orchestratorPort(agent))
	}
	if orchestratorSpec(agent).Preview != nil {
		st.PreviewServiceName = PreviewServiceName(agent.Name)
	}
	return func(d *appsv1.Deployment) { applyOrchestrator(d, agent, cfg, sessions, podConfigHash, insHash) }, nil
}

// instructionsHash hashes the instruction files so that a change of the
// user-owned ConfigMaps rolls the Deployment.
func (r *AgentReconciler) instructionsHash(ctx context.Context, agent *kubeadpv1alpha1.Agent, sessions []kubeadpv1alpha1.AgentSession) (string, error) {
	return computeInstructionsHash(ctx, r.Client, agent, sessions)
}

// computeInstructionsHash hashes the instruction files a session can influence:
// a change of the user-owned ConfigMaps or of the per-session instructions
// selector rolls the orchestrator Deployment. It is shared between the Agent
// reconciler (which stamps the hash on the pod template) and the AgentSession
// reconciler (which waits for that stamp before live-applying a session whose
// instructions selector changed).
func computeInstructionsHash(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent, sessions []kubeadpv1alpha1.AgentSession) (string, error) {
	sources := instructionSources(agent, sessions)
	if len(sources) == 0 {
		return "", nil
	}
	h := sha256.New()
	for _, s := range sources {
		var cm corev1.ConfigMap
		name := s.ConfigMap.Name
		if err := c.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: name}, &cm); err != nil {
			if !apierrors.IsNotFound(err) {
				return "", fmt.Errorf("failed to get instructions ConfigMap %q: %w", name, err)
			}
			fmt.Fprintf(h, "%s missing;", name)
			continue
		}
		for _, it := range s.ConfigMap.Items {
			fmt.Fprintf(h, "%s/%s=%s;", name, it.Key, cm.Data[it.Key])
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// workerInstructionsHash hashes the global instruction file a worker Agent
// mounts from its own ConfigMap so a data change rolls the Deployment.
func (r *AgentReconciler) workerInstructionsHash(ctx context.Context, agent *kubeadpv1alpha1.Agent) (string, error) {
	ins := agent.Spec.Instructions
	if ins == nil || ins.Global == nil {
		return "", nil
	}
	var cm corev1.ConfigMap
	if err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: ins.Global.Name}, &cm); err != nil {
		if !apierrors.IsNotFound(err) {
			return "", fmt.Errorf("failed to get instructions ConfigMap %q: %w", ins.Global.Name, err)
		}
		return "missing", nil
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(cm.Data[ins.Global.Key]))), nil
}

// reconcilePreviewService keeps the Service <agent>-preview in step with spec.orchestrator.preview.
func (r *AgentReconciler) reconcilePreviewService(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	desired := BuildPreviewService(agent)
	if desired == nil || !IsOrchestrator(agent) {
		return r.deleteIfExists(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: PreviewServiceName(agent.Name), Namespace: agent.Namespace}})
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: desired.Name, Namespace: desired.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels, svc.Spec.Selector, svc.Spec.Ports, svc.Spec.Type = desired.Labels, desired.Spec.Selector, desired.Spec.Ports, desired.Spec.Type
		return controllerutil.SetControllerReference(agent, svc, r.Scheme)
	})
	return err
}

// repoSyncSidecarReady reports whether the repo-sync sidecar container is ready
// in the running server pod of the Agent.
func (r *AgentReconciler) repoSyncSidecarReady(ctx context.Context, namespace, agentName string) bool {
	var pods corev1.PodList
	if err := r.List(ctx, &pods,
		client.InNamespace(namespace),
		client.MatchingLabels(getServerLabels(agentName)),
	); err != nil {
		return false
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Status.Phase != corev1.PodRunning {
			continue
		}
		ready := false
		for _, cond := range p.Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
				ready = true
				break
			}
		}
		if !ready {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name == RepoSyncContainerName && cs.Ready {
				return true
			}
		}
	}
	return false
}

// reconcileOrchestratorComponentStatus populates the operator-managed component
// status of an orchestrator Agent on Agent.status.orchestrator. deploymentReady
// reports whether the orchestrator Deployment has fully rolled out; the repo-sync
// sidecar readiness is derived from the running server pod and left nil when no
// repo-sync sidecar is configured.
func (r *AgentReconciler) reconcileOrchestratorComponentStatus(ctx context.Context, agent *kubeadpv1alpha1.Agent, deploymentReady bool) {
	if !IsOrchestrator(agent) {
		return
	}
	if agent.Status.Orchestrator == nil {
		agent.Status.Orchestrator = &kubeadpv1alpha1.OrchestratorStatus{}
	}
	st := agent.Status.Orchestrator
	st.DeploymentReady = deploymentReady

	if st.RepoSyncRepos > 0 {
		ready := r.repoSyncSidecarReady(ctx, agent.Namespace, agent.Name)
		st.RepoSyncReady = &ready
	} else {
		st.RepoSyncReady = nil
	}

	services := []string{ServerServiceName(agent.Name)}
	if orchestratorSpec(agent).Preview != nil {
		services = append(services, PreviewServiceName(agent.Name))
	}
	st.Services = services

	st.PVCs = []string{
		ServerSessionPVCName(agent.Name),
		ServerWorkspacePVCName(agent.Name),
	}

	now := metav1.Now()
	st.ObservedAt = now
}

// findOrchestratorsForConfigMap maps a user-owned instructions ConfigMap to the
// orchestrators that mount it.
func (r *AgentReconciler) findOrchestratorsForConfigMap(ctx context.Context, obj client.Object) []reconcile.Request {
	var agents kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var sessions kubeadpv1alpha1.AgentSessionList
	if err := r.List(ctx, &sessions, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range agents.Items {
		a := &agents.Items[i]
		if IsOrchestrator(a) {
			var own []kubeadpv1alpha1.AgentSession
			for _, s := range sessions.Items {
				if s.Spec.AgentRef.Name == a.Name {
					own = append(own, s)
				}
			}
			for _, src := range instructionSources(a, own) {
				if src.ConfigMap.Name == obj.GetName() {
					reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: a.Namespace, Name: a.Name}})
					break
				}
			}
			continue
		}
		// A worker Agent mounts its own global instructions ConfigMap.
		if a.Spec.Instructions != nil && a.Spec.Instructions.Global != nil && a.Spec.Instructions.Global.Name == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: a.Namespace, Name: a.Name}})
		}
	}
	return reqs
}
