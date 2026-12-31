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
	"github.com/cjblackout/kubeadp/internal/controller"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// ExtractBearerToken returns the RFC 6750 bearer token of an Authorization
// header, or "" when there is none.
func ExtractBearerToken(authHeader string) string {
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
//     through the label the controller puts on its server pod (kubeadp.io/agent);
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

	agentName := pod.Labels[agentLabelKey]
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

// meshRunCtxKey carries the authenticated run principal of a self-issued
// request (a run that starts a job through the operator).
type meshRunCtxKey struct{}

// WithMeshRun returns a context carrying the authenticated run principal.
func WithMeshRun(ctx context.Context, p *a2a.Principal) context.Context {
	return context.WithValue(ctx, meshRunCtxKey{}, p)
}

// meshRunFromContext returns the authenticated run principal, if any.
func meshRunFromContext(ctx context.Context) (*a2a.Principal, bool) {
	p, ok := ctx.Value(meshRunCtxKey{}).(*a2a.Principal)
	return p, ok
}

// resolveMeshRun is like resolveMeshAgent but resolves a kubeadp-mesh token to
// any run principal (an Agent, an AgentSession or a Job) instead of only an
// Agent. It authenticates a run that starts a job directly through the
// operator: a session or a job presents its own operator-managed ServiceAccount
// token (SPEC §7.3). The token is verified with a mesh-audience TokenReview,
// must be bound to a Pod, and the Pod must belong to the resolved principal (or
// its hosting Agent). The subject -> principal mapping comes from the compiled
// bundle, so an unknown ServiceAccount is refused.
//
// Return conventions mirror resolveMeshAgent:
//
//   - (principal, http.StatusOK, nil) — a valid mesh credential;
//   - (nil, http.StatusForbidden, nil) — a mesh token that does not resolve to
//     a usable run (an "unknown_principal" denial is recorded, NO response is
//     written);
//   - (nil, 0, nil) — not a usable mesh credential; the caller falls through;
//   - (nil-or-principal, 0, err) — a Kubernetes API failure.
func resolveMeshRun(ctx context.Context, k8sClient client.Client, clientset kubernetes.Interface, loadBundle func(context.Context) (*a2a.PolicyBundle, error), token string) (*a2a.Principal, int, error) {
	if token == "" || loadBundle == nil {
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
		return resolveRunAccessToken(ctx, clientset, loadBundle, token)
	}

	saNS, saName, ok := parseServiceAccountUsername(res.Status.User.Username)
	if !ok || saNS == "" || saName == "" {
		return nil, 0, nil
	}

	forbidden := func() (*a2a.Principal, int, error) {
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
		return nil, 0, err
	}
	if podUID != "" && string(pod.UID) != podUID {
		return forbidden()
	}

	// Load the compiled policy bundle only after the token is confirmed to be a
	// valid pod-bound kubeadp-mesh credential, so a broken policy store does not
	// block regular user requests.
	bundle, err := loadBundle(ctx)
	if err != nil {
		return nil, 0, err
	}
	if bundle == nil {
		return nil, 0, nil
	}

	// The subject -> principal mapping is authoritative for which runs exist.
	p, ok := bundle.Principals["system:serviceaccount:"+saNS+":"+saName]
	if !ok || p.Namespace != saNS {
		return forbidden()
	}

	// The presenting pod must belong to the resolved principal (or, for a job
	// running inside its hosting Agent's pod, to that Agent).
	switch p.Kind {
	case a2a.PrincipalKindAgent, a2a.PrincipalKindSession:
		if pod.Labels[agentLabelKey] != p.Agent {
			return forbidden()
		}
	case a2a.PrincipalKindJob:
		if pod.Labels[controller.JobLabelKey] != p.Name && pod.Labels[agentLabelKey] != p.Agent {
			return forbidden()
		}
	default:
		return forbidden()
	}

	return &p, http.StatusOK, nil
}

// resolveRunAccessToken resolves the access token the operator delivers to a
// session or a job (its own ServiceAccount, the audience of the API server).
// It is the only credential inside a run, so a run that starts a job with it is
// checked and recorded as that run and never as an ordinary user. The operator
// issues it for the run itself, not for a pod, so there is no pod to check.
//
// The return conventions are those of resolveMeshRun.
func resolveRunAccessToken(ctx context.Context, clientset kubernetes.Interface, loadBundle func(context.Context) (*a2a.PolicyBundle, error), token string) (*a2a.Principal, int, error) {
	res, err := clientset.AuthenticationV1().TokenReviews().Create(ctx, &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, 0, err
	}
	if !res.Status.Authenticated {
		return nil, 0, nil
	}
	saNS, saName, ok := parseServiceAccountUsername(res.Status.User.Username)
	if !ok || !strings.HasPrefix(saName, a2a.SessionSAPrefix) && !strings.HasPrefix(saName, a2a.JobSAPrefix) {
		return nil, 0, nil
	}
	bundle, err := loadBundle(ctx)
	if err != nil {
		return nil, 0, err
	}
	if bundle != nil {
		p, known := bundle.Principals["system:serviceaccount:"+saNS+":"+saName]
		if known && p.Namespace == saNS && (p.Kind == a2a.PrincipalKindSession || p.Kind == a2a.PrincipalKindJob) {
			return &p, http.StatusOK, nil
		}
	}
	a2a.RecordDenied("unknown_principal", saNS)
	return nil, http.StatusForbidden, nil
}

// tokenReviewA2AUser authenticates a user bearer token (OIDC ID token when
// configured and handled by the OIDC authenticator, otherwise a Kubernetes
// TokenReview) and returns the user info, or nil if the token is invalid.
func tokenReviewA2AUser(r *http.Request, clientset kubernetes.Interface, authConfig authmiddleware.AuthConfig, token string) (*authmiddleware.UserInfo, error) {
	if authConfig.OIDC != nil && authConfig.OIDC.Handles(token) {
		id, err := authConfig.OIDC.Authenticate(r.Context(), token)
		if err != nil {
			return nil, err
		}
		return &authmiddleware.UserInfo{
			Username: id.Username,
			Groups:   id.Groups,
		}, nil
	}
	res, err := clientset.AuthenticationV1().TokenReviews().Create(r.Context(), &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, err
	}
	if !res.Status.Authenticated {
		return nil, nil
	}
	return &authmiddleware.UserInfo{
		Username: res.Status.User.Username,
		UID:      res.Status.User.UID,
		Groups:   res.Status.User.Groups,
	}, nil
}

// recordA2AAudit writes one metadata-only audit row for an A2A message or read,
// never recording message text or file content.
func recordA2AAudit(ctx context.Context, audit *A2AAuditHandler, ts int64, from, to a2a.Principal, msgID string, size int64, outcome, reason, rule string) {
	ref := func(p a2a.Principal) types.A2ARunRef {
		return types.A2ARunRef{Kind: string(p.Kind), Name: p.Name, Agent: p.Agent, Namespace: p.Namespace}
	}
	audit.appendAudit(ctx, types.A2AAuditEntry{
		Timestamp:   ts,
		FromAgentID: from.Agent,
		ToAgentID:   to.Agent,
		FromRun:     ref(from),
		ToRun:       ref(to),
		MessageID:   msgID,
		MessageSize: size,
		Channel:     "server",
		Outcome:     outcome,
		Reason:      reason,
		Rule:        rule,
		Namespace:   from.Namespace,
	}, from.Team, to.Team)
}
