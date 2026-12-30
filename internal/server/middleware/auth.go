// Copyright Contributors to the kubeadp project

// Package middleware provides HTTP middleware for the kubeadp server.
package middleware

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
)

var log = ctrl.Log.WithName("auth")

// contextKey is a custom type for context keys to avoid collisions
type contextKey string

// Context keys for user info
const (
	UserInfoKey contextKey = "userInfo"
)

// UserInfo contains authenticated user information
type UserInfo struct {
	Username string
	UID      string
	Groups   []string
}

// AuthConfig holds authentication configuration
type AuthConfig struct {
	// Enabled controls whether authentication is enforced
	Enabled bool
	// AllowAnonymous allows unauthenticated requests (for development)
	AllowAnonymous bool
	// OIDC, when set, verifies ID tokens of its issuer itself (the Kubernetes
	// API server does not need to trust that issuer). Other tokens, such as
	// ServiceAccount tokens, still go through TokenReview.
	OIDC OIDCAuthenticator
}

// OIDCAuthenticator verifies tokens of an external OIDC issuer.
type OIDCAuthenticator interface {
	// Handles reports whether the token claims to come from this issuer.
	Handles(token string) bool
	// Authenticate verifies the token and returns the prefixed identity. It
	// returns an error wrapping oidc.ErrNotAllowed for a valid token of a user
	// who may not use the server.
	Authenticate(ctx context.Context, token string) (*oidc.Identity, error)
	// CookieToken returns the ID token of the browser session cookie, if any.
	CookieToken(r *http.Request) (string, bool)
}

// Auth creates an authentication middleware
// Auth returns the authentication middleware.
func Auth(clientset kubernetes.Interface, config AuthConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !config.Enabled {
				// Auth disabled, pass through
				next.ServeHTTP(w, r)
				return
			}

			// Extract Bearer token from Authorization header
			authHeader := r.Header.Get("Authorization")
			// Browsers cannot set headers on WebSocket handshakes, so the
			// terminal passes its token as access_token on upgrade requests.
			if authHeader == "" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				if t := r.URL.Query().Get("access_token"); t != "" {
					authHeader = "Bearer " + t
				}
			}
			// A signed-in browser authenticates with its session cookie (HttpOnly, so
			// page scripts never hold the token). Cookie requests that change state
			// must carry a header a cross-site form cannot set (CSRF).
			fromCookie := false
			if authHeader == "" && config.OIDC != nil {
				if raw, ok := config.OIDC.CookieToken(r); ok {
					if !safeMethod(r.Method) && r.Header.Get(oidc.RefreshHeader) == "" {
						authRespond(w, r, http.StatusForbidden, "Missing "+oidc.RefreshHeader+" header")
						return
					}
					authHeader = "Bearer " + raw
					fromCookie = true
				}
			}
			if authHeader == "" {
				if config.AllowAnonymous {
					next.ServeHTTP(w, r)
					return
				}
				authRespond(w, r, http.StatusUnauthorized, "Authorization header required")
				return
			}

			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				authRespond(w, r, http.StatusUnauthorized, "Invalid authorization header format")
				return
			}

			token := parts[1]

			// A session cookie may only carry a token of the configured OIDC issuer.
			// Anything else in the cookie is refused here and never sent to TokenReview,
			// so a browser that somehow holds a Kubernetes token cannot use it as a
			// session. Bearer header tokens are not restricted.
			if fromCookie && (config.OIDC == nil || !config.OIDC.Handles(token)) {
				log.V(1).Info("session cookie token refused: not issued by the configured OIDC issuer")
				authRespond(w, r, http.StatusUnauthorized, "Invalid or expired token")
				return
			}

			if config.OIDC != nil && config.OIDC.Handles(token) {
				id, err := config.OIDC.Authenticate(r.Context(), token)
				if err != nil {
					log.V(1).Info("OIDC token rejected", "error", err.Error())
					if errors.Is(err, oidc.ErrNotAllowed) {
						authRespond(w, r, http.StatusForbidden, "This account is not allowed to use the dashboard")
						return
					}
					authRespond(w, r, http.StatusUnauthorized, "Invalid or expired token")
					return
				}
				userInfo := UserInfo{Username: id.Username, Groups: id.Groups}
				logging.SetRequestUser(w, userInfo.Username)
				ctx := context.WithValue(r.Context(), UserInfoKey, &userInfo)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Validate token using TokenReview API
			userInfo, err := ReviewToken(r.Context(), clientset, token)
			if err != nil {
				logging.RequestFail(r, logging.LevelError, "authenticate the caller",
					"validate the access token", err, logging.Int("status", http.StatusInternalServerError), logging.Action("gave-up"))
				http.Error(w, "Failed to validate token", http.StatusInternalServerError)
				return
			}
			if userInfo == nil {
				authRespond(w, r, http.StatusUnauthorized, "Invalid or expired token")
				return
			}

			// Store user info in context
			logging.SetRequestUser(w, userInfo.Username)
			ctx := context.WithValue(r.Context(), UserInfoKey, userInfo)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ReviewToken authenticates a bearer token against the Kubernetes API server
// and returns the identity it resolves to, or nil when the token is not
// accepted. An error means the Kubernetes API itself failed; the caller
// answers 500 for it, never 401.
//
// The normal TokenReview without audiences runs first, so every token the API
// server accepts as-is (users, the per-run access tokens) authenticates
// exactly as before. Only a token that does not is reviewed once more with
// the audience a2a.DefaultServerAudience, and is accepted only if that review
// authenticates and reports exactly that audience. This admits the
// ServiceAccount token the controller projects into every Agent for the
// operator control plane, while tokens of any other audience (such as
// kubeadp-mesh) stay refused on this API. The "aud" claim is decoded without
// verification solely to skip the second review for a token that cannot match
// it; the review itself stays authoritative.
func ReviewToken(ctx context.Context, clientset kubernetes.Interface, token string) (*UserInfo, error) {
	status, err := reviewToken(ctx, clientset, token, nil)
	if err != nil {
		return nil, err
	}
	if status != nil {
		return userInfoOf(status), nil
	}
	if aud, ok := jwtAudiences(token); ok && !slices.Contains(aud, a2a.DefaultServerAudience) {
		return nil, nil
	}
	status, err = reviewToken(ctx, clientset, token, []string{a2a.DefaultServerAudience})
	if err != nil {
		return nil, err
	}
	if status == nil {
		return nil, nil
	}
	// Accept only a token whose verified audience is exactly the server
	// audience; a token that also carries any further audience is refused.
	if len(status.Audiences) != 1 || status.Audiences[0] != a2a.DefaultServerAudience {
		return nil, nil
	}
	return userInfoOf(status), nil
}

// reviewToken runs one TokenReview with the given audiences and returns the
// authenticated status, or a nil status when the review did not authenticate.
func reviewToken(ctx context.Context, clientset kubernetes.Interface, token string, audiences []string) (*authv1.TokenReviewStatus, error) {
	review := &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     token,
			Audiences: audiences,
		},
	}
	result, err := clientset.AuthenticationV1().TokenReviews().Create(
		ctx,
		review,
		metav1.CreateOptions{},
	)
	if err != nil {
		return nil, err
	}
	if !result.Status.Authenticated {
		return nil, nil
	}
	return &result.Status, nil
}

// jwtAudiences decodes the "aud" claim of a JWT without verifying the
// signature. It is used only to skip a review that cannot succeed, never to
// accept a token, so an untrusted claim cannot grant access. It returns the
// claim values and false when the token is not a decodable JWT or carries no
// string audience claim.
func jwtAudiences(token string) ([]string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
	}
	if err != nil {
		return nil, false
	}
	var claims struct {
		Aud any `json:"aud"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, false
	}
	switch aud := claims.Aud.(type) {
	case string:
		return []string{aud}, true
	case []any:
		vals := make([]string, 0, len(aud))
		for _, v := range aud {
			if s, ok := v.(string); ok {
				vals = append(vals, s)
			}
		}
		return vals, true
	default:
		return nil, false
	}
}

func userInfoOf(status *authv1.TokenReviewStatus) *UserInfo {
	return &UserInfo{
		Username: status.User.Username,
		UID:      status.User.UID,
		Groups:   status.User.Groups,
	}
}

// authRespond answers a refused request (401 or 403) and logs the decision at
// info level with the reason, so an administrator sees in the log why a
// caller was refused. The reason never contains the token.
func authRespond(w http.ResponseWriter, r *http.Request, status int, reason string) {
	logging.RequestLog(r, logging.LevelInfo, "request refused by authentication",
		errors.New(reason), logging.Int("status", status), logging.Action("ignored"))
	http.Error(w, reason, status)
}

// GetUserInfo retrieves user info from the request context
func GetUserInfo(ctx context.Context) *UserInfo {
	if userInfo, ok := ctx.Value(UserInfoKey).(*UserInfo); ok {
		return userInfo
	}
	return nil
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}
