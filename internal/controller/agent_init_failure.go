// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// maxInitFailureMessage is the share of the init container termination
// message that travels into the Agent condition.
const maxInitFailureMessage = 1024

// initFailureObservation describes the newest failed init container of the
// Agent's server pod.
type initFailureObservation struct {
	ContainerName string
	Message       string
	ExitCode      int32
	FinishedAt    metav1.Time
}

// observeInitContainerFailure inspects one pod for an init container that
// terminated with a non-zero exit code and returns the newest failure. A
// failure that a newer start of the same init container has passed (it is
// Running again after the termination) is stale and not returned.
func observeInitContainerFailure(pod *corev1.Pod) initFailureObservation {
	obs := initFailureObservation{}
	for i := range pod.Status.InitContainerStatuses {
		cs := &pod.Status.InitContainerStatuses[i]
		term := newestTermination(cs)
		if term == nil || term.ExitCode == 0 {
			continue
		}
		if cs.State.Running != nil && cs.State.Running.StartedAt.After(term.FinishedAt.Time) {
			continue
		}
		if term.FinishedAt.After(obs.FinishedAt.Time) {
			msg := term.Message
			if ref := missingSecretRefFromInitMessage(pod, cs.Name, msg); ref != "" {
				msg = strings.TrimSpace(msg) + " (" + ref + ")"
			}
			obs = initFailureObservation{
				ContainerName: cs.Name,
				Message:       msg,
				ExitCode:      term.ExitCode,
				FinishedAt:    term.FinishedAt,
			}
		}
	}
	return obs
}

// missingSecretRefFromInitMessage inspects the init container's env vars when
// a termination message reports a missing or empty token_env variable, and
// returns the backing Secret name and key (for example: secret "git-tok" key "password").
func missingSecretRefFromInitMessage(pod *corev1.Pod, containerName, msg string) string {
	var envName string
	for _, marker := range []string{
		"token_env names environment variable '",
		"token_env '",
	} {
		if idx := strings.Index(msg, marker); idx != -1 {
			rest := msg[idx+len(marker):]
			if end := strings.IndexByte(rest, '\''); end > 0 {
				envName = rest[:end]
				break
			}
		}
	}
	if envName == "" {
		return ""
	}
	for i := range pod.Spec.InitContainers {
		ic := &pod.Spec.InitContainers[i]
		if ic.Name != containerName {
			continue
		}
		for _, ev := range ic.Env {
			if ev.Name == envName && ev.ValueFrom != nil && ev.ValueFrom.SecretKeyRef != nil {
				ref := ev.ValueFrom.SecretKeyRef
				return fmt.Sprintf("secret %q key %q", ref.Name, ref.Key)
			}
		}
	}
	return ""
}

// observeServerInitFailure finds the newest failed init container of the
// Agent's current server pod. Terminating pods and replaced pods (an older
// non-terminating pod while a newer one exists) do not count: their failures
// are stale once the pod that shows them is gone or superseded.
func (r *AgentReconciler) observeServerInitFailure(ctx context.Context, agent *kubeadpv1alpha1.Agent) initFailureObservation {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(agent.Namespace), client.MatchingLabels(getServerLabels(agent.Name))); err != nil {
		return initFailureObservation{}
	}
	var current *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil {
			continue
		}
		if current == nil ||
			pod.CreationTimestamp.After(current.CreationTimestamp.Time) ||
			(pod.CreationTimestamp.Equal(&current.CreationTimestamp) && pod.UID > current.UID) {
			current = pod
		}
	}
	if current == nil {
		return initFailureObservation{}
	}
	return observeInitContainerFailure(current)
}

// readyConditionFor returns the status, reason and message of the Agent's
// Ready condition when no init container is currently failing: the condition
// follows status.ready and names the cause when it is false.
func readyConditionFor(ready, deploymentReady, workerReady bool) (metav1.ConditionStatus, string, string) {
	switch {
	case ready:
		return metav1.ConditionTrue, "Ready", "Agent deployment is ready and worker is responding"
	case !deploymentReady:
		return metav1.ConditionFalse, "DeploymentNotReady", "Agent deployment is not ready (starting or rolling out)"
	default:
		return metav1.ConditionFalse, "WorkerNotReady", "The worker is not ready"
	}
}

// reportInitFailure surfaces a failed init container on the Agent: the Ready
// condition carries the reason InitFailed with the container name and the
// termination message, and one warn line reports it with the repetition
// control.
func reportInitFailure(ctx context.Context, agent *kubeadpv1alpha1.Agent, obs initFailureObservation) {
	if obs.ContainerName == "" {
		return
	}
	text := strings.TrimSpace(strings.ReplaceAll(obs.Message, "\n", "; "))
	if len(text) > maxInitFailureMessage {
		text = text[:maxInitFailureMessage] + " ...[truncated]"
	}
	var message string
	if text == "" {
		message = fmt.Sprintf("init container %s failed (exit code %d) (no termination message reported)", obs.ContainerName, obs.ExitCode)
	} else {
		message = fmt.Sprintf("init container %s failed (exit code %d): %s", obs.ContainerName, obs.ExitCode, text)
	}
	setAgentCondition(agent, AgentConditionReady, metav1.ConditionFalse, "InitFailed", message)
	agent.Status.Ready = false
	logging.Fail(logf.FromContext(ctx), logging.LevelWarn,
		"agent-init-failure:"+agent.GetNamespace()+"/"+agent.GetName(),
		"start the Agent", fmt.Errorf("%s", message),
		logging.Object("Agent", agent.GetNamespace(), agent.GetName()),
		logging.Action("retry"),
		logging.Hint("the init container writes its reason into its termination message; fix the cause it names and the pod restarts it"))
}
