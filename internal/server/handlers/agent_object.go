// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/features"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type AgentHandler struct {
	ObjectHandler[kubeadpv1alpha1.Agent, *kubeadpv1alpha1.Agent, types.AgentResponse]
	defaultClientset kubernetes.Interface
}

type agentKind struct{}

func (agentKind) KindName() string        { return "Agent" }
func (agentKind) PatchKind() string       { return "agent" }
func (agentKind) FilterAndPaginate() bool { return true }
func (agentKind) UseResourceOutput() bool { return true }
func (agentKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{
		List:        "Failed to list agents",
		Create:      "Failed to create agent",
		Update:      "Failed to update agent",
		Delete:      "Failed to delete agent",
		ExistsTitle: "Agent already exists",
		ConflictMsg: "This agent was modified by another user. Reload the page and repeat the change.",
	}
}

func (agentKind) WriteNotFound(w http.ResponseWriter, op, _ string, err error) bool {
	if op != "get" && apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "Agent not found", err.Error())
		return true
	}
	return false
}

func (agentKind) NewList() (client.ObjectList, func() []kubeadpv1alpha1.Agent) {
	l := &kubeadpv1alpha1.AgentList{}
	return l, func() []kubeadpv1alpha1.Agent { return l.Items }
}

func (agentKind) ToResp(a *kubeadpv1alpha1.Agent, withSpec bool) types.AgentResponse {
	r := agentToResponse(a)
	if withSpec {
		r.Spec = &a.Spec
	}
	return r
}

func (agentKind) WrapList(items []types.AgentResponse, total int, p *types.Pagination) any {
	return types.AgentListResponse{Agents: items, Total: total, Pagination: p}
}

func (agentKind) EnrichList(ctx context.Context, k8s client.Client, ns string, _ []kubeadpv1alpha1.Agent, out []types.AgentResponse) {
	populateAgentCounts(ctx, k8s, ns, out)
}

func (agentKind) ValidateCreate(w http.ResponseWriter, a *kubeadpv1alpha1.Agent) bool {
	a.Status = kubeadpv1alpha1.AgentStatus{}
	return requireAgentProject(w, a)
}

func (agentKind) ValidateUpdate(w http.ResponseWriter, _ *http.Request, _ client.Client, a *kubeadpv1alpha1.Agent) bool {
	return requireAgentProject(w, a)
}

func (agentKind) SetSuspend(a *kubeadpv1alpha1.Agent, s bool) { a.Spec.Suspend = s }

func (agentKind) BeforeSuspend(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string, suspend bool) bool {
	if !suspend {
		return true
	}
	var jobs kubeadpv1alpha1.JobList
	if err := k8s.List(ctx, &jobs, client.InNamespace(ns), client.MatchingLabels{controller.AgentLabelKey: name}); err != nil {
		writeK8sError(w, "Failed to list jobs", err)
		return false
	}
	for i := range jobs.Items {
		if p := jobs.Items[i].Status.Phase; p == kubeadpv1alpha1.JobPhaseRunning || p == kubeadpv1alpha1.JobPhasePending || p == "" {
			writeError(w, http.StatusConflict, "Cannot suspend agent", "Agent has active jobs")
			return false
		}
	}
	return true
}

func (agentKind) AfterSuspend(r *types.AgentResponse, s bool) {
	if r.ServerStatus != nil {
		r.ServerStatus.Suspended = s
		r.ServerStatus.Ready = r.ServerStatus.Ready && !s
	}
}

func NewAgentHandler(c client.Client) *AgentHandler {
	return NewAgentHandlerWithClientset(c, nil)
}

func NewAgentHandlerWithClientset(c client.Client, cs kubernetes.Interface) *AgentHandler {
	return &AgentHandler{
		defaultClientset: cs,
		ObjectHandler:    newObjectHandler(c, agentKind{}),
	}
}

func requireAgentProject(w http.ResponseWriter, a *kubeadpv1alpha1.Agent) bool {
	if len(a.Spec.Projects) == 0 {
		writeProjectError(w, "project_required", "project is required: every Agent belongs to at least one Project")
		return false
	}
	return true
}

func (h *AgentHandler) UpdateNow(w http.ResponseWriter, r *http.Request) {
	_, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	agent, ok := h.get(w, r, k8s, key, "update")
	if !ok {
		return
	}
	if err := updateField(r.Context(), k8s, agent, func() {
		if agent.Annotations == nil {
			agent.Annotations = map[string]string{}
		}
		agent.Annotations[controller.UpdateNowAnnotationKey] = time.Now().UTC().Format(time.RFC3339)
	}); err != nil {
		writeK8sError(w, "Failed to update Agent", err)
		return
	}
	writeJSON(w, http.StatusOK, agentToResponse(agent))
}

func (h *AgentHandler) ListPods(w http.ResponseWriter, r *http.Request) {
	ns, name, key := h.key(r)
	k8s := h.getClient(r.Context())
	if _, ok := h.get(w, r, k8s, key, "get"); !ok {
		return
	}
	var podList corev1.PodList
	if err := k8s.List(r.Context(), &podList, client.InNamespace(ns), client.MatchingLabels{controller.AgentLabelKey: name}); err != nil {
		writeK8sError(w, "Failed to list agent pods", err)
		return
	}
	pods := make([]types.AgentPodResponse, 0, len(podList.Items))
	for i := range podList.Items {
		pod := &podList.Items[i]
		cs := []string{}
		for _, c := range pod.Spec.Containers {
			cs = append(cs, c.Name)
		}
		var restarts int32
		ready := false
		for _, st := range pod.Status.ContainerStatuses {
			restarts += st.RestartCount
			ready = ready || st.Ready
		}
		pods = append(pods, types.AgentPodResponse{
			Name:       pod.Name,
			Phase:      string(pod.Status.Phase),
			Containers: cs,
			Ready:      ready,
			Restarts:   restarts,
		})
	}
	writeJSON(w, http.StatusOK, types.AgentPodListResponse{Pods: pods})
}

func (h *AgentHandler) GetPodLogs(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	podName := chi.URLParam(r, "pod")
	var pod corev1.Pod
	if err := h.getClient(r.Context()).Get(r.Context(), client.ObjectKey{Namespace: ns, Name: podName}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Pod not found", err.Error())
		} else {
			writeK8sError(w, "Failed to get pod", err)
		}
		return
	}
	if pod.Labels[controller.AgentLabelKey] != name {
		writeError(w, http.StatusNotFound, "Pod not found", fmt.Sprintf("Pod %q does not belong to agent %q", podName, name))
		return
	}
	cs := clientsetFromContext(r.Context(), h.defaultClientset)
	if cs == nil {
		writeError(w, http.StatusInternalServerError, "Clientset not configured", "")
		return
	}
	q := r.URL.Query()
	streamPodLogs(w, r, cs, &pod, &corev1.PodLogOptions{
		Container: q.Get("container"),
		Follow:    q.Get("follow") == "true",
		Previous:  q.Get("previous") == "true",
		TailLines: parseTailLines(q),
	})
}

func populateAgentCounts(ctx context.Context, k8s client.Client, ns string, out []types.AgentResponse) {
	if len(out) == 0 {
		return
	}
	var opts []client.ListOption
	if ns != "" {
		opts = []client.ListOption{client.InNamespace(ns)}
	}
	var jobs kubeadpv1alpha1.JobList
	var sess kubeadpv1alpha1.AgentSessionList
	jobsOK := k8s.List(ctx, &jobs, opts...) == nil
	sessOK := k8s.List(ctx, &sess, opts...) == nil
	running := map[string]int{}
	sessions := map[string]int{}
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if j.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
			continue
		}
		ag := j.Labels[controller.AgentLabelKey]
		if j.Spec.AgentRef != nil && j.Spec.AgentRef.Name != "" {
			ag = j.Spec.AgentRef.Name
		}
		if ag != "" {
			running[j.Namespace+"/"+ag]++
		}
	}
	for i := range sess.Items {
		if s := &sess.Items[i]; s.Spec.AgentRef.Name != "" {
			sessions[s.Namespace+"/"+s.Spec.AgentRef.Name]++
		}
	}
	for i := range out {
		k := out[i].Namespace + "/" + out[i].Name
		if jobsOK {
			c := running[k]
			out[i].RunningJobs = &c
		}
		if sessOK {
			c := sessions[k]
			out[i].SessionsCount = &c
		}
	}
}

func agentToResponse(agent *kubeadpv1alpha1.Agent) types.AgentResponse {
	resp := types.AgentResponse{
		Name:               agent.Name,
		Namespace:          agent.Namespace,
		Profile:            agent.Spec.Profile,
		Projects:           agent.Spec.Projects,
		KubeadpImage:       agent.Spec.KubeadpImage,
		WorkspaceDir:       agent.Spec.WorkspaceDir,
		CredentialsCount:   len(agent.Spec.Credentials),
		CreatedAt:          agent.CreationTimestamp.Time,
		Labels:             agent.Labels,
		ResourceVersion:    agent.ResourceVersion,
		Generation:         agent.Generation,
		PodSpec:            agent.Spec.PodSpec,
		Inherited:          agent.Status.Inherited,
		MaxConcurrentJobs:  agent.Spec.MaxConcurrentJobs,
		UpdatePolicy:       updatePolicyToInfo(agent.Spec.UpdatePolicy),
		Persistence:        agent.Spec.Persistence,
		Conditions:         conditionsToResponse(agent.Status.Conditions),
		Credentials:        credentialsToInfo(agent.Spec.Credentials),
		PluginsCount:       len(agent.Spec.Plugins),
		Plugins:            pluginsToInfo(agent.Spec.Plugins),
		Config:             rawExtensionToMap(agent.Spec.Config),
		Hosts:              agent.EffectiveHosts(),
		Worker:             agent.Spec.Worker,
		WorkerStatus:       agent.Status.Worker,
		Sessions:           agent.Spec.SessionsConfig(),
		Orchestrator:       agent.Spec.Orchestrator,
		OrchestratorStatus: agent.Status.Orchestrator,
		ServerStatus: &types.ServerStatusInfo{
			DeploymentName: agent.Status.DeploymentName,
			ServiceName:    agent.Status.ServiceName,
			URL:            agent.Status.URL,
			Ready:          agent.Status.Ready && agent.DeletionTimestamp.IsZero(),
			Port:           controller.GetServerPort(agent),
			Suspended:      agent.Status.Suspended,
			Deleting:       !agent.DeletionTimestamp.IsZero(),
			IdleSince:      metaTime(agent.Status.IdleSince),
		},
		Features: features.Compute(features.ScopeInput{Agent: agent}),
	}
	if agent.Spec.TemplateRef != nil {
		resp.TemplateRef = &types.AgentReference{Name: agent.Spec.TemplateRef.Name}
	}
	if agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != "" {
		resp.TeamRef = &types.AgentReference{Name: agent.Spec.TeamRef.Name}
	}
	if agent.Spec.Quota != nil {
		resp.Quota = &types.QuotaInfo{
			MaxJobStarts:  agent.Spec.Quota.MaxJobStarts,
			WindowSeconds: agent.Spec.Quota.WindowSeconds,
		}
	}
	if agent.Spec.Standby != nil {
		resp.Standby = &types.StandbyInfo{IdleTimeout: agent.Spec.Standby.IdleTimeout.Duration.String()}
	}
	if agent.Spec.Engine != nil && *agent.Spec.Engine != "" {
		resp.Engine = agent.Spec.Engine
		resp.EngineSource = "spec"
	} else {
		e := agent.Status.Engine
		if e == "" {
			e = controller.ResolveEffectiveEngine(agent, nil, nil)
		}
		resp.Engine = &e
		resp.EngineSource = "default"
	}
	if agent.Status.Quota != nil || (agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil) {
		qs := &types.AgentQuotaSummary{Enforcement: kubeadpv1alpha1.QuotaEnforcementOff}
		if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
			qs.Enforcement = agent.Spec.Quota.Provider.Enforcement
			if qs.Enforcement == "" {
				qs.Enforcement = kubeadpv1alpha1.QuotaEnforcementWarn
			}
		}
		if q := agent.Status.Quota; q != nil {
			if q.Enforcement != "" {
				qs.Enforcement = q.Enforcement
			}
			v := q.CanUsePercent
			qs.CanUsePercent = &v
			qs.Violation = q.LastDecision != nil && q.LastDecision.WouldDeny
			qs.Blocked = q.Blocked
			qs.BlockedMessage = q.BlockedMessage
		}
		resp.QuotaStatus = qs
	}
	return resp
}
