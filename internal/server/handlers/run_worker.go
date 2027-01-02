// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// runWorker is the worker (or orchestrator) behind a run, shared by every
// run route. The run is read with k8sClient (usually the impersonated caller
// client); the worker token Secret is always read with secretClient (the
// server's own identity), so read-only callers never need access to Secrets.
type runWorker struct {
	client *kubeadp.Client
	// jobID and the resource IDs identify the worker endpoint.
	jobID string
}

// workerAccess holds the minimum identifying data a worker route needs. It is
// produced by the run-kind-specific resolver below.
type workerAccess struct {
	// id is the worker session/job ID used in worker API paths.
	id      string
	agentNS string
	agent   string
}

// resolveJobWorkerClient looks up a Job, resolves its Agent and creates an
// internal/kubeadp client against the Agent's worker. It returns the worker
// ID and the resolved Job. The Job and Agent are read with k8sClient; the
// worker token Secret with secretClient (server identity).
func resolveJobWorkerClient(ctx context.Context, k8sClient client.Client, secretClient client.Client, clusterDomain, namespace, jobName string) (*kubeadp.Client, *kubeadpv1alpha1.Job, string, error) {
	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
		return nil, nil, "", fmt.Errorf("job not found: %w", err)
	}

	jobID := ""
	if job.Status.JobID != "" {
		jobID = job.Status.JobID
	} else if job.Status.Session != nil && job.Status.Session.ID != "" {
		jobID = job.Status.Session.ID
	}
	if jobID == "" {
		return nil, nil, "", fmt.Errorf("job %q: %w", jobName, errJobNotRun)
	}

	agentName := ""
	if job.Spec.AgentRef != nil {
		agentName = job.Spec.AgentRef.Name
	} else if job.Status.AgentRef != nil {
		agentName = job.Status.AgentRef.Name
	}
	if agentName == "" {
		return nil, nil, "", fmt.Errorf("job %q has no agent reference", jobName)
	}

	var agent kubeadpv1alpha1.Agent
	adpClient, _, _, err := workerClient(ctx, k8sClient, secretClient, clusterDomain, namespace, agentName, &agent)
	if err != nil {
		return nil, nil, "", err
	}
	return adpClient, &job, jobID, nil
}

// workerClient resolves an Agent, validates its server URL, reads its worker
// token Secret with the server identity and creates the internal client. It
// returns the client, the resolved Agent and the worker token.
func workerClient(ctx context.Context, k8sClient client.Client, secretClient client.Client, clusterDomain, namespace, agentName string, agent *kubeadpv1alpha1.Agent) (*kubeadp.Client, *kubeadpv1alpha1.Agent, string, error) {
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, agent); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q not found: %w", agentName, err)
	}
	if agent.Status.URL == "" {
		return nil, nil, "", fmt.Errorf("agent %q has no server URL in status", agentName)
	}
	if err := validateServerURL(agent.Status.URL, clusterDomain); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
	}

	var token string
	var secret corev1.Secret
	if err := secretClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: controller.KubeadpSecretNameFor(agent)}, &secret); err == nil {
		if tok, ok := secret.Data[controller.KubeadpAPITokenKey]; ok {
			token = strings.TrimSpace(string(tok))
		}
	}

	adpClient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed to create worker client: %w", err)
	}
	return adpClient, agent, token, nil
}
