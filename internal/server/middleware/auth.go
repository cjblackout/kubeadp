// Copyright Contributors to the kubeadp project

// Package middleware provides HTTP middleware for the kubeadp server.
package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"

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
						http.Error(w, "Missing "+oidc.RefreshHeader+" header", http.StatusForbidden)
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
				http.Error(w, "Authorization header required", http.StatusUnauthorized)
				return
			}

			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				http.Error(w, "Invalid authorization header format", http.StatusUnauthorized)
				return
			}

			token := parts[1]

			// A session cookie may only carry a token of the configured OIDC issuer.
			// Anything else in the cookie is refused here and never sent to TokenReview,
			// so a browser that somehow holds a Kubernetes token cannot use it as a
			// session. Bearer header tokens are not restricted.
			if fromCookie && (config.OIDC == nil || !config.OIDC.Handles(token)) {
				log.V(1).Info("session cookie token refused: not issued by the configured OIDC issuer")
				http.Error(w, "Invalid or expired token", http.StatusUnauthorized)
				return
			}

			if config.OIDC != nil && config.OIDC.Handles(token) {
				id, err := config.OIDC.Authenticate(r.Context(), token)
				if err != nil {
					log.V(1).Info("OIDC token rejected", "error", err.Error())
					if errors.Is(err, oidc.ErrNotAllowed) {
						http.Error(w, "This account is not allowed to use the dashboard", http.StatusForbidden)
						return
					}
					http.Error(w, "Invalid or expired token", http.StatusUnauthorized)
					return
				}
				userInfo := UserInfo{Username: id.Username, Groups: id.Groups}
				ctx := context.WithValue(r.Context(), UserInfoKey, &userInfo)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Validate token using TokenReview API
			tokenReview := &authv1.TokenReview{
				Spec: authv1.TokenReviewSpec{
					Token: token,
				},
			}

			result, err := clientset.AuthenticationV1().TokenReviews().Create(
				r.Context(),
				tokenReview,
				metav1.CreateOptions{},
			)
			if err != nil {
				log.Error(err, "Failed to validate token")
				http.Error(w, "Failed to validate token", http.StatusInternalServerError)
				return
			}

			if !result.Status.Authenticated {
				http.Error(w, "Invalid or expired token", http.StatusUnauthorized)
				return
			}

			// Store user info in context
			userInfo := UserInfo{
				Username: result.Status.User.Username,
				UID:      result.Status.User.UID,
				Groups:   result.Status.User.Groups,
			}

			ctx := context.WithValue(r.Context(), UserInfoKey, &userInfo)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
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
