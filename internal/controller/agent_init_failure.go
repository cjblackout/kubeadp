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
// terminated with a non-zero exit code and returns the newest failure.
func observeInitContainerFailure(pod *corev1.Pod) initFailureObservation {
	obs := initFailureObservation{}
	for i := range pod.Status.InitContainerStatuses {
		cs := &pod.Status.InitContainerStatuses[i]
		term := newestTermination(cs)
		if term == nil || term.ExitCode == 0 {
			continue
		}
		if term.FinishedAt.After(obs.FinishedAt.Time) {
			obs = initFailureObservation{
				ContainerName: cs.Name,
				Message:       term.Message,
				ExitCode:      term.ExitCode,
				FinishedAt:    term.FinishedAt,
			}
		}
	}
	return obs
}

// observeServerInitFailure finds the newest failed init container across the
// Agent's server pods. During a rollout the Agent can have two pods; the
// newest failure counts.
func (r *AgentReconciler) observeServerInitFailure(ctx context.Context, agent *kubeadpv1alpha1.Agent) initFailureObservation {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(agent.Namespace), client.MatchingLabels(getServerLabels(agent.Name))); err != nil {
		return initFailureObservation{}
	}
	obs := initFailureObservation{}
	for i := range pods.Items {
		if o := observeInitContainerFailure(&pods.Items[i]); o.FinishedAt.After(obs.FinishedAt.Time) {
			obs = o
		}
	}
	return obs
}

// reportInitFailure surfaces a failed init container on the Agent: the Ready
// condition carries the reason InitFailed with the container name and the
// termination message, and one warn line reports it with the repetition
// control.
func reportInitFailure(ctx context.Context, agent *kubeadpv1alpha1.Agent, obs initFailureObservation) {
	if obs.ContainerName == "" {
		return
	}
	text := strings.ReplaceAll(obs.Message, "\n", "; ")
	if len(text) > maxInitFailureMessage {
		text = text[:maxInitFailureMessage] + " ...[truncated]"
	}
	message := fmt.Sprintf("init container %s failed (exit code %d): %s", obs.ContainerName, obs.ExitCode, text)
	setAgentCondition(agent, AgentConditionReady, metav1.ConditionFalse, "InitFailed", message)
	agent.Status.Ready = false
	logging.Fail(logf.FromContext(ctx), logging.LevelWarn,
		"agent-init-failure:"+agent.GetNamespace()+"/"+agent.GetName(),
		"start the Agent", fmt.Errorf("%s", message),
		logging.Object("Agent", agent.GetNamespace(), agent.GetName()),
		logging.Action("retry"),
		logging.Hint("the init container writes its reason into its termination message; fix the cause it names and the pod restarts it"))
}
