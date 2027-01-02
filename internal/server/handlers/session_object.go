// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// AgentSessionHandler handles AgentSession-related HTTP requests. It is a run
// kind plugged into the generic ObjectHandler: Get is served by the shared
// engine (with the session's own not-found text and YAML output), while the
// list, create, update-access, delete, worker and share paths carry session
// behaviour.
type AgentSessionHandler struct {
	ObjectHandler[kubeadpv1alpha1.AgentSession, *kubeadpv1alpha1.AgentSession, types.AgentSessionResponse]
	defaultClientset kubernetes.Interface
	clusterDomain    string
}

// sessionKind is the session-specific contract for the generic ObjectHandler.
type sessionKind struct{}

func (sessionKind) KindName() string        { return "AgentSession" }
func (sessionKind) UseResourceOutput() bool { return true }
func (sessionKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{Get: "Failed to get session", Create: "Failed to create session", Delete: "Failed to delete session"}
}
func (sessionKind) WriteNotFound(w http.ResponseWriter, op string, _ string, err error) bool {
	if op == "get" && apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "AgentSession not found", "")
		return true
	}
	return false
}
func (sessionKind) PatchKind() string { return "AgentSession" }
func (sessionKind) ValidateUpdate(w http.ResponseWriter, r *http.Request, c client.Client, s *kubeadpv1alpha1.AgentSession) bool {
	return validateAgentSessionProject(w, r, c, s)
}
func (sessionKind) ToResp(s *kubeadpv1alpha1.AgentSession, _ bool) types.AgentSessionResponse {
	return agentSessionToResponse(s)
}

// NewAgentSessionHandler creates a new AgentSessionHandler
func NewAgentSessionHandler(c client.Client, clientset kubernetes.Interface, clusterDomain string) *AgentSessionHandler {
	h := &AgentSessionHandler{defaultClientset: clientset, clusterDomain: clusterDomain}
	h.ObjectHandler = newObjectHandler(c, sessionKind{})
	return h
}

func (h *AgentSessionHandler) getClient(r *http.Request) client.Client {
	return clientFromContext(r.Context(), h.defaultClient)
}

// ListAll returns all AgentSessions across all namespaces
func (h *AgentSessionHandler) ListAll(w http.ResponseWriter, r *http.Request) {
	h.listSessions(w, r, "")
}

// List returns AgentSessions in a namespace
func (h *AgentSessionHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	h.listSessions(w, r, namespace)
}

func (h *AgentSessionHandler) listSessions(w http.ResponseWriter, r *http.Request, namespace string) {
	ctx := r.Context()
	k8sClient := h.getClient(r)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var sessionList kubeadpv1alpha1.AgentSessionList
	listOpts := BuildListOptions(namespace, filterOpts)
	if err := k8sClient.List(ctx, &sessionList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list sessions", err)
		return
	}

	var filteredItems []kubeadpv1alpha1.AgentSession
	for _, s := range sessionList.Items {
		dn := s.Spec.DisplayName
		if dn == "" {
			dn = s.Labels["kubeadp.io/session-name"]
		}
		if !MatchesResourceNameFilter(s.Name, dn, filterOpts.Name) {
			continue
		}
		filteredItems = append(filteredItems, s)
	}

	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)
	paginatedItems := filteredItems[start:end]

	responses := make([]types.AgentSessionResponse, len(paginatedItems))
	for i, s := range paginatedItems {
		responses[i] = agentSessionToResponse(&s)
	}

	writeJSON(w, http.StatusOK, types.AgentSessionListResponse{
		Sessions: responses,
		Total:    totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    end < totalCount,
		},
	})
}

// Create creates a new AgentSession
func (h *AgentSessionHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	var req types.CreateAgentSessionRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	if req.Name == "" && req.DisplayName == "" {
		writeError(w, http.StatusBadRequest, "Name or displayName is required", "")
		return
	}
	if req.AgentName == "" {
		writeError(w, http.StatusBadRequest, "Missing agentName", "agentName is required")
		return
	}
	if req.DisplayName != "" {
		if err := validateDisplayName(req.DisplayName); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
			return
		}
	}

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: req.AgentName}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("Agent %q not found", req.AgentName), "")
			return
		}
		writeK8sError(w, "Failed to get agent", err)
		return
	}
	if agent.Namespace != namespace {
		writeError(w, http.StatusNotFound, fmt.Sprintf("Agent %q not found", req.AgentName), "")
		return
	}
	if !agent.HostsSessions() {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("Agent %s does not host sessions", req.AgentName), "")
		return
	}
	spec, err := buildSessionSpec(&req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if !resolveSessionProject(ctx, k8sClient, w, &agent, namespace, spec, false) {
		return
	}
	if !requireModel(w, spec.Model) {
		return
	}

	// The engine is always the Agent's resolved engine; it is not settable on
	// a session and is refused in the request body (strict decode).
	// The object Name is either the explicit name or, when a display name is
	// given and no name, derived from the display name once, here in the server.
	// An explicitly named request keeps its name; a name is never silently
	// changed when the intended object already exists (the Create below answers
	// 409 with a clear message instead).
	resourceName := req.Name
	if resourceName == "" {
		computed, err := computeResourceName(req.DisplayName, req.AgentName)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
			return
		}
		resourceName = computed
	}
	const sessionNameLabelKey = "kubeadp.io/session-name"
	var existingSessions kubeadpv1alpha1.AgentSessionList
	if err := k8sClient.List(ctx, &existingSessions, client.InNamespace(namespace)); err != nil {
		writeK8sError(w, "Failed to list existing sessions", err)
		return
	}

	taken := make(map[string]bool, len(existingSessions.Items))
	for i := range existingSessions.Items {
		s := &existingSessions.Items[i]
		taken[s.Name] = true
		if s.Spec.AgentRef.Name == req.AgentName {
			dn := s.Spec.DisplayName
			if dn == "" {
				dn = s.Labels[sessionNameLabelKey]
			}
			if dn == "" {
				dn = s.Name
			}
			if req.Name == "" && dn == req.DisplayName {
				writeError(w, http.StatusConflict, "Session already exists", fmt.Sprintf("Session %q already exists on agent %q", req.DisplayName, req.AgentName))
				return
			}
		}
	}
	if taken[resourceName] {
		writeError(w, http.StatusConflict, "Session already exists", fmt.Sprintf("Session %q already exists", resourceName))
		return
	}

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      resourceName,
			Namespace: namespace,
		},
		Spec: *spec,
	}
	session.Spec.DisplayName = req.DisplayName

	if err := k8sClient.Create(ctx, session); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, "Session already exists", err.Error())
			return
		}
		writeK8sError(w, "Failed to create session", err)
		return
	}

	writeJSON(w, http.StatusCreated, agentSessionToResponse(session))
}

// buildSessionSpec merges the short create fields into the optional complete
// spec. A short field takes precedence over the same field in the spec; a
// request that sets both to different values is refused.
func buildSessionSpec(req *types.CreateAgentSessionRequest) (*kubeadpv1alpha1.AgentSessionSpec, error) {
	spec := &kubeadpv1alpha1.AgentSessionSpec{}
	if req.Spec != nil {
		*spec = *req.Spec
	}
	conflict := func(short, field string) error {
		return fmt.Errorf("%s conflicts with spec.%s", short, field)
	}
	if spec.AgentRef.Name != "" && spec.AgentRef.Name != req.AgentName {
		return nil, conflict("agentName", "agentRef.name")
	}
	spec.AgentRef.Name = req.AgentName
	if req.Project != "" {
		if spec.Project != "" && spec.Project != req.Project {
			return nil, conflict("project", "project")
		}
		spec.Project = req.Project
	}
	if req.Repository != "" {
		if spec.Repository != "" && spec.Repository != req.Repository {
			return nil, conflict("repository", "repository")
		}
		spec.Repository = req.Repository
	}
	if req.BaseBranch != "" {
		if spec.BaseBranch != "" && spec.BaseBranch != req.BaseBranch {
			return nil, conflict("baseBranch", "baseBranch")
		}
		spec.BaseBranch = req.BaseBranch
	}
	if req.Model != "" {
		if spec.Model != "" && spec.Model != req.Model {
			return nil, conflict("model", "model")
		}
		spec.Model = req.Model
	}
	if req.Sandbox != nil && spec.Sandbox != nil && *req.Sandbox != *spec.Sandbox {
		return nil, conflict("sandbox", "sandbox")
	}
	if req.Sandbox != nil {
		spec.Sandbox = req.Sandbox
	}
	if req.RepoURL != "" || req.RepoRef != "" {
		if spec.Repo == nil {
			spec.Repo = &kubeadpv1alpha1.SessionRepo{}
		}
		if req.RepoURL != "" {
			if spec.Repo.URL != "" && spec.Repo.URL != req.RepoURL {
				return nil, conflict("repoURL", "repo.url")
			}
			spec.Repo.URL = req.RepoURL
		}
		if req.RepoRef != "" {
			if spec.Repo.Ref != "" && spec.Repo.Ref != req.RepoRef {
				return nil, conflict("repoRef", "repo.ref")
			}
			spec.Repo.Ref = req.RepoRef
		}
	}
	if req.InstructionsName != "" || req.InstructionsKey != "" {
		if spec.Instructions == nil {
			spec.Instructions = &corev1.ConfigMapKeySelector{}
		}
		if req.InstructionsName != "" {
			if spec.Instructions.Name != "" && spec.Instructions.Name != req.InstructionsName {
				return nil, conflict("instructionsName", "instructions.name")
			}
			spec.Instructions.Name = req.InstructionsName
		}
		if req.InstructionsKey != "" {
			if spec.Instructions.Key != "" && spec.Instructions.Key != req.InstructionsKey {
				return nil, conflict("instructionsKey", "instructions.key")
			}
			spec.Instructions.Key = req.InstructionsKey
		}
	}
	if req.Access != nil {
		normalized := normalizeAccessSpec(req.Access)
		if spec.Access != nil && !accessSpecsEqual(spec.Access, normalized) {
			return nil, conflict("access", "access")
		}
		spec.Access = normalized
	} else if spec.Access != nil {
		spec.Access = normalizeAccessSpec(spec.Access)
	}
	return spec, nil
}

// accessSpecsEqual reports whether two access specs are equal after
// normalization (defaulted rules compare equal to their explicit form).
func accessSpecsEqual(a, b *kubeadpv1alpha1.AccessSpec) bool {
	an, bn := normalizeAccessSpec(a), normalizeAccessSpec(b)
	aJSON, aErr := json.Marshal(an)
	bJSON, bErr := json.Marshal(bn)
	return aErr == nil && bErr == nil && string(aJSON) == string(bJSON)
}

// resolveSessionProject validates the Project and the repository of a session.
// A session that has its folder, or clones an address of its own (spec.repo),
// needs no repository of the Project.
func resolveSessionProject(ctx context.Context, c client.Client, w http.ResponseWriter, agent *kubeadpv1alpha1.Agent, namespace string, spec *kubeadpv1alpha1.AgentSessionSpec, placed bool) bool {
	if placed || spec.Repo != nil {
		return resolveAttachedProject(w, agent, spec.Project)
	}
	return resolveRequestedProject(ctx, c, w, agent, namespace, spec.Project, spec.Repository)
}

// UpdateAccess updates an AgentSession's access configuration with optimistic concurrency control.
func (h *AgentSessionHandler) UpdateAccess(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req types.UpdateAccessRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if req.Generation == nil {
		writeError(w, http.StatusBadRequest, "Missing generation", "The current generation is required to update access.")
		return
	}

	var existing kubeadpv1alpha1.AgentSession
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
			writeError(w, http.StatusConflict, "Conflict", "This session was modified by another user. Reload the page and repeat the change.")
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Session not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to update session access", err)
		return
	}
	writeJSON(w, http.StatusOK, agentSessionToResponse(&existing))
}

// Delete deletes an AgentSession
func (h *AgentSessionHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	var session kubeadpv1alpha1.AgentSession
	session.Namespace = namespace
	session.Name = name

	if err := k8sClient.Delete(ctx, &session); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Session not found", "")
			return
		}
		writeK8sError(w, "Failed to delete session", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Start resumes or restarts a session via worker client
func (h *AgentSessionHandler) Start(w http.ResponseWriter, r *http.Request) {
	h.forwardSessionAction(w, r, "start")
}

// Stop pauses or stops a session via worker client
func (h *AgentSessionHandler) Stop(w http.ResponseWriter, r *http.Request) {
	h.forwardSessionAction(w, r, "stop")
}

// Restart restarts a session process via worker client
func (h *AgentSessionHandler) Restart(w http.ResponseWriter, r *http.Request) {
	h.forwardSessionAction(w, r, "restart")
}

// Log streams or reads session logs
func (h *AgentSessionHandler) Log(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	client, err := h.getWorkerClientForSession(ctx, k8sClient, namespace, name)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	var tail *uint64
	if tStr := r.URL.Query().Get("tail"); tStr != "" {
		val, err := strconv.ParseUint(tStr, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid tail parameter", "tail must be a non-negative integer")
			return
		}
		tail = &val
	}

	logData, err := client.SessionLog(ctx, name, tail)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, logData)
}

// Files handles GET .../agentsessions/{name}/files
func (h *AgentSessionHandler) Files(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	serveFiles(w, r, func(ctx context.Context, path string, depth *uint32) ([]kubeadp.FileEntry, error) {
		c, err := h.getWorkerClientForSession(ctx, h.getClient(r), chi.URLParam(r, "namespace"), name)
		if err != nil {
			return nil, resolveError{err}
		}
		return c.SessionFiles(ctx, name, path, depth)
	})
}

// Cat handles GET .../agentsessions/{name}/cat
func (h *AgentSessionHandler) Cat(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	serveFile(w, r, func(ctx context.Context, path, lines string, maxBytes *uint64) (string, error) {
		c, err := h.getWorkerClientForSession(ctx, h.getClient(r), chi.URLParam(r, "namespace"), name)
		if err != nil {
			return "", resolveError{err}
		}
		return c.SessionCat(ctx, name, path, lines, maxBytes)
	})
}

// Message injects a prompt or text message into a running session
func (h *AgentSessionHandler) Message(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	var body struct {
		Text string `json:"text"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeError(w, http.StatusBadRequest, "Invalid request body", "text is required")
		return
	}

	client, err := h.getWorkerClientForSession(ctx, k8sClient, namespace, name)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	resp, err := client.SessionMessage(ctx, name, body.Text)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusAccepted, resp)
}

func (h *AgentSessionHandler) forwardSessionAction(w http.ResponseWriter, r *http.Request, action string) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	client, err := h.getWorkerClientForSession(ctx, k8sClient, namespace, name)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	// Keep AgentSession.spec.suspended in sync with imperative stop/start/restart
	// so AgentSessionReconciler does not immediately undo a stop by restarting
	// the session (or undo a start/restart by stopping it).
	var desiredSuspended *bool
	switch action {
	case "stop":
		v := true
		desiredSuspended = &v
	case "start", "restart":
		v := false
		desiredSuspended = &v
	}
	if desiredSuspended != nil {
		var cur kubeadpv1alpha1.AgentSession
		if err := k8sClient.Get(ctx, clientKey(namespace, name), &cur); err == nil && cur.Spec.Suspended != *desiredSuspended {
			if err := updateField(ctx, k8sClient, &cur, func() { cur.Spec.Suspended = *desiredSuspended }); err != nil {
				writeK8sError(w, "Failed to update session suspended state", err)
				return
			}
		}
	}

	var ws *kubeadp.Session
	var actErr error
	switch action {
	case "start":
		ws, actErr = client.SessionStart(ctx, name)
	case "stop":
		ws, actErr = client.SessionStop(ctx, name)
	case "restart":
		ws, actErr = client.SessionRestart(ctx, name)
	}

	// The agent does not know a session that was created a moment ago. Its
	// state is stored in the spec and takes effect when the session is set up.
	if actErr != nil && !kubeadp.IsNotFound(actErr) {
		writeWorkerError(w, fmt.Errorf("failed to %s session: %w", action, actErr))
		return
	}

	// Re-fetch CRD and return
	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, clientKey(namespace, name), &session); err != nil {
		writeK8sError(w, "Failed to refresh session", err)
		return
	}
	resp := agentSessionToResponse(&session)
	if action == "restart" && ws != nil && ws.Status == "restarting" {
		resp.Phase = "Restarting"
		writeJSON(w, http.StatusAccepted, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *AgentSessionHandler) getWorkerClientForSession(ctx context.Context, k8sClient client.Client, namespace, name string) (*kubeadp.Client, error) {
	c, _, _, err := h.resolveSessionTerminalWorker(ctx, k8sClient, namespace, name)
	return c, err
}

// toResponse converts an AgentSession CRD to an API response.
func (h *AgentSessionHandler) toResponse(s *kubeadpv1alpha1.AgentSession) types.AgentSessionResponse {
	return agentSessionToResponse(s)
}

func clientKey(namespace, name string) client.ObjectKey {
	return client.ObjectKey{Namespace: namespace, Name: name}
}

// validateAgentSessionProject validates a session's project against its Agent,
// like a create would, when the patch names a project.
func validateAgentSessionProject(w http.ResponseWriter, r *http.Request, c client.Client, session *kubeadpv1alpha1.AgentSession) bool {
	if session.Spec.Project == "" || session.Spec.AgentRef.Name == "" {
		return true
	}
	var agent kubeadpv1alpha1.Agent
	if err := c.Get(r.Context(), client.ObjectKey{Namespace: session.Namespace, Name: session.Spec.AgentRef.Name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("Agent %q not found", session.Spec.AgentRef.Name), "")
			return false
		}
		writeK8sError(w, "Failed to get agent", err)
		return false
	}
	return resolveSessionProject(r.Context(), c, w, &agent, session.Namespace, &session.Spec, session.Status.WorkDir != "")
}

func agentSessionToResponse(s *kubeadpv1alpha1.AgentSession) types.AgentSessionResponse {
	var st *time.Time
	if s.Status.StartTime != nil {
		st = &s.Status.StartTime.Time
	}
	displayName := s.Spec.DisplayName
	if displayName == "" {
		displayName = s.Labels["kubeadp.io/session-name"]
	}
	if displayName == "" {
		displayName = s.Name
	}
	var shareInfo *types.ShareStatusInfo
	if s.Spec.Share != nil {
		shareInfo = &types.ShareStatusInfo{
			Enabled:    s.Spec.Share.Enabled,
			ReadOnly:   s.Spec.Share.IsReadOnly(),
			AllowedIPs: s.Spec.Share.AllowedIPs,
		}
		if s.Spec.Share.ExpiresAt != nil {
			t := s.Spec.Share.ExpiresAt.Time
			shareInfo.ExpiresAt = &t
		}
		if s.Status.Share != nil {
			shareInfo.Active = s.Status.Share.Active
			shareInfo.SecretName = s.Status.Share.SecretName
			shareInfo.URL = s.Status.Share.URL
		}
	}
	phase := string(s.Status.Phase)
	for _, c := range s.Status.Conditions {
		if c.Type == "Supervised" && c.Reason == "Restarting" {
			phase = "Restarting"
			break
		}
	}
	return types.AgentSessionResponse{
		Name:              s.Name,
		ID:                s.Status.ID,
		Repository:        s.Status.Repository,
		Branch:            s.Status.Branch,
		BaseBranch:        s.Status.BaseBranch,
		WorkDir:           s.Status.WorkDir,
		DisplayName:       displayName,
		Namespace:         s.Namespace,
		AgentName:         s.Spec.AgentRef.Name,
		Project:           s.Spec.Project,
		Engine:            s.Status.Engine,
		Phase:             phase,
		PID:               s.Status.PID,
		StartTime:         st,
		UptimeSecs:        s.Status.UptimeSecs,
		RestartCount:      s.Status.RestartCount,
		LastExitReason:    s.Status.LastExitReason,
		LastHealthResult:  s.Status.LastHealthResult,
		Paused:            s.Status.Paused,
		Controlled:        s.Status.Controlled,
		EngineReady:       s.Status.EngineReady,
		CreatedAt:         s.CreationTimestamp.Time,
		Conditions:        conditionsToTypes(s.Status.Conditions),
		ConfigHash:        s.Status.ConfigHash,
		ResourceVersion:   s.ResourceVersion,
		Generation:        s.Generation,
		Access:            s.Spec.Access,
		AccessStatus:      s.Status.Access,
		Credentials:       s.Spec.Credentials,
		CredentialsStatus: s.Status.Credentials,
		Share:             shareInfo,
		RemoteControl:     s.Status.RemoteControl,
		Spec:              specToResponse(s.Spec),
		RawSpec:           &s.Spec,
		Effective:         s.Status.Effective,
	}
}

func conditionsToTypes(in []metav1.Condition) []types.Condition {
	if in == nil {
		return nil
	}
	out := make([]types.Condition, 0, len(in))
	for _, c := range in {
		out = append(out, types.Condition{
			Type:    c.Type,
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}
	return out
}

func specToResponse(spec kubeadpv1alpha1.AgentSessionSpec) *types.AgentSessionSpecResponse {
	resp := &types.AgentSessionSpecResponse{
		AgentRef:           spec.AgentRef.Name,
		Project:            spec.Project,
		Repository:         spec.Repository,
		BaseBranch:         spec.BaseBranch,
		Model:              spec.Model,
		SessionID:          spec.SessionID,
		RemoteName:         spec.RemoteName,
		ClaudeArgs:         spec.ClaudeArgs,
		Sandbox:            spec.Sandbox,
		ReadinessPollSecs:  spec.ReadinessPollSecs,
		HangTimeoutSecs:    spec.HangTimeoutSecs,
		KillGraceSecs:      spec.KillGraceSecs,
		MaxCrashes:         spec.MaxCrashes,
		CrashWindowSecs:    spec.CrashWindowSecs,
		FailedCooldownSecs: spec.FailedCooldownSecs,
		Suspended:          spec.Suspended,
	}
	if spec.Repo != nil {
		resp.RepoURL = spec.Repo.URL
		resp.RepoRef = spec.Repo.Ref
	}
	if spec.Instructions != nil {
		resp.InstructionsName = spec.Instructions.Name
		resp.InstructionsKey = spec.Instructions.Key
	}
	if g := spec.Grants; g != nil {
		resp.GrantsROPaths = g.ROPaths
		resp.GrantsRWPaths = g.RWPaths
		resp.GrantsEnv = g.Env
	}
	return resp
}
