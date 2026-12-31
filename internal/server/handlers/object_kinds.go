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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/features"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// --- Agent ---

type AgentHandler struct {
	ObjectHandler[kubeadpv1alpha1.Agent, kubeadpv1alpha1.AgentList, *kubeadpv1alpha1.Agent]
	defaultClientset kubernetes.Interface
}

func NewAgentHandler(c client.Client) *AgentHandler { return NewAgentHandlerWithClientset(c, nil) }

func NewAgentHandlerWithClientset(c client.Client, cs kubernetes.Interface) *AgentHandler {
	requireProject := func(w http.ResponseWriter, a *kubeadpv1alpha1.Agent) bool {
		if len(a.Spec.Projects) == 0 {
			writeProjectError(w, "project_required", "project is required: every Agent belongs to at least one Project")
			return false
		}
		return true
	}
	return &AgentHandler{
		defaultClientset: cs,
		ObjectHandler: newObj(c, KindSpec[kubeadpv1alpha1.Agent, kubeadpv1alpha1.AgentList, *kubeadpv1alpha1.Agent]{
			Kind: "Agent", PatchKind: "agent", FilterPaginate: true, ResourceOutput: true,
			ExplicitNotFound: true, CheckGen: true,
			Items: func(l *kubeadpv1alpha1.AgentList) []kubeadpv1alpha1.Agent { return l.Items },
			ToResp: func(a *kubeadpv1alpha1.Agent, withSpec bool) any {
				r := agentToResponse(a)
				if withSpec {
					r.Spec = &a.Spec
				}
				return &r
			},
			WrapList: func(items []any, total int, p *types.Pagination) any {
				return types.AgentListResponse{Agents: derefSlice[types.AgentResponse](items), Total: total, Pagination: p}
			},
			EnrichList:    populateAgentCounts,
			SetSuspend:    func(a *kubeadpv1alpha1.Agent, s bool) { a.Spec.Suspend = s },
			BeforeSuspend: checkAgentIdle,
			AfterSuspend: func(resp any, suspend bool) {
				if r := resp.(*types.AgentResponse); r.ServerStatus != nil {
					r.ServerStatus.Suspended = suspend
					if suspend {
						r.ServerStatus.Ready = false
					}
				}
			},
			ValidateCreate: func(w http.ResponseWriter, a *kubeadpv1alpha1.Agent) bool {
				a.Status = kubeadpv1alpha1.AgentStatus{}
				return requireProject(w, a)
			},
			ValidateUpdate: func(w http.ResponseWriter, _ *http.Request, _ client.Client, a *kubeadpv1alpha1.Agent) bool {
				return requireProject(w, a)
			},
		}),
	}
}

func checkAgentIdle(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string, suspend bool) bool {
	if !suspend {
		return true
	}
	var jobList kubeadpv1alpha1.JobList
	if err := k8s.List(ctx, &jobList, client.InNamespace(ns), client.MatchingLabels{controller.AgentLabelKey: name}); err != nil {
		writeK8sError(w, "Failed to list jobs", err)
		return false
	}
	for i := range jobList.Items {
		switch jobList.Items[i].Status.Phase {
		case kubeadpv1alpha1.JobPhaseRunning, kubeadpv1alpha1.JobPhasePending, "":
			writeError(w, http.StatusConflict, "Cannot suspend agent", "Agent has active jobs")
			return false
		}
	}
	return true
}

func (h *AgentHandler) UpdateNow(w http.ResponseWriter, r *http.Request) {
	_, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	agent, ok := h.get(w, r, k8s, key)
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
	if _, ok := h.get(w, r, k8s, key); !ok {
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
		cs := make([]string, 0, len(pod.Spec.Containers))
		for _, c := range pod.Spec.Containers {
			cs = append(cs, c.Name)
		}
		var restarts int32
		ready := false
		for _, st := range pod.Status.ContainerStatuses {
			restarts += st.RestartCount
			ready = ready || st.Ready
		}
		pods = append(pods, types.AgentPodResponse{Name: pod.Name, Phase: string(pod.Status.Phase), Containers: cs, Ready: ready, Restarts: restarts})
	}
	writeJSON(w, http.StatusOK, types.AgentPodListResponse{Pods: pods})
}

func (h *AgentHandler) GetPodLogs(w http.ResponseWriter, r *http.Request) {
	ns, name, podName := chi.URLParam(r, "namespace"), chi.URLParam(r, "name"), chi.URLParam(r, "pod")
	var pod corev1.Pod
	if err := h.getClient(r.Context()).Get(r.Context(), client.ObjectKey{Namespace: ns, Name: podName}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Pod not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get pod", err)
		return
	}
	if pod.Labels[controller.AgentLabelKey] != name {
		writeError(w, http.StatusNotFound, "Pod not found", fmt.Sprintf("Pod %q does not belong to agent %q", podName, name))
		return
	}
	clientset := clientsetFromContext(r.Context(), h.defaultClientset)
	if clientset == nil {
		writeError(w, http.StatusInternalServerError, "Clientset not configured", "")
		return
	}
	q := r.URL.Query()
	streamPodLogs(w, r, clientset, &pod, &corev1.PodLogOptions{
		Container: q.Get("container"), Follow: q.Get("follow") == "true", Previous: q.Get("previous") == "true", TailLines: parseTailLines(q),
	})
}

func derefSlice[R any](items []any) []R {
	out := make([]R, 0, len(items))
	for _, it := range items {
		out = append(out, *it.(*R))
	}
	return out
}

func populateAgentCounts(ctx context.Context, k8s client.Client, ns string, _ []kubeadpv1alpha1.Agent, out []any) {
	if len(out) == 0 {
		return
	}
	var opts []client.ListOption
	if ns != "" {
		opts = append(opts, client.InNamespace(ns))
	}
	var jobs kubeadpv1alpha1.JobList
	jobsOK := k8s.List(ctx, &jobs, opts...) == nil
	running := map[string]int{}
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
	var sess kubeadpv1alpha1.AgentSessionList
	sessOK := k8s.List(ctx, &sess, opts...) == nil
	sessions := map[string]int{}
	for i := range sess.Items {
		if s := &sess.Items[i]; s.Spec.AgentRef.Name != "" {
			sessions[s.Namespace+"/"+s.Spec.AgentRef.Name]++
		}
	}
	for _, it := range out {
		a := it.(*types.AgentResponse)
		k := a.Namespace + "/" + a.Name
		if jobsOK {
			c := running[k]
			a.RunningJobs = &c
		}
		if sessOK {
			c := sessions[k]
			a.SessionsCount = &c
		}
	}
}

func agentToResponse(agent *kubeadpv1alpha1.Agent) types.AgentResponse {
	resp := types.AgentResponse{
		Name: agent.Name, Namespace: agent.Namespace, Profile: agent.Spec.Profile, Projects: agent.Spec.Projects,
		KubeadpImage: agent.Spec.KubeadpImage, WorkspaceDir: agent.Spec.WorkspaceDir, CredentialsCount: len(agent.Spec.Credentials),
		CreatedAt: agent.CreationTimestamp.Time, Labels: agent.Labels, ResourceVersion: agent.ResourceVersion, Generation: agent.Generation,
		PodSpec: agent.Spec.PodSpec, Inherited: agent.Status.Inherited, MaxConcurrentJobs: agent.Spec.MaxConcurrentJobs,
		UpdatePolicy: updatePolicyToInfo(agent.Spec.UpdatePolicy), Persistence: agent.Spec.Persistence,
		Conditions: conditionsToResponse(agent.Status.Conditions), Credentials: credentialsToInfo(agent.Spec.Credentials),
		PluginsCount: len(agent.Spec.Plugins), Plugins: pluginsToInfo(agent.Spec.Plugins), Config: rawExtensionToMap(agent.Spec.Config),
		Hosts: agent.EffectiveHosts(), Worker: agent.Spec.Worker, WorkerStatus: agent.Status.Worker,
		Sessions: agent.Spec.SessionsConfig(), Orchestrator: agent.Spec.Orchestrator, OrchestratorStatus: agent.Status.Orchestrator,
		ServerStatus: &types.ServerStatusInfo{
			DeploymentName: agent.Status.DeploymentName, ServiceName: agent.Status.ServiceName, URL: agent.Status.URL,
			Ready: agent.Status.Ready && agent.DeletionTimestamp.IsZero(), Port: controller.GetServerPort(agent),
			Suspended: agent.Status.Suspended, Deleting: !agent.DeletionTimestamp.IsZero(),
		},
		Features: features.Compute(features.ScopeInput{Agent: agent}),
	}
	resp.ServerStatus.IdleSince = metaTime(agent.Status.IdleSince)
	if agent.Spec.TemplateRef != nil {
		resp.TemplateRef = &types.AgentReference{Name: agent.Spec.TemplateRef.Name}
	}
	if agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != "" {
		resp.TeamRef = &types.AgentReference{Name: agent.Spec.TeamRef.Name}
	}
	if agent.Spec.Quota != nil {
		resp.Quota = &types.QuotaInfo{MaxJobStarts: agent.Spec.Quota.MaxJobStarts, WindowSeconds: agent.Spec.Quota.WindowSeconds}
	}
	if agent.Spec.Standby != nil {
		resp.Standby = &types.StandbyInfo{IdleTimeout: agent.Spec.Standby.IdleTimeout.Duration.String()}
	}
	switch {
	case agent.Spec.Engine != nil && *agent.Spec.Engine != "":
		resp.Engine, resp.EngineSource = agent.Spec.Engine, "spec"
	case agent.Status.Engine != "":
		e := agent.Status.Engine
		resp.Engine, resp.EngineSource = &e, "default"
	default:
		e := controller.ResolveEffectiveEngine(agent, nil, nil)
		resp.Engine, resp.EngineSource = &e, "default"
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
			qs.CanUsePercent, qs.Violation = &v, q.LastDecision != nil && q.LastDecision.WouldDeny
			qs.Blocked, qs.BlockedMessage = q.Blocked, q.BlockedMessage
		}
		resp.QuotaStatus = qs
	}
	return resp
}

// --- AgentTemplate ---

type AgentTemplateHandler struct {
	ObjectHandler[kubeadpv1alpha1.AgentTemplate, kubeadpv1alpha1.AgentTemplateList, *kubeadpv1alpha1.AgentTemplate]
}

func NewAgentTemplateHandler(c client.Client) *AgentTemplateHandler {
	return &AgentTemplateHandler{newObj(c, KindSpec[kubeadpv1alpha1.AgentTemplate, kubeadpv1alpha1.AgentTemplateList, *kubeadpv1alpha1.AgentTemplate]{
		Kind: "AgentTemplate", PatchKind: "agent template", FilterPaginate: true, ResourceOutput: true, ExplicitNotFound: true,
		Items: func(l *kubeadpv1alpha1.AgentTemplateList) []kubeadpv1alpha1.AgentTemplate { return l.Items },
		ToResp: func(t *kubeadpv1alpha1.AgentTemplate, withSpec bool) any {
			r := templateToResponse(t)
			if withSpec {
				r.Spec = &t.Spec
			}
			return &r
		},
		WrapList: func(items []any, total int, p *types.Pagination) any {
			return types.AgentTemplateListResponse{Templates: derefSlice[types.AgentTemplateResponse](items), Total: total, Pagination: p}
		},
		EnrichList: func(ctx context.Context, k8s client.Client, _ string, tmpls []kubeadpv1alpha1.AgentTemplate, out []any) {
			for i, n := range countReferencingAgents(ctx, k8s, tmpls) {
				out[i].(*types.AgentTemplateResponse).AgentCount = n
			}
		},
		EnrichGet: func(ctx context.Context, k8s client.Client, t *kubeadpv1alpha1.AgentTemplate, resp any) {
			resp.(*types.AgentTemplateResponse).AgentCount = countReferencingAgents(ctx, k8s, []kubeadpv1alpha1.AgentTemplate{*t})[0]
		},
	})}
}

func templateToResponse(t *kubeadpv1alpha1.AgentTemplate) types.AgentTemplateResponse {
	return types.AgentTemplateResponse{
		Name: t.Name, Namespace: t.Namespace, KubeadpImage: t.Spec.KubeadpImage, WorkspaceDir: t.Spec.WorkspaceDir,
		CredentialsCount: len(t.Spec.Credentials), PluginsCount: len(t.Spec.Plugins), Plugins: pluginsToInfo(t.Spec.Plugins),
		Config: rawExtensionToMap(t.Spec.Config), CreatedAt: t.CreationTimestamp.Time, Labels: t.Labels,
		Conditions: conditionsToResponse(t.Status.Conditions), Credentials: credentialsToInfo(t.Spec.Credentials),
		Engine: t.Spec.Engine, Hosts: t.Spec.Hosts, Worker: t.Spec.Worker, Generation: t.Generation,
		TeamRef: t.Spec.TeamRef, ProjectRef: t.Spec.ProjectRef, PodSpec: t.Spec.PodSpec, UpdatePolicy: updatePolicyToInfo(t.Spec.UpdatePolicy),
	}
}

func countReferencingAgents(ctx context.Context, k8s client.Client, templates []kubeadpv1alpha1.AgentTemplate) []int {
	counts, byNS := make([]int, len(templates)), map[string]map[string]int{}
	for _, t := range templates {
		if _, ok := byNS[t.Namespace]; ok {
			continue
		}
		m := map[string]int{}
		var list kubeadpv1alpha1.AgentList
		if k8s.List(ctx, &list, client.InNamespace(t.Namespace)) == nil {
			for _, ag := range list.Items {
				if n, ok := ag.Labels[controller.LabelAgentTemplate]; ok {
					m[n]++
				}
			}
		}
		byNS[t.Namespace] = m
	}
	for i, t := range templates {
		counts[i] = byNS[t.Namespace][t.Name]
	}
	return counts
}

// --- Project ---

type ProjectHandler struct {
	ObjectHandler[kubeadpv1alpha1.Project, kubeadpv1alpha1.ProjectList, *kubeadpv1alpha1.Project]
	clusterDomain  string
	workerClientFn func(context.Context, string, string) (*kubeadp.Client, error)
}

func NewProjectHandler(c client.Client, clusterDomain string) *ProjectHandler {
	return &ProjectHandler{
		clusterDomain: clusterDomain,
		ObjectHandler: newObj(c, KindSpec[kubeadpv1alpha1.Project, kubeadpv1alpha1.ProjectList, *kubeadpv1alpha1.Project]{
			Kind:   "Project",
			GetErr: projectGetErr,
			Items:  func(l *kubeadpv1alpha1.ProjectList) []kubeadpv1alpha1.Project { return l.Items },
			ToResp: func(p *kubeadpv1alpha1.Project, _ bool) any { return projectToResponse(p) },
			WrapList: func(items []any, _ int, _ *types.Pagination) any {
				return types.ProjectListResponse{Projects: castSlice[types.ProjectResponse](items)}
			},
			DecodeCreate: func(w http.ResponseWriter, r *http.Request, ns string) (*kubeadpv1alpha1.Project, bool) {
				var req struct {
					Name string `json:"name"`
					kubeadpv1alpha1.ProjectSpec
					Spec *kubeadpv1alpha1.ProjectSpec `json:"spec,omitempty"`
				}
				if !decodeJSON(w, r, &req, "invalid_request") || !requireName(w, req.Name, "invalid_request") {
					return nil, false
				}
				spec := req.ProjectSpec
				if req.Spec != nil {
					spec = *req.Spec
				}
				return &kubeadpv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: ns}, Spec: spec}, true
			},
			DecodeUpdate: func(w http.ResponseWriter, r *http.Request, proj *kubeadpv1alpha1.Project) (func(), bool) {
				var spec kubeadpv1alpha1.ProjectSpec
				if !decodeJSON(w, r, &spec, "invalid_request") {
					return nil, false
				}
				return func() { proj.Spec = spec }, true
			},
			BeforeDelete: func(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string) bool {
				names, ok := referencingAgents(ctx, k8s, w, ns, "Failed to check project references", func(ag *kubeadpv1alpha1.Agent) bool {
					for _, ref := range ag.Spec.Projects {
						if ref.Name == name {
							return true
						}
					}
					return false
				})
				if !ok {
					return false
				}
				if len(names) > 0 {
					refs := make([]string, len(names))
					for i, n := range names {
						refs[i] = "agent/" + n
					}
					writeJSON(w, http.StatusConflict, map[string]any{"error": "project_in_use", "message": fmt.Sprintf("Project %q is still referenced by %v", name, refs), "referencing": refs})
					return false
				}
				return true
			},
		}),
	}
}

func projectGetErr(w http.ResponseWriter, name string, err error) bool {
	if apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Project %q not found", name))
		return true
	}
	return false
}

func projectContextsFor(p *kubeadpv1alpha1.Project) []types.ContextItem {
	return assignContextIds(contextsToItems(projectContexts(p)))
}

func projectToResponse(p *kubeadpv1alpha1.Project) types.ProjectResponse {
	repos := make([]types.ProjectRepoResponse, 0, len(p.Spec.Repos))
	for _, r := range p.Spec.Repos {
		repos = append(repos, types.ProjectRepoResponse{Name: r.Name, URL: redactAddress(r.Git.Repository), DefaultBranch: r.Git.Ref})
	}
	var conds []types.Condition
	for _, c := range p.Status.Conditions {
		conds = append(conds, types.Condition{Type: c.Type, Status: string(c.Status), Reason: c.Reason, Message: c.Message})
	}
	resp := types.ProjectResponse{
		Name: p.Name, Namespace: p.Namespace, Generation: p.Generation, DisplayName: p.Spec.DisplayName, Description: p.Spec.Description,
		Repos: repos, Agents: append([]string{}, p.Status.Agents...), Contexts: projectContextsFor(p),
		Valid: meta.IsStatusConditionTrue(p.Status.Conditions, "Valid"), Spec: p.Spec.DeepCopy(),
		Secrets: append([]kubeadpv1alpha1.ProjectSecretStatus(nil), p.Status.Secrets...), HindsightBank: p.Status.HindsightBank, Conditions: conds,
	}
	if !p.CreationTimestamp.IsZero() {
		t := p.CreationTimestamp.Time
		resp.CreatedAt = &t
	}
	return resp
}

func (h *ProjectHandler) GetContext(w http.ResponseWriter, r *http.Request) {
	ns, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	proj, ok := h.get(w, r, k8s, key)
	if !ok {
		return
	}
	found := findContextByID(projectContextsFor(proj), chi.URLParam(r, "context"))
	if found == nil {
		writeError(w, http.StatusNotFound, "ContextNotFound", "context not found on the project")
		return
	}
	resp, err := resolveContextContent(r.Context(), k8s, ns, *found)
	if err != nil {
		writeK8sError(w, "Failed to read context content", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *ProjectHandler) Branches(w http.ResponseWriter, r *http.Request) {
	ns, name, key := h.key(r)
	repo, k8s := chi.URLParam(r, "repo"), h.getClient(r.Context())
	proj, ok := h.get(w, r, k8s, key)
	if !ok {
		return
	}
	found := false
	for _, pr := range proj.Spec.Repos {
		found = found || pr.Name == repo
	}
	if !found {
		writeError(w, http.StatusNotFound, "repo_not_found", fmt.Sprintf("Repository %q not found in project %q", repo, name))
		return
	}
	agent := findReadyProjectAgent(r.Context(), k8s, ns, proj)
	if agent == nil {
		writeError(w, http.StatusConflict, "no_ready_agent", fmt.Sprintf("No ready agent is attached to project %q to list branches for repository %q", name, repo))
		return
	}
	var wc *kubeadp.Client
	var err error
	if h.workerClientFn != nil {
		wc, err = h.workerClientFn(r.Context(), ns, agent.Name)
	} else {
		wc, _, err = (&AgentWorkerHandler{defaultClient: h.defaultClient, clusterDomain: h.clusterDomain}).resolveAgentClient(r.Context(), ns, agent.Name)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "worker_unavailable", err.Error())
		return
	}
	resp, err := wc.ProjectBranches(r.Context(), controller.WorkerRepository(agent, name, repo))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	if resp.Branches == nil {
		resp.Branches = []string{}
	}
	writeJSON(w, http.StatusOK, types.ProjectBranchesResponse{Branches: resp.Branches, Default: resp.Default})
}

func findReadyProjectAgent(ctx context.Context, k8s client.Client, ns string, proj *kubeadpv1alpha1.Project) *kubeadpv1alpha1.Agent {
	for _, name := range proj.Status.Agents {
		var ag kubeadpv1alpha1.Agent
		if k8s.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &ag) == nil && ag.Status.Ready && ag.Status.URL != "" {
			return &ag
		}
	}
	var list kubeadpv1alpha1.AgentList
	if k8s.List(ctx, &list, client.InNamespace(ns)) != nil {
		return nil
	}
	for i := range list.Items {
		if ag := &list.Items[i]; ag.Status.Ready && ag.Status.URL != "" {
			for _, ref := range ag.Spec.Projects {
				if ref.Name == proj.Name {
					return ag
				}
			}
		}
	}
	return nil
}

// --- A2APolicy (CRUD) ---

type (
	A2APolicyItem struct {
		Name               string                        `json:"name"`
		Namespace          string                        `json:"namespace"`
		Labels             map[string]string             `json:"labels,omitempty"`
		Spec               kubeadpv1alpha1.A2APolicySpec `json:"spec"`
		Ready              bool                          `json:"ready"`
		Generation         int64                         `json:"generation,omitempty"`
		ObservedGeneration int64                         `json:"observedGeneration,omitempty"`
		BundleRevision     int64                         `json:"bundleRevision,omitempty"`
		Error              string                        `json:"error,omitempty"`
		CreatedAt          string                        `json:"createdAt,omitempty"`
		OwnerKind          string                        `json:"ownerKind,omitempty"`
		OwnerName          string                        `json:"ownerName,omitempty"`
	}
	A2APolicyListResponse struct {
		Items []A2APolicyItem `json:"items"`
		Total int             `json:"total"`
	}
	A2APolicyCreateRequest struct {
		Name   string                        `json:"name"`
		Labels map[string]string             `json:"labels,omitempty"`
		Spec   kubeadpv1alpha1.A2APolicySpec `json:"spec"`
	}
	A2APolicyUpdateRequest struct {
		Generation int64                         `json:"generation,omitempty"`
		Labels     map[string]string             `json:"labels,omitempty"`
		Spec       kubeadpv1alpha1.A2APolicySpec `json:"spec"`
	}
	A2APoliciesHandler struct {
		ObjectHandler[kubeadpv1alpha1.A2APolicy, kubeadpv1alpha1.A2APolicyList, *kubeadpv1alpha1.A2APolicy]
	}
)

// NewA2APoliciesHandler refuses edits when authentication is switched off.
func NewA2APoliciesHandler(c client.Client, authEnabled bool) *A2APoliciesHandler {
	return &A2APoliciesHandler{newObj(c, KindSpec[kubeadpv1alpha1.A2APolicy, kubeadpv1alpha1.A2APolicyList, *kubeadpv1alpha1.A2APolicy]{
		Kind: "A2APolicy", SortByName: true,
		RefuseEdit: func(w http.ResponseWriter) bool {
			if !authEnabled {
				http.Error(w, "Editing A2A policies is disabled: the server runs with authentication switched off", http.StatusForbidden)
			}
			return !authEnabled
		},
		Items:  func(l *kubeadpv1alpha1.A2APolicyList) []kubeadpv1alpha1.A2APolicy { return l.Items },
		ToResp: func(p *kubeadpv1alpha1.A2APolicy, _ bool) any { return toA2APolicyItem(*p) },
		WrapList: func(items []any, total int, _ *types.Pagination) any {
			return A2APolicyListResponse{Items: castSlice[A2APolicyItem](items), Total: total}
		},
		DecodeCreate: func(w http.ResponseWriter, r *http.Request, ns string) (*kubeadpv1alpha1.A2APolicy, bool) {
			var req A2APolicyCreateRequest
			if !decodeJSON(w, r, &req, "Invalid request body") || !requireName(w, req.Name, "Invalid request") {
				return nil, false
			}
			return &kubeadpv1alpha1.A2APolicy{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: ns, Labels: req.Labels}, Spec: req.Spec}, true
		},
		DecodeUpdate: func(w http.ResponseWriter, r *http.Request, p *kubeadpv1alpha1.A2APolicy) (func(), bool) {
			var req A2APolicyUpdateRequest
			if !decodeJSON(w, r, &req, "Invalid request body") || checkConflict(w, req.Generation, p.Generation, "A2APolicy") {
				return nil, false
			}
			return func() {
				if req.Labels != nil {
					p.Labels = req.Labels
				}
				p.Spec = req.Spec
			}, true
		},
	})}
}

func toA2APolicyItem(p kubeadpv1alpha1.A2APolicy) A2APolicyItem {
	var createdAt, ownerKind, ownerName string
	if !p.CreationTimestamp.IsZero() {
		createdAt = p.CreationTimestamp.Time.UTC().Format(time.RFC3339)
	}
	if len(p.OwnerReferences) > 0 {
		ownerKind, ownerName = p.OwnerReferences[0].Kind, p.OwnerReferences[0].Name
	}
	return A2APolicyItem{
		Name: p.Name, Namespace: p.Namespace, Labels: p.Labels, Spec: p.Spec,
		Ready: meta.IsStatusConditionTrue(p.Status.Conditions, "Ready"), Generation: p.Generation,
		ObservedGeneration: p.Status.ObservedGeneration, BundleRevision: p.Status.BundleRevision,
		Error: p.Status.Error, CreatedAt: createdAt, OwnerKind: ownerKind, OwnerName: ownerName,
	}
}

// --- KubeadpConfig ---

type ConfigHandler struct {
	ObjectHandler[kubeadpv1alpha1.KubeadpConfig, kubeadpv1alpha1.KubeadpConfigList, *kubeadpv1alpha1.KubeadpConfig]
}

func NewConfigHandler(c client.Client) *ConfigHandler {
	key := client.ObjectKey{Name: "cluster"}
	return &ConfigHandler{newObj(c, KindSpec[kubeadpv1alpha1.KubeadpConfig, kubeadpv1alpha1.KubeadpConfigList, *kubeadpv1alpha1.KubeadpConfig]{
		Kind: "Config", FixedKey: &key, ResourceOutput: true, ExplicitNotFound: true,
		NotFoundDetail: "Create a KubeadpConfig named 'cluster' first",
		ToResp:         func(cfg *kubeadpv1alpha1.KubeadpConfig, _ bool) any { return configToResponse(cfg) },
		DecodeUpdate: func(w http.ResponseWriter, r *http.Request, existing *kubeadpv1alpha1.KubeadpConfig) (func(), bool) {
			var submitted kubeadpv1alpha1.KubeadpConfig
			if !decodeBody(w, r, &submitted, false) {
				return nil, false
			}
			return func() { existing.Spec = submitted.Spec }, true
		},
	})}
}

func configToResponse(cfg *kubeadpv1alpha1.KubeadpConfig) *types.ConfigResponse {
	resp := &types.ConfigResponse{
		Name: cfg.Name, CreatedAt: cfg.CreationTimestamp.Time, Labels: cfg.Labels,
		WorkerDefaults: cfg.Spec.WorkerDefaults, JobDefaults: cfg.Spec.JobDefaults, Generation: cfg.Generation, RawSpec: &cfg.Spec,
	}
	if si := cfg.Spec.SystemImage; si != nil {
		resp.SystemImage = &types.SystemImageConfig{Image: si.Image, ImagePullPolicy: string(si.ImagePullPolicy)}
	}
	if cl := cfg.Spec.Cleanup; cl != nil {
		resp.Cleanup = &types.CleanupConfig{TTLSecondsAfterFinished: cl.TTLSecondsAfterFinished, MaxRetainedJobs: cl.MaxRetainedJobs}
	}
	if px := cfg.Spec.Proxy; px != nil {
		resp.Proxy = &types.ProxyConfigInfo{HttpProxy: px.HttpProxy, HttpsProxy: px.HttpsProxy, NoProxy: px.NoProxy}
	}
	return resp
}
