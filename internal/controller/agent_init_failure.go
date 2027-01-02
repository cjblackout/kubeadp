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

// currentServerPod returns the Agent's newest server pod that is not being
// deleted, or nil. An older pod beside a newer one does not count: what it
// shows is superseded.
func (r *AgentReconciler) currentServerPod(ctx context.Context, agent *kubeadpv1alpha1.Agent) *corev1.Pod {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(agent.Namespace), client.MatchingLabels(getServerLabels(agent.Name))); err != nil {
		return nil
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
	return current
}

// podStartProblem names what keeps the pod from starting, in the words of the
// cluster: no node takes it, or a container waits for more than its turn (an
// image that cannot be pulled, a missing Secret or ConfigMap, a crash loop).
// Empty when the pod is simply starting.
func podStartProblem(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	for i := range pod.Status.Conditions {
		c := &pod.Status.Conditions[i]
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Message != "" {
			return fmt.Sprintf("the pod is not scheduled: %s", c.Message)
		}
	}
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range statuses {
			w := statuses[i].State.Waiting
			if w == nil || w.Reason == "" || w.Reason == "PodInitializing" || w.Reason == "ContainerCreating" {
				continue
			}
			problem := fmt.Sprintf("container %s (image %s): %s", statuses[i].Name, statuses[i].Image, w.Reason)
			if w.Message != "" {
				problem += ": " + w.Message
			}
			if len(problem) > maxInitFailureMessage {
				problem = problem[:maxInitFailureMessage] + " ...[truncated]"
			}
			return problem
		}
	}
	return ""
}

// readyConditionFor returns the status, reason and message of the Agent's
// Ready condition when no init container is currently failing: the condition
// follows status.ready and names the cause when it is false. startProblem is
// what keeps the server pod from starting, empty when nothing does.
func readyConditionFor(ready, deploymentReady, workerReady bool, startProblem string) (metav1.ConditionStatus, string, string) {
	switch {
	case ready:
		return metav1.ConditionTrue, "Ready", "Agent deployment is ready and worker is responding"
	case !deploymentReady && startProblem != "":
		return metav1.ConditionFalse, "DeploymentNotReady", "Agent deployment is not ready: " + startProblem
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
