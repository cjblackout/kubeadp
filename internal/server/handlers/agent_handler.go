// Copyright Contributors to the kubeadp project

package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/features"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// ClientContextKey is the context key for the impersonated Kubernetes client.
// It is used by the impersonation middleware in the server package to store
// the per-request client, and by all handlers to retrieve it.
type ClientContextKey struct{}

// ClientsetContextKey is the context key for the impersonated Kubernetes clientset.
// Used by handlers that need clientset operations (e.g., pod logs) with user RBAC.
type ClientsetContextKey struct{}

// AgentHandler handles agent-related HTTP requests
type AgentHandler struct {
	defaultClient    client.Client
	defaultClientset kubernetes.Interface
}

// NewAgentHandler creates a new AgentHandler
func NewAgentHandler(c client.Client) *AgentHandler {
	return &AgentHandler{defaultClient: c}
}

// NewAgentHandlerWithClientset creates a new AgentHandler with a Kubernetes clientset for pod logs.
func NewAgentHandlerWithClientset(c client.Client, cs kubernetes.Interface) *AgentHandler {
	return &AgentHandler{defaultClient: c, defaultClientset: cs}
}

func (h *AgentHandler) getClient(ctx context.Context) client.Client {
	return clientFromContext(ctx, h.defaultClient)
}

// ListAll returns all agents across all namespaces with filtering and pagination
func (h *AgentHandler) ListAll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var agentList kubeadpv1alpha1.AgentList
	listOpts := BuildListOptions("", filterOpts) // empty namespace = all namespaces

	if err := k8sClient.List(ctx, &agentList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list agents", err)
		return
	}

	// Filter by name (in-memory)
	var filteredItems []kubeadpv1alpha1.Agent
	for _, agent := range agentList.Items {
		if MatchesNameFilter(agent.Name, filterOpts.Name) {
			filteredItems = append(filteredItems, agent)
		}
	}

	// Sort by CreationTimestamp
	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)

	// Apply pagination bounds
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)

	paginatedItems := filteredItems[start:end]
	hasMore := end < totalCount

	response := types.AgentListResponse{
		Agents: make([]types.AgentResponse, 0, len(paginatedItems)),
		Total:  totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    hasMore,
		},
	}

	for _, agent := range paginatedItems {
		response.Agents = append(response.Agents, agentToResponse(&agent))
	}
	populateAgentCounts(ctx, k8sClient, "", response.Agents)

	writeJSON(w, http.StatusOK, response)
}

// List returns all agents in a namespace with filtering and pagination
func (h *AgentHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var agentList kubeadpv1alpha1.AgentList
	listOpts := BuildListOptions(namespace, filterOpts)

	if err := k8sClient.List(ctx, &agentList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list agents", err)
		return
	}

	// Filter by name (in-memory)
	var filteredItems []kubeadpv1alpha1.Agent
	for _, agent := range agentList.Items {
		if MatchesNameFilter(agent.Name, filterOpts.Name) {
			filteredItems = append(filteredItems, agent)
		}
	}

	// Sort by CreationTimestamp
	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)

	// Apply pagination bounds
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)

	paginatedItems := filteredItems[start:end]
	hasMore := end < totalCount

	response := types.AgentListResponse{
		Agents: make([]types.AgentResponse, 0, len(paginatedItems)),
		Total:  totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    hasMore,
		},
	}

	for _, agent := range paginatedItems {
		response.Agents = append(response.Agents, agentToResponse(&agent))
	}
	populateAgentCounts(ctx, k8sClient, namespace, response.Agents)

	writeJSON(w, http.StatusOK, response)
}

// populateAgentCounts fills RunningJobs and SessionsCount for each agent using
// at most two list calls (one for Jobs, one for AgentSessions). If either list
// fails (for example due to RBAC restrictions), the corresponding field is left nil.
func populateAgentCounts(ctx context.Context, k8sClient client.Client, namespace string, agents []types.AgentResponse) {
	if len(agents) == 0 {
		return
	}

	var listOpts []client.ListOption
	if namespace != "" {
		listOpts = append(listOpts, client.InNamespace(namespace))
	}

	var jobList kubeadpv1alpha1.JobList
	jobsOK := k8sClient.List(ctx, &jobList, listOpts...) == nil
	runningByAgent := make(map[string]int)
	if jobsOK {
		for i := range jobList.Items {
			j := &jobList.Items[i]
			if j.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
				continue
			}
			agentName := ""
			if j.Spec.AgentRef != nil && j.Spec.AgentRef.Name != "" {
				agentName = j.Spec.AgentRef.Name
			} else if lbl := j.Labels[controller.AgentLabelKey]; lbl != "" {
				agentName = lbl
			}
			if agentName == "" {
				continue
			}
			runningByAgent[j.Namespace+"/"+agentName]++
		}
	}

	var sessionList kubeadpv1alpha1.AgentSessionList
	sessionsOK := k8sClient.List(ctx, &sessionList, listOpts...) == nil
	sessionsByAgent := make(map[string]int)
	if sessionsOK {
		for i := range sessionList.Items {
			s := &sessionList.Items[i]
			if s.Spec.AgentRef.Name == "" {
				continue
			}
			sessionsByAgent[s.Namespace+"/"+s.Spec.AgentRef.Name]++
		}
	}

	for i := range agents {
		key := agents[i].Namespace + "/" + agents[i].Name
		if jobsOK {
			c := runningByAgent[key]
			agents[i].RunningJobs = &c
		}
		if sessionsOK {
			c := sessionsByAgent[key]
			agents[i].SessionsCount = &c
		}
	}
}

// Get returns a specific agent
func (h *AgentHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &agent); err != nil {
		writeError(w, http.StatusNotFound, "Agent not found", err.Error())
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &agent, agentToResponse(&agent))
}

// agentToResponse converts an Agent CRD to an API response
func agentToResponse(agent *kubeadpv1alpha1.Agent) types.AgentResponse {
	resp := types.AgentResponse{
		Name:             agent.Name,
		Namespace:        agent.Namespace,
		Profile:          agent.Spec.Profile,
		Projects:         agent.Spec.Projects,
		KubeadpImage:     agent.Spec.KubeadpImage,
		AgentImage:       agent.Spec.AgentImage,
		WorkspaceDir:     agent.Spec.WorkspaceDir,
		ContextsCount:    len(agent.Spec.Contexts),
		CredentialsCount: len(agent.Spec.Credentials),
		CreatedAt:        agent.CreationTimestamp.Time,
		Labels:           agent.Labels,
		ResourceVersion:  agent.ResourceVersion,
		Generation:       agent.Generation,
		Access:           agent.Spec.Access,
		AccessStatus:     agent.Status.Access,
		PodSpec:          agent.Spec.PodSpec,
	}

	if agent.Spec.TemplateRef != nil {
		resp.TemplateRef = &types.AgentReference{Name: agent.Spec.TemplateRef.Name}
	}
	if agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != "" {
		resp.TeamRef = &types.AgentReference{Name: agent.Spec.TeamRef.Name}
	}

	if agent.Spec.MaxConcurrentJobs != nil {
		resp.MaxConcurrentJobs = agent.Spec.MaxConcurrentJobs
	}

	if agent.Spec.Quota != nil {
		resp.Quota = &types.QuotaInfo{
			MaxJobStarts:  agent.Spec.Quota.MaxJobStarts,
			WindowSeconds: agent.Spec.Quota.WindowSeconds,
		}
	}
	if agent.Spec.Standby != nil {
		resp.Standby = &types.StandbyInfo{
			IdleTimeout: agent.Spec.Standby.IdleTimeout.Duration.String(),
		}
	}

	// Populate share status
	if agent.Spec.Share != nil {
		shareInfo := &types.ShareStatusInfo{
			Enabled:    agent.Spec.Share.Enabled,
			AllowedIPs: agent.Spec.Share.AllowedIPs,
		}
		if agent.Spec.Share.ExpiresAt != nil {
			t := agent.Spec.Share.ExpiresAt.Time
			shareInfo.ExpiresAt = &t
		}
		if agent.Status.Share != nil {
			shareInfo.Active = agent.Status.Share.Active
			shareInfo.SecretName = agent.Status.Share.SecretName
			shareInfo.URL = agent.Status.Share.URL
		}
		resp.Share = shareInfo
	}

	resp.Persistence = agent.Spec.Persistence

	resp.Conditions = conditionsToResponse(agent.Status.Conditions)

	// Always populate server status (Agent is always a running instance)
	serverStatus := &types.ServerStatusInfo{
		DeploymentName: agent.Status.DeploymentName,
		ServiceName:    agent.Status.ServiceName,
		URL:            agent.Status.URL,
		Ready:          agent.Status.Ready,
		Port:           controller.GetServerPort(agent),
		Suspended:      agent.Status.Suspended,
	}
	if agent.Status.IdleSince != nil {
		t := agent.Status.IdleSince.Time
		serverStatus.IdleSince = &t
	}
	resp.ServerStatus = serverStatus

	resp.Credentials = credentialsToInfo(agent.Spec.Credentials)
	resp.Contexts = contextsToItems(agent.Spec.Contexts)
	resp.SkillsCount = len(agent.Spec.Skills)
	resp.Skills = skillsToInfo(agent.Spec.Skills)
	resp.PluginsCount = len(agent.Spec.Plugins)
	resp.Plugins = pluginsToInfo(agent.Spec.Plugins)
	resp.Config = rawExtensionToMap(agent.Spec.Config)
	if agent.Spec.Engine != nil && *agent.Spec.Engine != "" {
		resp.Engine = agent.Spec.Engine
		resp.EngineSource = "spec"
	} else if agent.Status.Engine != "" {
		e := agent.Status.Engine
		resp.Engine = &e
		resp.EngineSource = "default"
	} else {
		e := controller.ResolveEffectiveEngine(agent, nil, nil)
		resp.Engine = &e
		resp.EngineSource = "default"
	}
	resp.Role = roleOrNil(agent.Spec.Role)
	resp.Worker = agent.Spec.Worker
	resp.WorkerStatus = agent.Status.Worker
	resp.Orchestrator = agent.Spec.Orchestrator
	resp.OrchestratorStatus = agent.Status.Orchestrator
	if agent.Status.Quota != nil || (agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil) {
		qs := &types.AgentQuotaSummary{Enforcement: kubeadpv1alpha1.QuotaEnforcementOff}
		if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
			qs.Enforcement = agent.Spec.Quota.Provider.Enforcement
			if qs.Enforcement == "" {
				qs.Enforcement = kubeadpv1alpha1.QuotaEnforcementWarn
			}
		}
		if agent.Status.Quota != nil {
			if agent.Status.Quota.Enforcement != "" {
				qs.Enforcement = agent.Status.Quota.Enforcement
			}
			v := agent.Status.Quota.CanUsePercent
			qs.CanUsePercent = &v
			if agent.Status.Quota.LastDecision != nil && agent.Status.Quota.LastDecision.WouldDeny {
				qs.Violation = true
			}
		}
		resp.QuotaStatus = qs
	}

	if agent.Spec.WebTerminal != nil {
		resp.WebTerminal = &types.WebTerminalConfig{
			Enabled: agent.Spec.WebTerminal.Enabled,
			Port:    agent.Spec.WebTerminal.Port,
		}
	}
	resp.Features = features.Compute(features.ScopeInput{Agent: agent})
	return resp
}

// rawExtensionToMap converts a runtime.RawExtension to a map for clean JSON serialization.
// runtime.RawExtension serializes as {"Raw":"base64..."} by default; this extracts
// the actual JSON object so the API returns inline key-value pairs.
func rawExtensionToMap(raw *runtime.RawExtension) map[string]interface{} {
	if raw == nil || len(raw.Raw) == 0 {
		return nil
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw.Raw, &m); err != nil {
		return nil
	}
	return m
}

// pluginsToInfo converts CRD PluginSpec slice to API PluginInfo slice.
func pluginsToInfo(plugins []kubeadpv1alpha1.PluginSpec) []types.PluginInfo {
	if len(plugins) == 0 {
		return nil
	}
	result := make([]types.PluginInfo, 0, len(plugins))
	for _, p := range plugins {
		info := types.PluginInfo{
			Name:    p.Name,
			Target:  string(p.Target),
			Options: rawExtensionToMap(p.Options),
		}
		result = append(result, info)
	}
	return result
}

// Create creates a new agent
func (h *AgentHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var req types.CreateAgentRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "Name is required", "")
		return
	}
	if req.TeamRef == nil || req.TeamRef.Name == "" {
		writeError(w, http.StatusBadRequest, "teamRef.name is required", "")
		return
	}
	// workspaceDir is required only when no template is referenced,
	// since it can be inherited from the template.
	if req.TemplateRef == nil {
		if req.WorkspaceDir == "" {
			writeError(w, http.StatusBadRequest, "WorkspaceDir is required when no template is specified", "")
			return
		}
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: namespace,
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Profile:           req.Profile,
			TeamRef:           req.TeamRef,
			WorkspaceDir:      req.WorkspaceDir,
			AgentImage:        req.AgentImage,
			KubeadpImage:      req.KubeadpImage,
			MaxConcurrentJobs: req.MaxConcurrentJobs,
			Access:            normalizeAccessSpec(req.Access),
		},
	}

	if req.TemplateRef != nil {
		agent.Spec.TemplateRef = &kubeadpv1alpha1.AgentTemplateReference{
			Name: req.TemplateRef.Name,
		}
	}

	if req.Standby != nil {
		d, err := time.ParseDuration(req.Standby.IdleTimeout)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid standby.idleTimeout format", "expected a positive Go duration (e.g. 30m, 1h)")
			return
		}
		agent.Spec.Standby = &kubeadpv1alpha1.StandbyConfig{
			IdleTimeout: metav1.Duration{Duration: d},
		}
	}

	agent.Spec.Persistence = req.Persistence

	if req.Port != nil {
		agent.Spec.Port = *req.Port
	}

	if req.Proxy != nil {
		agent.Spec.Proxy = &kubeadpv1alpha1.ProxyConfig{
			HttpProxy:  req.Proxy.HttpProxy,
			HttpsProxy: req.Proxy.HttpsProxy,
			NoProxy:    req.Proxy.NoProxy,
		}
	}

	if len(req.Skills) > 0 {
		agent.Spec.Skills = req.Skills
	}
	if len(req.Plugins) > 0 {
		agent.Spec.Plugins = req.Plugins
	}

	if req.Engine != nil {
		agent.Spec.Engine = req.Engine
	}
	if req.Role != nil {
		agent.Spec.Role = *req.Role
	}
	if req.Worker != nil {
		agent.Spec.Worker = req.Worker
	}
	if req.Orchestrator != nil {
		agent.Spec.Orchestrator = req.Orchestrator
	}
	if req.PodSpec != nil {
		agent.Spec.PodSpec = req.PodSpec
	}

	if err := k8sClient.Create(ctx, agent); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, "Agent already exists", err.Error())
			return
		}
		writeK8sError(w, "Failed to create agent", err)
		return
	}

	writeJSON(w, http.StatusCreated, agentToResponse(agent))
}

// Delete deletes an agent
func (h *AgentHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get agent", err)
		return
	}

	if err := k8sClient.Delete(ctx, &agent); err != nil {
		writeK8sError(w, "Failed to delete agent", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Update replaces the Agent spec from a YAML body.
func (h *AgentHandler) Update(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Failed to read request body", err.Error())
		return
	}

	var submitted kubeadpv1alpha1.Agent
	if err := yaml.Unmarshal(body, &submitted); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid YAML", err.Error())
		return
	}

	var existing kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &existing); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get agent", err)
		return
	}

	if submitted.Generation > 0 && submitted.Generation != existing.Generation {
		writeError(w, http.StatusConflict, "Conflict", "This agent was modified by someone else. Reload and try again.")
		return
	}

	if submitted.Spec.Role != "" && submitted.Spec.Role != existing.Spec.Role {
		writeError(w, http.StatusConflict, "role is immutable", fmt.Sprintf("Cannot change agent role from %q to %q", existing.Spec.Role, submitted.Spec.Role))
		return
	}

	var flat struct {
		Projects *[]kubeadpv1alpha1.ProjectReference `json:"projects"`
	}
	if err := json.Unmarshal(body, &flat); err == nil && flat.Projects != nil && len(submitted.Spec.Projects) == 0 && submitted.Spec.WorkspaceDir == "" && submitted.Spec.Role == "" {
		existing.Spec.Projects = *flat.Projects
		if err := k8sClient.Update(ctx, &existing); err != nil {
			writeK8sError(w, "Failed to update agent", err)
			return
		}
		writeResourceOutput(w, r, http.StatusOK, &existing, agentToResponse(&existing))
		return
	}

	existing.Spec = submitted.Spec
	if err := k8sClient.Update(ctx, &existing); err != nil {
		writeK8sError(w, "Failed to update agent", err)
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &existing, agentToResponse(&existing))
}

// UpdateAccess updates an Agent's access configuration with optimistic concurrency control.
func (h *AgentHandler) UpdateAccess(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req types.UpdateAccessRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if req.Generation == nil {
		writeError(w, http.StatusBadRequest, "Missing generation", "The current generation is required to update access.")
		return
	}

	var existing kubeadpv1alpha1.Agent
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &existing); err != nil {
			return err
		}
		if existing.Generation != *req.Generation {
			return errGenerationConflict
		}
		existing.Spec.Access = normalizeAccessSpec(req.Access)
		return k8sClient.Update(ctx, &existing)
	})
	if err != nil {
		if errors.Is(err, errGenerationConflict) {
			writeError(w, http.StatusConflict, "Conflict", "This agent was modified by someone else. Reload and try again.")
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to update agent access", err)
		return
	}
	writeJSON(w, http.StatusOK, agentToResponse(&existing))
}

// Suspend scales the server deployment to 0 replicas.
func (h *AgentHandler) Suspend(w http.ResponseWriter, r *http.Request) {
	h.setSuspendState(w, r, true)
}

// Resume scales the server deployment back to 1 replica.
func (h *AgentHandler) Resume(w http.ResponseWriter, r *http.Request) {
	h.setSuspendState(w, r, false)
}

// GetShare returns the share token and configuration for an agent.
// GET /namespaces/{namespace}/agents/{name}/share
func (h *AgentHandler) GetShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &agent); err != nil {
		writeError(w, http.StatusNotFound, "Agent not found", err.Error())
		return
	}

	resp := types.ShareTokenResponse{
		Enabled: agent.Spec.Share != nil && agent.Spec.Share.Enabled,
	}

	if agent.Spec.Share != nil {
		resp.AllowedIPs = agent.Spec.Share.AllowedIPs
		if agent.Spec.Share.ExpiresAt != nil {
			t := agent.Spec.Share.ExpiresAt.Time
			resp.ExpiresAt = &t
		}
	}

	if resp.Enabled && agent.Status.Share != nil {
		resp.Active = agent.Status.Share.Active
	}

	// Read the token from the Secret (using server's default client to bypass user RBAC)
	if agent.Status.Share != nil && agent.Status.Share.SecretName != "" {
		var secret corev1.Secret
		if err := h.defaultClient.Get(ctx, client.ObjectKey{
			Namespace: namespace,
			Name:      agent.Status.Share.SecretName,
		}, &secret); err == nil {
			if token, ok := secret.Data[controller.ShareTokenKey]; ok {
				resp.Token = string(token)
				resp.Path = fmt.Sprintf("/s/%s", string(token))
			}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// UpdateShare enables or updates the share configuration for an agent.
// POST /namespaces/{namespace}/agents/{name}/share
func (h *AgentHandler) UpdateShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via agents/share subresource by authzMiddleware; use server client
	// so callers with only agents/share do not need full update on agents.
	k8sClient := h.defaultClient

	var req types.UpdateShareRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get agent", err)
		return
	}

	for _, entry := range req.AllowedIPs {
		if _, _, err := net.ParseCIDR(entry); err != nil && net.ParseIP(entry) == nil {
			writeError(w, http.StatusBadRequest, "Invalid allowedIPs entry", fmt.Sprintf("%q is not a valid IP address or CIDR", entry))
			return
		}
	}

	shareConfig := &kubeadpv1alpha1.ShareConfig{
		Enabled:    req.Enabled,
		AllowedIPs: req.AllowedIPs,
	}

	if req.ExpiresIn != "" {
		d, err := time.ParseDuration(req.ExpiresIn)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid expiresIn format", "expected a positive Go duration (e.g. 1h, 24h)")
			return
		}
		expiresAt := metav1.NewTime(time.Now().Add(d))
		shareConfig.ExpiresAt = &expiresAt
	}

	agent.Spec.Share = shareConfig
	if err := k8sClient.Update(ctx, &agent); err != nil {
		writeK8sError(w, "Failed to update agent share config", err)
		return
	}

	writeJSON(w, http.StatusOK, agentToResponse(&agent))
}

// DeleteShare disables the share link for an agent.
// DELETE /namespaces/{namespace}/agents/{name}/share
func (h *AgentHandler) DeleteShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via agents/share subresource by authzMiddleware; use server client
	// so callers with only agents/share do not need full update on agents.
	k8sClient := h.defaultClient

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get agent", err)
		return
	}

	agent.Spec.Share = nil
	if err := k8sClient.Update(ctx, &agent); err != nil {
		writeK8sError(w, "Failed to disable share", err)
		return
	}

	writeJSON(w, http.StatusOK, agentToResponse(&agent))
}

func (h *AgentHandler) setSuspendState(w http.ResponseWriter, r *http.Request, suspend bool) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get Agent", err)
		return
	}

	// Reject suspend if there are active jobs (Running, Queued, Pending)
	if suspend {
		var jobList kubeadpv1alpha1.JobList
		if err := k8sClient.List(ctx, &jobList,
			client.InNamespace(namespace),
			client.MatchingLabels{controller.AgentLabelKey: name},
		); err != nil {
			writeK8sError(w, "Failed to list jobs", err)
			return
		}
		for i := range jobList.Items {
			phase := jobList.Items[i].Status.Phase
			if phase == kubeadpv1alpha1.JobPhaseRunning ||
				phase == kubeadpv1alpha1.JobPhasePending ||
				phase == "" {
				writeError(w, http.StatusConflict, "Cannot suspend agent", "Agent has active jobs")
				return
			}
		}
	}

	agent.Spec.Suspend = suspend
	if err := k8sClient.Update(ctx, &agent); err != nil {
		writeK8sError(w, "Failed to update Agent", err)
		return
	}

	resp := agentToResponse(&agent)
	// Optimistically reflect the spec change in the response since the
	// controller has not reconciled the status yet.
	if resp.ServerStatus != nil {
		resp.ServerStatus.Suspended = suspend
		if suspend {
			resp.ServerStatus.Ready = false
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// ListPods handles GET /api/v1/namespaces/{namespace}/agents/{name}/pods.
func (h *AgentHandler) ListPods(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Agent not found", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "Failed to get agent", err.Error())
		return
	}

	var podList corev1.PodList
	if err := k8sClient.List(ctx, &podList, client.InNamespace(ns), client.MatchingLabels{controller.AgentLabelKey: name}); err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to list agent pods", err.Error())
		return
	}

	pods := make([]types.AgentPodResponse, 0, len(podList.Items))
	for i := range podList.Items {
		pod := &podList.Items[i]
		containers := make([]string, 0, len(pod.Spec.Containers))
		for _, c := range pod.Spec.Containers {
			containers = append(containers, c.Name)
		}
		var restarts int32
		ready := false
		for _, cs := range pod.Status.ContainerStatuses {
			restarts += cs.RestartCount
			if cs.Ready {
				ready = true
			}
		}
		pods = append(pods, types.AgentPodResponse{
			Name:       pod.Name,
			Phase:      string(pod.Status.Phase),
			Containers: containers,
			Ready:      ready,
			Restarts:   restarts,
		})
	}

	writeJSON(w, http.StatusOK, types.AgentPodListResponse{Pods: pods})
}

// GetPodLogs handles GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs.
func (h *AgentHandler) GetPodLogs(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	podName := chi.URLParam(r, "pod")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var pod corev1.Pod
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: podName}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Pod not found", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "Failed to get pod", err.Error())
		return
	}
	if pod.Labels[controller.AgentLabelKey] != name {
		writeError(w, http.StatusNotFound, "Pod not found", fmt.Sprintf("Pod %q does not belong to agent %q", podName, name))
		return
	}

	clientset := clientsetFromContext(ctx, h.defaultClientset)
	if clientset == nil {
		writeError(w, http.StatusInternalServerError, "Clientset not configured", "")
		return
	}

	container := r.URL.Query().Get("container")
	follow := r.URL.Query().Get("follow") == "true"
	var tailLines *int64
	if tailStr := r.URL.Query().Get("tail"); tailStr != "" {
		if n, err := strconv.ParseInt(tailStr, 10, 64); err == nil && n > 0 {
			tailLines = &n
		}
	}

	logOptions := &corev1.PodLogOptions{
		Container: container,
		Follow:    follow,
		TailLines: tailLines,
	}

	stream, err := clientset.CoreV1().Pods(ns).GetLogs(podName, logOptions).Stream(ctx)
	if err != nil && container != "" {
		logOptions.Container = ""
		stream, err = clientset.CoreV1().Pods(ns).GetLogs(podName, logOptions).Stream(ctx)
	}
	if err != nil {
		if apierrors.IsForbidden(err) {
			writeError(w, http.StatusForbidden, "Forbidden", err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, "Failed to get logs", err.Error())
		return
	}
	defer func() { _ = stream.Close() }()

	if !follow {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, stream)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming not supported", "")
		return
	}

	reader := bufio.NewReader(stream)
	for {
		select {
		case <-ctx.Done():
			return
		default:
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				content := strings.TrimRight(string(line), "\r\n")
				writeSSEEvent(w, flusher, types.LogEvent{
					Type:    "log",
					Content: &content,
				})
			}
			if readErr != nil {
				if readErr == io.EOF {
					writeSSEEvent(w, flusher, types.LogEvent{Type: "done"})
				} else {
					writeSSEEvent(w, flusher, types.LogEvent{Type: "error", Message: readErr.Error()})
				}
				return
			}
		}
	}
}
