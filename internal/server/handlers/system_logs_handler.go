// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"os"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/go-chi/chi/v5"

	"github.com/cjblackout/kubeadp/internal/server/types"
)

// Chart label keys that identify the control-plane pods of one release. They
// mirror charts/kubeadp/templates/_helpers.tpl (kubeadp.selectorLabels and the
// per-component selectors).
const (
	labelInstanceKey  = "app.kubernetes.io/instance"
	labelComponentKey = "app.kubernetes.io/component"

	componentController = "controller"
	componentServer     = "server"
	componentTracker    = "tracker-bridge"

	// systemLogTailDefault is the number of trailing lines returned when the
	// caller does not pass a tail value.
	systemLogTailDefault int64 = 500
	// systemLogTailMax caps the tail value so a single request cannot pull an
	// unbounded amount of output.
	systemLogTailMax int64 = 5000
)

// controlPlaneComponents is the set of components whose pods are control-plane
// log sources for this release.
var controlPlaneComponents = map[string]bool{
	componentController: true,
	componentServer:     true,
	componentTracker:    true,
}

// SystemLogsHandler serves the control-plane logs (controller, server and
// tracker-bridge) of the release the server runs in. It reads with the server's
// own client (not the caller's impersonated one) and is limited to the pods of
// this release in the server's own namespace.
type SystemLogsHandler struct {
	defaultClient    client.Client
	defaultClientset kubernetes.Interface
	// namespace is the namespace the server runs in; only pods here are sources.
	namespace string
	// releaseInstance is the app.kubernetes.io/instance label of this release,
	// discovered from the server's own pod. Empty when it cannot be read, in
	// which case matching falls back to the component label alone.
	releaseInstance string
}

// NewSystemLogsHandler creates a SystemLogsHandler. podNamespace and podName
// come from the downward API (POD_NAMESPACE / POD_NAME); when the own pod
// cannot be read the handler still works but matches on the component label
// alone.
func NewSystemLogsHandler(c client.Client, cs kubernetes.Interface, podNamespace, podName string) *SystemLogsHandler {
	if podNamespace == "" {
		podNamespace = os.Getenv("POD_NAMESPACE")
	}
	if podName == "" {
		podName = os.Getenv("POD_NAME")
	}
	h := &SystemLogsHandler{
		defaultClient:    c,
		defaultClientset: cs,
		namespace:        podNamespace,
	}
	if h.namespace != "" && podName != "" {
		var own corev1.Pod
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: h.namespace, Name: podName}, &own); err == nil {
			h.releaseInstance = own.Labels[labelInstanceKey]
		}
	}
	return h
}

// isReleaseControlPlanePod reports whether the pod is a control-plane pod of
// this release in the server's namespace.
func (h *SystemLogsHandler) isReleaseControlPlanePod(pod *corev1.Pod) bool {
	if h.namespace != "" && pod.Namespace != h.namespace {
		return false
	}
	if !controlPlaneComponents[pod.Labels[labelComponentKey]] {
		return false
	}
	if h.releaseInstance != "" && pod.Labels[labelInstanceKey] != h.releaseInstance {
		return false
	}
	return true
}

// ListSources handles GET /api/v1/system/logs. It returns the control-plane
// pods of this release in the server's namespace with their containers, start
// time, restart count and readiness.
func (h *SystemLogsHandler) ListSources(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	k8sClient := h.defaultClient

	var podList corev1.PodList
	if err := k8sClient.List(ctx, &podList, client.InNamespace(h.namespace)); err != nil {
		writeK8sError(w, "Failed to list pods", err)
		return
	}

	sources := make([]types.SystemLogSource, 0, len(podList.Items))
	for i := range podList.Items {
		pod := &podList.Items[i]
		if !h.isReleaseControlPlanePod(pod) {
			continue
		}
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
		start := ""
		if !pod.Status.StartTime.IsZero() {
			start = pod.Status.StartTime.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		sources = append(sources, types.SystemLogSource{
			Component:  pod.Labels[labelComponentKey],
			Pod:        pod.Name,
			Containers: containers,
			Start:      start,
			Restarts:   restarts,
			Ready:      ready,
		})
	}

	writeJSON(w, http.StatusOK, types.SystemLogsResponse{Sources: sources})
}

// GetPodLogs handles GET /api/v1/system/logs/{pod}. It streams the logs of a
// control-plane pod of this release; a pod that is not one of them is refused
// with 404 so the endpoint cannot be pointed at arbitrary pods.
func (h *SystemLogsHandler) GetPodLogs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	podName := chi.URLParam(r, "pod")
	// The server reads the control-plane pods with its own client (not the
	// caller's impersonated one); the caller's access to the endpoint itself is
	// enforced by the authz rule before this handler runs.
	k8sClient := h.defaultClient

	var pod corev1.Pod
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: h.namespace, Name: podName}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Pod not found", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "Failed to get pod", err.Error())
		return
	}
	if !h.isReleaseControlPlanePod(&pod) {
		writeError(w, http.StatusNotFound, "Pod not found", "Pod is not a control-plane pod of this release")
		return
	}

	clientset := h.defaultClientset
	if clientset == nil {
		writeError(w, http.StatusInternalServerError, "Clientset not configured", "")
		return
	}

	q := r.URL.Query()
	logOptions := &corev1.PodLogOptions{
		Container: q.Get("container"),
		Follow:    q.Get("follow") == "true",
		Previous:  q.Get("previous") == "true",
		TailLines: clampTailLines(parseTailLines(q), systemLogTailDefault, systemLogTailMax),
	}

	streamPodLogs(w, r, clientset, h.namespace, podName, logOptions)
}
