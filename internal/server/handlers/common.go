// Copyright Contributors to the kubeadp project

// Package handlers implements HTTP handlers for the kubeadp server.
package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// writeJSON writes a JSON response
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeError writes an error response and logs the failure at the handling
// point, so the cause the caller receives is the cause the log carries.
func writeError(w http.ResponseWriter, status int, err string, message string) {
	logging.LogRequestFailure(w, status, err, message)
	writeJSON(w, status, types.ErrorResponse{
		Error:   err,
		Message: message,
		Code:    status,
	})
}

// writeProjectError writes a 400 response with a machine-readable project code
// ("project_required", "project_not_attached", "repository_required" or
// "repository_unknown") so clients can branch on the cause without parsing the
// message.
func writeProjectError(w http.ResponseWriter, code, message string) {
	logging.LogRequestFailure(w, http.StatusBadRequest, "invalid project", message)
	writeJSON(w, http.StatusBadRequest, types.ErrorResponse{
		Error:   "InvalidProject",
		Message: message,
		Code:    code,
	})
}

// agentHasProjectName reports whether the Agent names the given Project.
// It mirrors the controller's agentHasProject so a handler can validate a
// requested Project against the Agent's attached Projects.
func agentHasProjectName(agent *kubeadpv1alpha1.Agent, project string) bool {
	for _, p := range agent.Spec.Projects {
		if p.Name == project {
			return true
		}
	}
	return false
}

// agentProjectNames returns the names of the Projects an Agent is attached to,
// sorted, for error messages that name the attached Projects.
func agentProjectNames(agent *kubeadpv1alpha1.Agent) []string {
	names := make([]string, 0, len(agent.Spec.Projects))
	for _, p := range agent.Spec.Projects {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	return names
}

// projectRepoNames returns the names of a Project's repositories, comma joined
// and quoted, or "(none)".
func projectRepoNames(p *kubeadpv1alpha1.Project) string {
	names := make([]string, 0, len(p.Spec.Repos))
	for _, r := range p.Spec.Repos {
		names = append(names, fmt.Sprintf("%q", r.Name))
	}
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

// resolveRequestedProject validates the Project (and optional repository) a
// request names against the Agent it must be attached to. It writes the error
// response and returns false when the request is invalid, true otherwise. A
// missing agent that the caller may name is not yet an error (the controller
// fails such a Job later); only an attached Project is enforced when the Agent
// is known.
//
// The response codes are:
//   - project_required: no project was named.
//   - project_not_attached: the Project is not one of the Agent's Projects
//     (the attached Projects are named in the message).
//   - repository_required: the Project has several repositories and none was
//     named (they are listed).
//   - repository_unknown: the named repository is not a repository of the
//     Project, also when it equals the Project name but the Project has
//     repositories (today that is accepted and the Job fails later).
func resolveRequestedProject(ctx context.Context, c client.Client, w http.ResponseWriter, agent *kubeadpv1alpha1.Agent, namespace, project, repository string) bool {
	if project == "" {
		writeProjectError(w, "project_required", "project is required: the work runs in a Project the Agent is attached to")
		return false
	}
	if agent != nil && agent.Name != "" && !agentHasProjectName(agent, project) {
		projects := agentProjectNames(agent)
		if len(projects) == 0 {
			writeProjectError(w, "project_not_attached", "project "+project+" is not attached to agent "+agent.Name)
			return false
		}
		writeProjectError(w, "project_not_attached", fmt.Sprintf("project %s is not attached to agent %s; attached projects: %s", project, agent.Name, strings.Join(projects, ", ")))
		return false
	}

	var p kubeadpv1alpha1.Project
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: project}, &p); err != nil {
		if !apierrors.IsNotFound(err) {
			writeK8sError(w, "Failed to get project", err)
			return false
		}
		// No Project record yet: nothing to validate a repository against. An
		// empty project that carries no repositories is still valid.
		if repository == "" {
			return true
		}
		writeError(w, http.StatusBadRequest, "Invalid project", "project "+project+" does not exist")
		return false
	}

	if repository != "" {
		for _, r := range p.Spec.Repos {
			if r.Name == repository {
				return true
			}
		}
		// The Project's own name is the repository only for a Project without
		// repositories; a Project that has repositories must name one of them.
		if repository == p.Name && len(p.Spec.Repos) == 0 {
			return true
		}
		writeProjectError(w, "repository_unknown", fmt.Sprintf("repository %s is not one of the repositories of project %s", repository, p.Name))
		return false
	}

	// No repository named: the Project must not need one.
	if len(p.Spec.Repos) > 1 {
		writeProjectError(w, "repository_required", fmt.Sprintf("project %s has several repositories (%s); name one", p.Name, projectRepoNames(&p)))
		return false
	}
	return true
}

// writeK8sError maps Kubernetes API status errors to the appropriate HTTP status
// code instead of returning 500 for every failure, and strips "<nil>: " noise.
func writeK8sError(w http.ResponseWriter, title string, err error) {
	status := http.StatusInternalServerError
	switch {
	case apierrors.IsInvalid(err):
		status = http.StatusUnprocessableEntity
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		status = http.StatusConflict
	case apierrors.IsNotFound(err):
		status = http.StatusNotFound
	case apierrors.IsBadRequest(err):
		status = http.StatusBadRequest
	case apierrors.IsForbidden(err):
		status = http.StatusForbidden
	case apierrors.IsTooManyRequests(err):
		status = http.StatusTooManyRequests
	}
	msg := strings.ReplaceAll(err.Error(), "<nil>: ", "")
	// The original error is logged with its complete cause chain; the caller
	// receives the stripped message.
	logging.LogRequestFailureErr(w, status, title, err)
	writeJSON(w, status, types.ErrorResponse{
		Error:   title,
		Message: msg,
		Code:    status,
	})
}

// isCallerAbort reports whether the error is the caller abandoning the request
// (context canceled) rather than a server fault. Such a request is not an error
// to answer 500 for; it is logged at debug level and answered with nothing,
// since the connection is already gone.
func isCallerAbort(err error) bool {
	return errors.Is(err, context.Canceled)
}

// writeWorkerError reports a kubeadp-agent worker failure. A 4xx answer from
// the worker is the caller's problem (nothing to export, unknown job, bad
// input) and is passed through; a 503 (not_ready) is retryable and is also
// passed through so clients can distinguish "worker not ready yet" from a real
// failure; anything else is a bad gateway.
func writeWorkerError(w http.ResponseWriter, err error) {
	var apiErr *kubeadp.APIError
	if errors.As(err, &apiErr) && ((apiErr.Status >= 400 && apiErr.Status < 500) || apiErr.Status == http.StatusNotImplemented || apiErr.Status == http.StatusServiceUnavailable) {
		// A rate limit answer from the worker carries Retry-After; pass it through so
		// clients (e.g. the explicit quota/refresh probe) know when to retry.
		if apiErr.RetryAfter != "" {
			w.Header().Set("Retry-After", apiErr.RetryAfter)
		}
		if apiErr.Code != "" {
			// Surface the worker's machine-readable error code (e.g.
			// "unsupported") instead of the numeric HTTP status so clients can
			// branch on it without parsing the message.
			logging.LogRequestFailureErr(w, apiErr.Status, "worker call failed", err)
			writeJSON(w, apiErr.Status, types.ErrorResponse{
				Error:   "WorkerError",
				Message: err.Error(),
				Code:    apiErr.Code,
			})
			return
		}
		logging.LogRequestFailureErr(w, apiErr.Status, "worker call failed", err)
		writeJSON(w, apiErr.Status, types.ErrorResponse{
			Error:   "WorkerError",
			Message: err.Error(),
			Code:    apiErr.Status,
		})
		return
	}
	logging.LogRequestFailureErr(w, http.StatusBadGateway, "worker call failed", err)
	writeJSON(w, http.StatusBadGateway, types.ErrorResponse{
		Error:   "WorkerError",
		Message: err.Error(),
		Code:    http.StatusBadGateway,
	})
}

// clientFromContext returns the impersonated client from context or falls back to the default.
func clientFromContext(ctx context.Context, defaultClient client.Client) client.Client {
	if c, ok := ctx.Value(ClientContextKey{}).(client.Client); ok && c != nil {
		return c
	}
	return defaultClient
}

// clientsetFromContext returns the impersonated clientset from context or falls back to the default.
func clientsetFromContext(ctx context.Context, defaultClientset kubernetes.Interface) kubernetes.Interface {
	if cs, ok := ctx.Value(ClientsetContextKey{}).(kubernetes.Interface); ok && cs != nil {
		return cs
	}
	return defaultClientset
}

// allowLoopbackWorkers lets validateServerURL accept loopback hosts. It is false
// in production and is switched on only by the handler tests, which run the
// worker as a local fake.
var allowLoopbackWorkers bool

// validateServerURL ensures the URL points to an in-cluster Kubernetes service.
// This prevents SSRF if the Agent status is tampered with (e.g., via direct
// status patch or a compromised controller).
func validateServerURL(rawURL string, clusterDomain string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" {
		return fmt.Errorf("URL scheme must be http, got %q", u.Scheme)
	}
	host := u.Hostname()
	if allowLoopbackWorkers && (host == "127.0.0.1" || host == "localhost") {
		return nil
	}
	if !strings.HasSuffix(host, ".svc."+clusterDomain) {
		return fmt.Errorf("URL host must be a cluster-local service, got %q", host)
	}
	if u.User != nil {
		return fmt.Errorf("URL must not contain userinfo")
	}
	return nil
}

// writeResourceOutput writes a Kubernetes resource as JSON or YAML depending on the output query parameter
func writeResourceOutput(w http.ResponseWriter, r *http.Request, statusCode int, obj client.Object, jsonResponse interface{}) {
	output := r.URL.Query().Get("output")
	if output == "yaml" {
		// managedFields is server bookkeeping and makes the YAML unusable for editing.
		obj.SetManagedFields(nil)
		data, err := json.Marshal(obj)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to marshal resource", err.Error())
			return
		}
		yamlData, err := yaml.JSONToYAML(data)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to convert to YAML", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/x-yaml")
		w.WriteHeader(statusCode)
		_, _ = w.Write(yamlData)
		return
	}
	writeJSON(w, statusCode, jsonResponse)
}

// credentialsToInfo converts CRD credentials to API response format (without exposing secrets).
func credentialsToInfo(creds []kubeadpv1alpha1.Credential) []types.CredentialInfo {
	if len(creds) == 0 {
		return nil
	}
	result := make([]types.CredentialInfo, 0, len(creds))
	for _, cred := range creds {
		info := types.CredentialInfo{
			Name:      cred.Name,
			SecretRef: cred.SecretRef.Name,
		}
		if cred.MountPath != nil {
			info.MountPath = *cred.MountPath
		}
		if cred.Env != nil {
			info.Env = *cred.Env
		}
		result = append(result, info)
	}
	return result
}

// contextsToItems converts CRD context items to API response format, carrying
// the source of each context exactly as configured. Secret values are never
// included: for a URL context the credentials embedded in the URL are removed
// and header values are not echoed (only a flag that headers are set).
func contextsToItems(ctxs []kubeadpv1alpha1.ContextItem) []types.ContextItem {
	return contextsToItemsWithOrigin(ctxs, nil)
}

// contextsToItemsWithOrigin converts CRD context items to API response format
// and resolves each context's origin via originOf (by context name, or by index
// for unnamed contexts when originOf returns a non-empty value). originOf may be
// nil, in which case no origin is set.
func contextsToItemsWithOrigin(ctxs []kubeadpv1alpha1.ContextItem, originOf func(index int, name string) string) []types.ContextItem {
	if len(ctxs) == 0 {
		return nil
	}
	result := make([]types.ContextItem, 0, len(ctxs))
	for i, ctx := range ctxs {
		item := types.ContextItem{
			Name:        ctx.Name,
			Description: ctx.Description,
			Type:        string(ctx.Type),
			MountPath:   ctx.MountPath,
		}
		switch ctx.Type {
		case kubeadpv1alpha1.ContextTypeText:
			item.Text = ctx.Text
		case kubeadpv1alpha1.ContextTypeConfigMap:
			if ctx.ConfigMap != nil {
				item.ConfigMap = &types.ContextConfigMapSource{
					Name:     ctx.ConfigMap.Name,
					Key:      ctx.ConfigMap.Key,
					Optional: ctx.ConfigMap.Optional,
				}
			}
		case kubeadpv1alpha1.ContextTypeGit:
			if ctx.Git != nil {
				item.Git = contextGitSource(ctx.Git)
			}
		case kubeadpv1alpha1.ContextTypeSkill:
			if ctx.Skill != nil {
				item.Skill = &types.ContextGitSource{
					Repository: redactAddress(ctx.Skill.Repository),
					Ref:        ctx.Skill.Ref,
					Path:       ctx.Skill.Path,
				}
				if ctx.Skill.SecretRef != nil {
					item.Skill.SecretName = ctx.Skill.SecretRef.Name
				}
			}
		case kubeadpv1alpha1.ContextTypeURL:
			if ctx.URL != nil {
				item.URL = contextURLSource(ctx.URL)
			}
		}
		if originOf != nil {
			if origin := originOf(i, ctx.Name); origin != "" {
				item.Origin = origin
			}
		}
		result = append(result, item)
	}
	return result
}

// contextGitSource converts a CRD Git context to the API response format. Only
// the credential Secret name is carried, never its value.
func contextGitSource(git *kubeadpv1alpha1.GitContext) *types.ContextGitSource {
	src := &types.ContextGitSource{
		Repository: redactAddress(git.Repository),
		Ref:        git.Ref,
		Path:       git.Path,
	}
	if git.SecretRef != nil {
		src.SecretName = git.SecretRef.Name
	}
	if git.Sync != nil {
		src.Sync = &types.GitSyncConfig{
			Enabled: git.Sync.Enabled,
			Policy:  string(git.Sync.Policy),
		}
		if git.Sync.Interval.Duration > 0 {
			src.Sync.Interval = git.Sync.Interval.Duration.String()
		}
	}
	return src
}

// contextURLSource converts a CRD URL context to the API response format. The
// credentials embedded in the URL (user:pass@) are removed and header values are
// never included; only flags for their presence are set.
func contextURLSource(u *kubeadpv1alpha1.URLContext) *types.ContextURLSource {
	src := &types.ContextURLSource{
		Source:         redactAddress(u.Source),
		HasHeaders:     len(u.Headers) > 0,
		HasCredentials: false,
	}
	if u.SecretRef != nil {
		src.SecretName = u.SecretRef.Name
	}
	if strings.Contains(u.Source, "@") {
		if parsed, err := url.Parse(u.Source); err == nil && parsed.User != nil {
			src.HasCredentials = true
		}
	}
	return src
}

// redactAddress is the single place every context address is passed through
// before it is returned in a response. It removes the user information
// (user:pass@) embedded in a URL and the values of its query parameters (which
// can also hold tokens), leaving the host, path, scheme and parameter names.
// An address without a scheme (git@host:path) is returned unchanged, a URL that
// cannot be read is not returned at all: it may hold a password.
func redactAddress(raw string) string {
	if raw == "" {
		return raw
	}
	if !strings.Contains(raw, "://") {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "invalid address"
	}
	parsed.User = nil
	q := parsed.Query()
	if len(q) > 0 {
		for key := range q {
			q.Set(key, "")
		}
		parsed.RawQuery = q.Encode()
	}
	return parsed.String()
}

// contextOrigin returns an origin resolver for the contexts of an agent: a
// context the agent defines itself is "own"; a context inherited from its
// template (tracked in status.Inherited) is "template <name>"; a context from
// the platform defaults is "platform". projectContextNames maps a context name
// to the project that provides it (contexts not otherwise resolved become
// "project <name>").
func contextOrigin(agent *kubeadpv1alpha1.Agent) func(index int, name string) string {
	own := map[string]bool{}
	for _, c := range agent.Spec.Contexts {
		own[c.Name] = true
	}
	inherited := map[string]string{}
	for _, v := range agent.Status.Inherited {
		if name, ok := strings.CutPrefix(v.Field, "contexts/"); ok {
			inherited[name] = v.From
		}
	}
	tmplName := ""
	if agent.Spec.TemplateRef != nil {
		tmplName = agent.Spec.TemplateRef.Name
	}
	return func(_ int, name string) string {
		if name == "" {
			return ""
		}
		if own[name] {
			return "own"
		}
		if from, ok := inherited[name]; ok {
			if from == "template" {
				if tmplName != "" {
					return "template " + tmplName
				}
				return "template"
			}
			return from
		}
		return ""
	}
}

// contextID derives a stable, URL-safe identifier from a context name. Contexts
// without a name share the base "context"; duplicates are disambiguated by a
// numeric suffix in assignContextIds.
func contextID(name string) string {
	if name == "" {
		return "context"
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		}
	}
	if b.String() == "" {
		return "context"
	}
	return b.String()
}

// assignContextIds gives every context a stable, unique Id derived from its
// name, with a numeric suffix to disambiguate contexts that share a name or have
// none. The slice order determines the ids, so callers pass a deterministically
// ordered list.
func assignContextIds(items []types.ContextItem) []types.ContextItem {
	if len(items) == 0 {
		return items
	}
	taken := map[string]bool{}
	for i := range items {
		base := contextID(items[i].Name)
		id := base
		for n := 2; taken[id]; n++ {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		taken[id] = true
		items[i].Id = id
	}
	return items
}

// constOrigin is an origin resolver that returns the same origin for every
// context.
func constOrigin(origin string) func(index int, name string) string {
	return func(_ int, _ string) string { return origin }
}

// effectiveAgentContexts returns the full effective set of an agent's contexts,
// each with a stable, unique Id and an Origin: the agent's own contexts, plus
// the contexts of its template ("template <name>") and of its projects
// ("project <name>"). A template context the agent replaces or omits is not
// listed; contexts that share a name keep an id of their own. Template or project
// contexts that could not be fetched are skipped. This is the single source of
// truth for both the agent's listed contexts and its content endpoint.
func effectiveAgentContexts(ctx context.Context, k8sClient client.Client, agent *kubeadpv1alpha1.Agent) []types.ContextItem {
	items := contextsToItemsWithOrigin(agent.Spec.Contexts, contextOrigin(agent))
	appendCtx := func(ctxs []kubeadpv1alpha1.ContextItem, origin string) {
		items = append(items, contextsToItemsWithOrigin(ctxs, constOrigin(origin))...)
	}
	if agent.Spec.TemplateRef != nil && agent.Spec.TemplateRef.Name != "" {
		var tmpl kubeadpv1alpha1.AgentTemplate
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: agent.Spec.TemplateRef.Name}, &tmpl); err == nil {
			appendCtx(controller.TemplateContexts(agent, &tmpl), "template "+agent.Spec.TemplateRef.Name)
		}
	}
	for _, p := range agent.Spec.Projects {
		var proj kubeadpv1alpha1.Project
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: p.Name}, &proj); err == nil {
			appendCtx(proj.Spec.Contexts, "project "+p.Name)
		}
	}
	return assignContextIds(items)
}

// projectContexts returns the unified context list of a project, in the order
// the console shows it: its Git repositories as Git contexts, its contexts, and
// its skills as Skill contexts.
func projectContexts(p *kubeadpv1alpha1.Project) []kubeadpv1alpha1.ContextItem {
	var out []kubeadpv1alpha1.ContextItem
	for i := range p.Spec.Repos {
		repo := p.Spec.Repos[i]
		out = append(out, kubeadpv1alpha1.ContextItem{
			Name:        repo.Name,
			Description: repo.Description,
			Type:        kubeadpv1alpha1.ContextTypeGit,
			MountPath:   repo.Name,
			Git:         &repo.Git,
		})
	}
	out = append(out, p.Spec.Contexts...)
	for i := range p.Spec.Skills {
		s := p.Spec.Skills[i]
		git := s.Git
		if git == nil {
			git = &kubeadpv1alpha1.GitSkillSource{}
		}
		out = append(out, kubeadpv1alpha1.ContextItem{Name: s.Name, Type: kubeadpv1alpha1.ContextTypeSkill, Skill: git})
	}
	return out
}

// skillsToInfo converts CRD skill sources to API response format.
func skillsToInfo(skills []kubeadpv1alpha1.SkillSource) []types.SkillInfo {
	if len(skills) == 0 {
		return nil
	}
	result := make([]types.SkillInfo, 0, len(skills))
	for _, s := range skills {
		info := types.SkillInfo{Name: s.Name}
		if s.Git != nil {
			info.Git = &types.GitSkillInfo{
				Repository: redactAddress(s.Git.Repository),
				Ref:        s.Git.Ref,
				Path:       s.Git.Path,
				Names:      s.Git.Names,
			}
		}
		result = append(result, info)
	}
	return result
}

// conditionsToResponse converts CRD conditions to API response format.
func conditionsToResponse(conds []metav1.Condition) []types.Condition {
	if len(conds) == 0 {
		return nil
	}
	result := make([]types.Condition, 0, len(conds))
	for _, c := range conds {
		result = append(result, types.Condition{
			Type:    c.Type,
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}
	return result
}

// roleOrNil returns a pointer to the role, or nil when it is unset.
func roleOrNil(r kubeadpv1alpha1.AgentRole) *kubeadpv1alpha1.AgentRole {
	if r == "" {
		return nil
	}
	return &r
}

// parseTailLines parses the "tail" query parameter into a positive TailLines
// value, or nil when it is absent or invalid.
func parseTailLines(q url.Values) *int64 {
	tailStr := q.Get("tail")
	if tailStr == "" {
		return nil
	}
	n, err := strconv.ParseInt(tailStr, 10, 64)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

// clampTailLines applies a default and an upper bound to a TailLines value: an
// unset value becomes the default, and any value above max is capped.
func clampTailLines(tailLines *int64, def, max int64) *int64 {
	if tailLines == nil {
		v := def
		return &v
	}
	if *tailLines > max {
		v := max
		return &v
	}
	return tailLines
}

// logSinceSecondsMax caps the "sinceSeconds" window so a single read stays
// bounded; the console offers at most a 24h range, so a week leaves headroom
// for direct API use while still limiting what one request can pull.
const logSinceSecondsMax int64 = 7 * 24 * 3600

// parseSinceSeconds parses the positive-integer "sinceSeconds" query parameter
// into a SinceSeconds value, or nil when it is absent or invalid. Values above
// logSinceSecondsMax are capped so the server limits the window.
func parseSinceSeconds(q url.Values) *int64 {
	s := q.Get("sinceSeconds")
	if s == "" {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return nil
	}
	if n > logSinceSecondsMax {
		n = logSinceSecondsMax
	}
	return &n
}

// streamPodLogs writes the logs of a pod to the response using the options
// supplied by the caller. When follow is false it returns the tail as plain
// text; when follow is true it streams the tail and then live output as
// Server-Sent Events using the shared LogEvent shape. The caller is responsible
// for resolving the pod and any authorization; the clientset is expected to
// already carry the identity the logs should be read with. The "since" query
// parameter (a Go duration such as "10m" or an RFC 3339 time) and the
// "sinceSeconds" query parameter (a positive integer of seconds, limited
// server-side) are applied here so both callers share the same semantics.
func streamPodLogs(w http.ResponseWriter, r *http.Request, clientset kubernetes.Interface, ns, podName string, logOptions *corev1.PodLogOptions) {
	if s := r.URL.Query().Get("since"); s != "" {
		if d, err := time.ParseDuration(s); err == nil {
			seconds := int64(d / time.Second)
			logOptions.SinceSeconds = &seconds
		} else if t, err := time.Parse(time.RFC3339, s); err == nil {
			mt := metav1.NewTime(t)
			logOptions.SinceTime = &mt
		}
	}
	if ss := parseSinceSeconds(r.URL.Query()); ss != nil {
		logOptions.SinceSeconds = ss
	}
	stream, err := clientset.CoreV1().Pods(ns).GetLogs(podName, logOptions).Stream(r.Context())
	if err != nil && logOptions.Container != "" {
		logOptions.Container = ""
		stream, err = clientset.CoreV1().Pods(ns).GetLogs(podName, logOptions).Stream(r.Context())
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

	if !logOptions.Follow {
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
		case <-r.Context().Done():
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
