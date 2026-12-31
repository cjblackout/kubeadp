// Copyright Contributors to the kubeadp project

package middleware

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	authv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubetesting "k8s.io/client-go/testing"

	"github.com/cjblackout/kubeadp/internal/server/oidc"

	"k8s.io/client-go/kubernetes/fake"
)

// successHandler is a simple handler that writes 200 OK for use in middleware tests.
var successHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

// fakeClientsetWithTokenReview creates a fake clientset with a TokenReview reactor
// that returns the specified authentication result.
func fakeClientsetWithTokenReview(authenticated bool, username, uid string, groups []string) *fake.Clientset {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		review := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview)
		review.Status = authv1.TokenReviewStatus{
			Authenticated: authenticated,
			User: authv1.UserInfo{
				Username: username,
				UID:      uid,
				Groups:   groups,
			},
		}
		return true, review, nil
	})
	return cs
}

// fakeClientsetWithError creates a fake clientset where TokenReview returns an error.
func fakeClientsetWithError(err error) *fake.Clientset {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
	return cs
}

func TestAuth_Disabled(t *testing.T) {
	cs := fake.NewSimpleClientset()
	middleware := Auth(cs, AuthConfig{Enabled: false})

	handler := middleware(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestAuth_NoHeader_AllowAnonymous(t *testing.T) {
	cs := fake.NewSimpleClientset()
	middleware := Auth(cs, AuthConfig{Enabled: true, AllowAnonymous: true})

	handler := middleware(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestAuth_NoHeader_RejectAnonymous(t *testing.T) {
	cs := fake.NewSimpleClientset()
	middleware := Auth(cs, AuthConfig{Enabled: true, AllowAnonymous: false})

	handler := middleware(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestAuth_InvalidHeaderFormat(t *testing.T) {
	tests := []struct {
		name   string
		header string
	}{
		{name: "Basic scheme", header: "Basic dXNlcjpwYXNz"},
		{name: "no space", header: "Bearertoken123"},
		{name: "empty bearer", header: "Bearer"},
		{name: "random string", header: "just-a-token"},
	}

	cs := fake.NewSimpleClientset()
	middleware := Auth(cs, AuthConfig{Enabled: true})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := middleware(successHandler)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", tt.header)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
			}
		})
	}
}

func TestAuth_TokenReviewError(t *testing.T) {
	cs := fakeClientsetWithError(context.DeadlineExceeded)
	middleware := Auth(cs, AuthConfig{Enabled: true})

	handler := middleware(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
}

func TestAuth_TokenNotAuthenticated(t *testing.T) {
	cs := fakeClientsetWithTokenReview(false, "", "", nil)
	middleware := Auth(cs, AuthConfig{Enabled: true})

	handler := middleware(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestAuth_TokenAuthenticated(t *testing.T) {
	cs := fakeClientsetWithTokenReview(true, "admin", "uid-123", []string{"system:masters", "dev-team"})
	middleware := Auth(cs, AuthConfig{Enabled: true})

	var capturedUserInfo *UserInfo
	captureHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedUserInfo = GetUserInfo(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	handler := middleware(captureHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer valid-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
	if capturedUserInfo == nil {
		t.Fatal("expected UserInfo in context, got nil")
	}
	if capturedUserInfo.Username != "admin" {
		t.Errorf("expected username %q, got %q", "admin", capturedUserInfo.Username)
	}
	if capturedUserInfo.UID != "uid-123" {
		t.Errorf("expected UID %q, got %q", "uid-123", capturedUserInfo.UID)
	}
	if len(capturedUserInfo.Groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(capturedUserInfo.Groups))
	}
	if capturedUserInfo.Groups[0] != "system:masters" {
		t.Errorf("expected group[0] %q, got %q", "system:masters", capturedUserInfo.Groups[0])
	}
	if capturedUserInfo.Groups[1] != "dev-team" {
		t.Errorf("expected group[1] %q, got %q", "dev-team", capturedUserInfo.Groups[1])
	}
}

func TestAuth_BearerCaseInsensitive(t *testing.T) {
	cs := fakeClientsetWithTokenReview(true, "user1", "uid-1", nil)
	middleware := Auth(cs, AuthConfig{Enabled: true})

	handler := middleware(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "bearer my-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d (bearer is case-insensitive), got %d", http.StatusOK, rec.Code)
	}
}

func TestGetUserInfo_WithValue(t *testing.T) {
	expected := &UserInfo{Username: "test-user", UID: "test-uid", Groups: []string{"g1"}}
	ctx := context.WithValue(context.Background(), UserInfoKey, expected)

	got := GetUserInfo(ctx)
	if got == nil {
		t.Fatal("expected non-nil UserInfo")
	}
	if got.Username != expected.Username {
		t.Errorf("expected username %q, got %q", expected.Username, got.Username)
	}
}

func TestGetUserInfo_WithoutValue(t *testing.T) {
	got := GetUserInfo(context.Background())
	if got != nil {
		t.Errorf("expected nil UserInfo, got %+v", got)
	}
}

func TestGetUserInfo_WrongType(t *testing.T) {
	ctx := context.WithValue(context.Background(), UserInfoKey, "not-a-userinfo")

	got := GetUserInfo(ctx)
	if got != nil {
		t.Errorf("expected nil UserInfo for wrong type, got %+v", got)
	}
}

func TestAuth_WebSocketAccessTokenQuery(t *testing.T) {
	cs := fakeClientsetWithTokenReview(true, "alice", "uid-1", nil)
	handler := Auth(cs, AuthConfig{Enabled: true, AllowAnonymous: false})(successHandler)

	// A WebSocket handshake may carry the token as access_token.
	req := httptest.NewRequest(http.MethodGet, "/terminal?access_token=abc", nil)
	req.Header.Set("Upgrade", "websocket")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("websocket with access_token: expected %d, got %d", http.StatusOK, rec.Code)
	}

	// A plain request must not accept the query parameter.
	req = httptest.NewRequest(http.MethodGet, "/terminal?access_token=abc", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("plain request with access_token: expected %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

type stubOIDC struct {
	issuerToken string
	fail        bool
}

func (s stubOIDC) CookieToken(r *http.Request) (string, bool) {
	c, err := r.Cookie("kubeadp_session")
	if err != nil {
		return "", false
	}
	return c.Value, true
}
func (s stubOIDC) Handles(token string) bool { return token == s.issuerToken || token == "bad-oidc" }
func (s stubOIDC) Authenticate(_ context.Context, token string) (*oidc.Identity, error) {
	if token == "bad-oidc" || s.fail {
		return nil, context.DeadlineExceeded
	}
	return &oidc.Identity{Username: "oidc:alice", Groups: []string{"oidc:dev"}}, nil
}

func TestAuth_OIDCTokenUsesPrefixedIdentityAndSkipsTokenReview(t *testing.T) {
	cs := fake.NewSimpleClientset() // no TokenReview reactor: a call would not authenticate
	h := Auth(cs, AuthConfig{Enabled: true, OIDC: stubOIDC{issuerToken: "oidc-token"}})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := GetUserInfo(r.Context())
		if u == nil || u.Username != "oidc:alice" || len(u.Groups) != 1 || u.Groups[0] != "oidc:dev" {
			t.Errorf("unexpected user %+v", u)
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer oidc-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
}

func TestAuth_RejectedOIDCTokenDoesNotFallBackToTokenReview(t *testing.T) {
	// A TokenReview that would accept everything must not rescue a rejected OIDC token.
	cs := fakeClientsetWithTokenReview(true, "system:admin", "", []string{"system:masters"})
	h := Auth(cs, AuthConfig{Enabled: true, OIDC: stubOIDC{}})(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer bad-oidc")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", w.Code)
	}
}

func TestAuth_NonOIDCTokenStillUsesTokenReview(t *testing.T) {
	cs := fakeClientsetWithTokenReview(true, "system:serviceaccount:ns:sa", "uid-1", nil)
	h := Auth(cs, AuthConfig{Enabled: true, OIDC: stubOIDC{issuerToken: "oidc-token"}})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u := GetUserInfo(r.Context()); u == nil || u.Username != "system:serviceaccount:ns:sa" {
			t.Errorf("unexpected user %+v", u)
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
}

func TestAuth_SessionCookieAuthenticatesAndRequiresCSRFHeaderForWrites(t *testing.T) {
	h := Auth(fake.NewSimpleClientset(), AuthConfig{Enabled: true, OIDC: stubOIDC{issuerToken: "cookie-token"}})(successHandler)
	do := func(method string, header bool) int {
		req := httptest.NewRequest(method, "/", nil)
		req.AddCookie(&http.Cookie{Name: "kubeadp_session", Value: "cookie-token"})
		if header {
			req.Header.Set("X-Requested-With", "kubeadp")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if c := do(http.MethodGet, false); c != http.StatusOK {
		t.Fatalf("GET with cookie: %d", c)
	}
	if c := do(http.MethodPost, false); c != http.StatusForbidden {
		t.Fatalf("POST with cookie and no CSRF header must be 403, got %d", c)
	}
	if c := do(http.MethodPost, true); c != http.StatusOK {
		t.Fatalf("POST with cookie and CSRF header: %d", c)
	}
}

type notAllowedOIDC struct{ stubOIDC }

func (notAllowedOIDC) Authenticate(_ context.Context, _ string) (*oidc.Identity, error) {
	return nil, oidc.ErrNotAllowed
}

func TestAuth_NotAllowedUserGets403(t *testing.T) {
	h := Auth(fake.NewSimpleClientset(), AuthConfig{Enabled: true, OIDC: notAllowedOIDC{stubOIDC{issuerToken: "t"}}})(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer t")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
}

func TestAuth_SessionCookieOnlyAcceptsConfiguredOIDCIssuer(t *testing.T) {
	// Tracks TokenReview calls: the fake wraps PrependReactor, so set the counter
	// in the reactor by wrapping.
	fakeCS := fake.NewSimpleClientset()
	counter := 0
	fakeCS.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		review := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview)
		counter++
		review.Status = authv1.TokenReviewStatus{Authenticated: true, User: authv1.UserInfo{Username: "system:admin"}}
		return true, review, nil
	})
	h := Auth(fakeCS, AuthConfig{Enabled: true, OIDC: stubOIDC{issuerToken: "cookie-token"}})(successHandler)

	// A session cookie carrying a token not issued by the configured OIDC issuer
	// must be refused with 401 and must never reach TokenReview, even though the
	// TokenReview would accept it.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: "kubeadp_session", Value: "kubernetes-sa-token"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 for cookie with non-OIDC token", w.Code)
	}
	if counter != 0 {
		t.Fatalf("TokenReview was called %d times, want 0 (non-OIDC cookie token must never be sent)", counter)
	}

	// A cookie carrying the configured issuer's token still works.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: "kubeadp_session", Value: "cookie-token"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 for cookie with configured OIDC token", w.Code)
	}
}

func TestAuth_CookieRequiresOIDCConfigured(t *testing.T) {
	// No OIDC configured: a session cookie (which could only have been set by an
	// OIDC login) must be refused, not sent to TokenReview.
	fakeCS := fake.NewSimpleClientset()
	counter := 0
	fakeCS.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		counter++
		return true, nil, nil
	})
	h := Auth(fakeCS, AuthConfig{Enabled: true})(successHandler)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: "kubeadp_session", Value: "some-token"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 when no OIDC is configured but a session cookie is present", w.Code)
	}
	if counter != 0 {
		t.Fatalf("TokenReview was called %d times, want 0", counter)
	}
}

// audienceToken builds a JWT-shaped token whose (unverified) "aud" claim is
// the given value; the fake clientset below does not know it by name, so the
// reviews refuse it regardless of the claim.
func audienceToken(aud any) string {
	payload := base64.RawURLEncoding.EncodeToString(mustJSON(map[string]any{"aud": aud}))
	return "header." + payload + ".signature"
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// fakeToken is one token of the audience-aware fake: its required audiences
// (nil = the default audience) and the identity the API server reports.
type fakeToken struct {
	aud  []string
	user string
}

// fakeAudienceClientset emulates the API server's audience rules: a token
// without a required audience authenticates only in a review without
// audiences, and a token with required audiences authenticates only when the
// review requests a non-empty set of audiences all contained in the token's,
// reporting the requested audiences in the status. It counts the reviews.
func fakeAudienceClientset(tokens map[string]fakeToken) (*fake.Clientset, *int) {
	cs := fake.NewSimpleClientset()
	calls := 0
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		review := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview)
		calls++
		status := authv1.TokenReviewStatus{}
		if ft, known := tokens[review.Spec.Token]; known {
			switch {
			case len(review.Spec.Audiences) == 0:
				if len(ft.aud) == 0 {
					status.Authenticated = true
					status.User = authv1.UserInfo{Username: ft.user, UID: "uid-" + ft.user}
				}
			default:
				match := len(ft.aud) > 0
				for _, want := range review.Spec.Audiences {
					if !slices.Contains(ft.aud, want) {
						match = false
						break
					}
				}
				if match {
					status.Authenticated = true
					status.Audiences = review.Spec.Audiences
					status.User = authv1.UserInfo{Username: ft.user, UID: "uid-" + ft.user}
				}
			}
		}
		review.Status = status
		return true, review, nil
	})
	return cs, &calls
}

func authMiddlewareRequest(t *testing.T, cs *fake.Clientset, token string) (int, *UserInfo) {
	t.Helper()
	var got *UserInfo
	h := Auth(cs, AuthConfig{Enabled: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = GetUserInfo(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, got
}

func TestAuth_ServerAudienceTokenIsAccepted(t *testing.T) {
	token := audienceToken("kubeadp-server")
	cs, calls := fakeAudienceClientset(map[string]fakeToken{
		token: {aud: []string{"kubeadp-server"}, user: "system:serviceaccount:agents:server"},
	})
	code, got := authMiddlewareRequest(t, cs, token)
	if code != http.StatusOK {
		t.Fatalf("status %d, want 200 for the server-audience token", code)
	}
	if got == nil || got.Username != "system:serviceaccount:agents:server" {
		t.Fatalf("unexpected user %+v", got)
	}
	if *calls != 2 {
		t.Fatalf("TokenReview called %d times, want 2 (plain, then with the server audience)", *calls)
	}
}

func TestAuth_MeshAudienceTokenIsRefused(t *testing.T) {
	token := audienceToken("kubeadp-mesh")
	cs, calls := fakeAudienceClientset(map[string]fakeToken{
		token: {aud: []string{"kubeadp-mesh"}, user: "system:serviceaccount:agents:mesh"},
	})
	code, got := authMiddlewareRequest(t, cs, token)
	if code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 for the mesh-audience token", code)
	}
	if got != nil {
		t.Fatalf("unexpected user %+v", got)
	}
	// The "aud" claim names no server audience: the second review is skipped.
	if *calls != 1 {
		t.Fatalf("TokenReview called %d times, want 1 (the aud claim must skip the second review)", *calls)
	}
}

func TestAuth_UnknownAudienceTokenIsRefused(t *testing.T) {
	token := audienceToken("some-other-audience")
	cs, calls := fakeAudienceClientset(map[string]fakeToken{
		token: {aud: []string{"some-other-audience"}, user: "system:serviceaccount:agents:other"},
	})
	code, _ := authMiddlewareRequest(t, cs, token)
	if code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 for the unknown-audience token", code)
	}
	// The "aud" claim is readable and names no server audience: one review.
	if *calls != 1 {
		t.Fatalf("TokenReview called %d times, want 1", *calls)
	}
}

func TestAuth_DefaultAudienceTokenUnchanged(t *testing.T) {
	// A plain (non-JWT) token the API server accepts without an audience:
	// it authenticates in the first review and no second review runs.
	cs, calls := fakeAudienceClientset(map[string]fakeToken{
		"default-token": {aud: nil, user: "system:serviceaccount:agents:default"},
	})
	code, got := authMiddlewareRequest(t, cs, "default-token")
	if code != http.StatusOK {
		t.Fatalf("status %d, want 200 for the default-audience token", code)
	}
	if got == nil || got.Username != "system:serviceaccount:agents:default" {
		t.Fatalf("unexpected user %+v", got)
	}
	if *calls != 1 {
		t.Fatalf("TokenReview called %d times, want 1", *calls)
	}
}

func TestAuth_InvalidTokenIsRefused(t *testing.T) {
	cs, calls := fakeAudienceClientset(map[string]fakeToken{})
	code, _ := authMiddlewareRequest(t, cs, "not-a-jwt")
	if code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 for the invalid token", code)
	}
	// The token is not a decodable JWT, so the claim cannot be read and the
	// second review still runs (the reviews stay authoritative).
	if *calls != 2 {
		t.Fatalf("TokenReview called %d times, want 2", *calls)
	}
}

func TestAuth_AudClaimIsNotTrustedToAccept(t *testing.T) {
	// A token whose aud claim names the server audience but which the API
	// server refuses (an unknown/forged token) must be refused: the claim only
	// decides whether the second review runs, never whether it passes.
	token := audienceToken([]string{"kubeadp-server"})
	cs, calls := fakeAudienceClientset(map[string]fakeToken{})
	code, _ := authMiddlewareRequest(t, cs, token)
	if code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 for the forged server-audience token", code)
	}
	if *calls != 2 {
		t.Fatalf("TokenReview called %d times, want 2", *calls)
	}
}

func TestAuth_ServerAudienceWithExtraAudienceIsRefused(t *testing.T) {
	// A second review that authenticates but reports a further audience must
	// be refused: only a token whose verified audience is exactly the server
	// audience is admitted.
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		review := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview)
		review.Status = authv1.TokenReviewStatus{
			Authenticated: len(review.Spec.Audiences) == 1 && review.Spec.Audiences[0] == "kubeadp-server",
			Audiences:     review.Spec.Audiences,
			User:          authv1.UserInfo{Username: "system:serviceaccount:agents:multi"},
		}
		// Emulate a review that reports one more audience than it was asked.
		if len(review.Spec.Audiences) == 1 {
			review.Status.Audiences = append(review.Status.Audiences, "another")
		}
		return true, review, nil
	})
	code, _ := authMiddlewareRequest(t, cs, "multi-token")
	if code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 when the review reports an extra audience", code)
	}
}

func TestJWTAudiences(t *testing.T) {
	tests := []struct {
		name   string
		token  string
		want   []string
		wantOK bool
	}{
		{name: "string aud", token: audienceToken("kubeadp-server"), want: []string{"kubeadp-server"}, wantOK: true},
		{name: "array aud", token: audienceToken([]string{"a", "b"}), want: []string{"a", "b"}, wantOK: true},
		{name: "no aud", token: "header." + base64.RawURLEncoding.EncodeToString(mustJSON(map[string]any{"sub": "x"})) + ".s", wantOK: false},
		{name: "not a jwt", token: "plain-token", wantOK: false},
		{name: "bad payload", token: "header.!!!.s", wantOK: false},
		{name: "non-string aud", token: audienceToken(42), wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := jwtAudiences(tt.token)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && !slices.Equal(got, tt.want) {
				t.Fatalf("aud = %v, want %v", got, tt.want)
			}
		})
	}
}
