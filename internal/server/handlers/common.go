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
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// writeJSON writes a JSON response
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeError writes an error response
func writeError(w http.ResponseWriter, status int, err string, message string) {
	writeJSON(w, status, types.ErrorResponse{
		Error:   err,
		Message: message,
		Code:    status,
	})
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
	writeError(w, status, title, msg)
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
			writeJSON(w, apiErr.Status, types.ErrorResponse{
				Error:   "WorkerError",
				Message: err.Error(),
				Code:    apiErr.Code,
			})
			return
		}
		writeError(w, apiErr.Status, "WorkerError", err.Error())
		return
	}
	writeError(w, http.StatusBadGateway, "WorkerError", err.Error())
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

// contextsToItems converts CRD context items to API response format.
func contextsToItems(ctxs []kubeadpv1alpha1.ContextItem) []types.ContextItem {
	if len(ctxs) == 0 {
		return nil
	}
	result := make([]types.ContextItem, 0, len(ctxs))
	for _, ctx := range ctxs {
		item := types.ContextItem{
			Name:        ctx.Name,
			Description: ctx.Description,
			Type:        string(ctx.Type),
			MountPath:   ctx.MountPath,
		}
		if ctx.Git != nil && ctx.Git.Sync != nil {
			item.Sync = &types.GitSyncConfig{
				Enabled: ctx.Git.Sync.Enabled,
				Policy:  string(ctx.Git.Sync.Policy),
			}
			if ctx.Git.Sync.Interval.Duration > 0 {
				item.Sync.Interval = ctx.Git.Sync.Interval.Duration.String()
			}
		}
		result = append(result, item)
	}
	return result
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
				Repository: s.Git.Repository,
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

// streamPodLogs writes the logs of a pod to the response using the options
// supplied by the caller. When follow is false it returns the tail as plain
// text; when follow is true it streams the tail and then live output as
// Server-Sent Events using the shared LogEvent shape. The caller is responsible
// for resolving the pod and any authorization; the clientset is expected to
// already carry the identity the logs should be read with. The "since" query
// parameter (a Go duration such as "10m" or an RFC 3339 time) is applied here
// so both callers share the same semantics.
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
