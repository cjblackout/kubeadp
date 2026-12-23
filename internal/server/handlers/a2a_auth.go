// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func extractBearerToken(authHeader string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(authHeader, prefix))
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(types.ErrorResponse{Error: msg, Code: status})
}

func parseServiceAccountUsername(username string) (string, string, bool) {
	const prefix = "system:serviceaccount:"
	if !strings.HasPrefix(username, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(username, prefix)
	parts := strings.SplitN(rest, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// meshAgentIdentity is the Agent identity derived from a kubeadp-mesh token:
// the one Agent the authenticated account may act for.
type meshAgentIdentity struct {
	// Namespace is the caller ServiceAccount's (and the Agent's) namespace.
	Namespace string
	// Agent is the Agent name the account belongs to.
	Agent string
	// Team is the Agent's peer group (spec.teamRef), empty when unset.
	Team string
}

// resolveMeshAgent is the single mesh-token -> Agent mapping used by every
// handler that authenticates a daemon (directory, audit, policy). It verifies
// a kubeadp-mesh audience token and resolves it to exactly one Agent:
//
//  1. TokenReview with the mesh audience (unauthenticated or wrong audience is
//     not a mesh credential at all);
//  2. the token's ServiceAccount (from the TokenReview user), which must be
//     bound to a Pod (the API server fills the pod-name/pod-uid user extras
//     for projected tokens, SPEC §7.3);
//  3. the Pod (UID checked against the token binding), resolved to its Agent
//     through the labels the controller puts on pods (kubeadp.io/agent on
//     Agent server pods, kubeadp.io/job -> spec.agentRef on job pods);
//  4. the Pod's ServiceAccount must be that Agent's operator-managed account
//     (a2a.AgentSAName): the label alone would let any workload claim an
//     Agent's identity, so an Agent can only ever act for itself.
//
// Return conventions (shared by the directory and audit handlers):
//
//   - (identity, http.StatusOK, nil) — a valid mesh credential bound to an
//     Agent pod;
//   - (nil, http.StatusForbidden, nil) — a mesh-audience token that does not
//     resolve to an Agent pod (an "unknown_principal" denial is recorded, NO
//     response is written);
//   - (nil, 0, nil) — not a usable mesh credential (no/wrong token); the
//     caller decides (fall through to the user path);
//   - (identity-or-nil, 0, err) — a Kubernetes API failure (the identity, when
//     non-nil, only carries the namespace derived so far); the caller writes
//     the error response.
func resolveMeshAgent(ctx context.Context, k8sClient client.Client, clientset kubernetes.Interface, token string) (*meshAgentIdentity, int, error) {
	if token == "" {
		return nil, 0, nil
	}

	tr := &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     token,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}
	res, err := clientset.AuthenticationV1().TokenReviews().Create(ctx, tr, metav1.CreateOptions{})
	if err != nil {
		return nil, 0, err
	}
	if !res.Status.Authenticated || !slices.Contains(res.Status.Audiences, a2a.DefaultMeshAudience) {
		return nil, 0, nil
	}

	saNS, saName, ok := parseServiceAccountUsername(res.Status.User.Username)
	if !ok || saNS == "" || saName == "" {
		return nil, 0, nil
	}

	forbidden := func() (*meshAgentIdentity, int, error) {
		a2a.RecordDenied("unknown_principal", saNS)
		return nil, http.StatusForbidden, nil
	}

	// The token must be bound to the pod that presents it.
	podName := firstExtra(res.Status.User.Extra, meshTokenPodNameKey)
	if podName == "" {
		return forbidden()
	}
	podUID := firstExtra(res.Status.User.Extra, meshTokenPodUIDKey)

	var pod corev1.Pod
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: saNS, Name: podName}, &pod); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return forbidden()
		}
		return &meshAgentIdentity{Namespace: saNS}, 0, err
	}
	if podUID != "" && string(pod.UID) != podUID {
		return forbidden()
	}

	// Agent server pod: kubeadp.io/agent=<agent name>. Job pod:
	// kubeadp.io/job=<job name>; the job names its Agent.
	agentName := pod.Labels[agentLabelKey]
	if agentName == "" {
		if jobName := pod.Labels[jobLabelKey]; jobName != "" {
			var job kubeadpv1alpha1.Job
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: saNS, Name: jobName}, &job); err != nil {
				if client.IgnoreNotFound(err) == nil {
					return forbidden()
				}
				return &meshAgentIdentity{Namespace: saNS}, 0, err
			}
			if job.Spec.AgentRef != nil {
				agentName = job.Spec.AgentRef.Name
			}
		}
	}
	if agentName == "" {
		return forbidden()
	}

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: saNS, Name: agentName}, &agent); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return forbidden()
		}
		return &meshAgentIdentity{Namespace: saNS}, 0, err
	}

	// The account itself must be the Agent's operator-managed ServiceAccount,
	// so an authenticated account maps to exactly one Agent.
	if saName != a2a.AgentSAName(agent.Name) {
		return forbidden()
	}

	return &meshAgentIdentity{Namespace: saNS, Agent: agent.Name, Team: agentTeamName(&agent)}, http.StatusOK, nil
}
