// Copyright Contributors to the kubeadp project

// Package server implements the kubeadp UI server.
package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server/handlers"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
	servertypes "github.com/cjblackout/kubeadp/internal/server/types"
	"github.com/cjblackout/kubeadp/ui"
)

var log = ctrl.Log.WithName("server")

// scheme is the runtime scheme for the server
var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(scheme))
	utilruntime.Must(kubeadpv1alpha1.AddToScheme(scheme))
}

// Options holds the server configuration
type Options struct {
	// Address is the address the server listens on (e.g., ":2746")
	Address string
	// BaseURL is the base URL path for the UI (e.g., "/kubeadp")
	BaseURL string
	// AuthEnabled enables token-based authentication
	AuthEnabled bool
	// AuthAllowAnonymous allows unauthenticated requests when auth is enabled
	AuthAllowAnonymous bool
	// CORSAllowedOrigins is a list of allowed CORS origins. Empty means same-origin only.
	CORSAllowedOrigins []string
	// APIRateLimit is the maximum number of concurrent API requests. 0 means no limit.
	APIRateLimit int
	// OIDC, when set, enables login with an external OIDC provider (the server
	// verifies the provider's ID tokens itself). Requires AuthEnabled.
	OIDC *oidc.Provider
	// TrustedProxyCIDRs is a list of CIDR ranges (or IPs) of trusted reverse proxies
	// whose X-Forwarded-For header may be used to determine the client IP.
	// Empty means forwarded headers are ignored.
	TrustedProxyCIDRs []string
	// AccessGrantAny permits binding any Role/ClusterRole and owning any access
	// rule. When false only AccessGrantRoles may be bound and no own rules may
	// be declared. It mirrors the controller's access grant policy so the roles
	// endpoint reports what the operator will actually grant.
	AccessGrantAny bool
	// AccessGrantRoles is the allow-list of Role/ClusterRole names the operator
	// may bind when AccessGrantAny is false.
	AccessGrantRoles []string
	// ControllerServiceAccount is the name of the operator ServiceAccount that
	// 'Available for Access' grant objects are bound to. It lives in the same
	// namespace as the server. Empty (KUBEADP_CONTROLLER_SERVICE_ACCOUNT not
	// set) disables releases with a clear error rather than guessing a name.
	ControllerServiceAccount string
	// TLSCertPath is the path to a PEM server certificate. When non-empty the
	// server serves HTTPS on the same address as plain HTTP; an empty value
	// leaves the server on plain HTTP. The certificate and key are re-read when
	// the files change (a mounted Secret update is picked up without a restart).
	TLSCertPath string
	// TLSKeyPath is the path to the PEM private key paired with TLSCertPath.
	TLSKeyPath string
}

// AuthMode returns the effective authentication mode for the given server options.
func AuthMode(opts Options) string {
	if !opts.AuthEnabled {
		return "disabled"
	}
	if opts.AuthAllowAnonymous {
		return "anonymous"
	}
	if opts.OIDC != nil {
		return "oidc"
	}
	return "token"
}

// Server is the kubeadp UI server
type Server struct {
	opts          Options
	httpServer    *http.Server
	k8sClient     client.Client
	clientset     kubernetes.Interface
	restConfig    *rest.Config
	startTime     time.Time
	clusterDomain string
	// accessGrantAny and accessGrantRoles mirror opts.AccessGrant* for use in
	// route registration.
	accessGrantAny   bool
	accessGrantRoles []string
	// controllerServiceAccount is the operator ServiceAccount that 'Available
	// for Access' grant objects are bound to. Empty disables releases.
	controllerServiceAccount string

	// a2aStore is the single compiled-policy store shared by the messages and
	// policy handlers. Its rebuild is driven by informer events below.
	a2aStore *a2a.BundleStore

	// cache is the controller-runtime informer cache backing the A2A mesh
	// paths (directory, policy, messages). It is nil for servers constructed
	// directly in tests, which fall back to the plain k8sClient.
	cache       cache.Cache
	cacheSynced atomic.Bool

	// restMapper is a REST mapper shared by every impersonated client, so API
	// resource discovery runs once for the server instead of once per request
	// (each request used to build a client from scratch with an empty mapper).
	restMapperOnce sync.Once
	restMapper     meta.RESTMapper
	restMapperErr  error
}

// New creates a new Server instance
func New(opts Options) (*Server, error) {
	// Create Kubernetes client
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to get kubeconfig: %w", err)
	}

	// Build an informer cache so the A2A mesh paths read Agents, AgentSessions,
	// Jobs, Teams and A2APolicies from a shared cache instead of issuing a
	// per-request List against the API server. Unlike a controller-runtime
	// manager we control the informers directly: they are registered before the
	// cache starts, so WaitForCacheSync actually waits for them and readiness
	// reflects a real sync.
	infCache, err := cache.New(cfg, cache.Options{Scheme: scheme, DefaultTransform: cache.TransformStripManagedFields()})
	if err != nil {
		return nil, fmt.Errorf("failed to create informer cache: %w", err)
	}

	k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	// Create clientset for authentication
	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create kubernetes clientset: %w", err)
	}

	s := &Server{
		opts:                     opts,
		k8sClient:                k8sClient,
		clientset:                clientset,
		restConfig:               cfg,
		startTime:                time.Now(),
		clusterDomain:            "cluster.local", // Default value
		accessGrantAny:           opts.AccessGrantAny,
		accessGrantRoles:         opts.AccessGrantRoles,
		controllerServiceAccount: opts.ControllerServiceAccount,
		cache:                    infCache,
		a2aStore:                 a2a.NewBundleStore(),
	}

	// Register the mesh informers before the cache starts, so WaitForCacheSync
	// waits for exactly the kinds the messaging paths read, and the shared store
	// rebuilds only when one of them changes in a way that matters.
	markDirty := func(any) { s.a2aStore.MarkDirty() }
	for _, obj := range []client.Object{
		&kubeadpv1alpha1.Agent{},
		&kubeadpv1alpha1.AgentSession{},
		&kubeadpv1alpha1.Job{},
		&kubeadpv1alpha1.Team{},
		&kubeadpv1alpha1.A2APolicy{},
	} {
		informer, err := infCache.GetInformer(context.Background(), obj)
		if err != nil {
			return nil, fmt.Errorf("failed to get the informer of %T: %w", obj, err)
		}
		if _, err := informer.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
			AddFunc: markDirty,
			UpdateFunc: func(before, after any) {
				if a2a.InputChanged(before, after) {
					s.a2aStore.MarkDirty()
				}
			},
			DeleteFunc: markDirty,
		}); err != nil {
			return nil, fmt.Errorf("failed to watch %T: %w", obj, err)
		}
	}

	// Try to get cluster-scoped KubeadpConfig to set clusterDomain
	config := &kubeadpv1alpha1.KubeadpConfig{}
	configKey := client.ObjectKey{Name: "cluster"}

	if err := k8sClient.Get(context.Background(), configKey, config); err != nil {
		if apierrors.IsNotFound(err) {
			logging.Log(log, logging.LevelWarn, "read the system configuration", err,
				logging.Object("KubeadpConfig", "", "cluster"), logging.Action("degraded"),
				logging.Hint("the server continues with the default cluster domain"))
		} else {
			logging.Log(log, logging.LevelError, "read the system configuration", err,
				logging.Object("KubeadpConfig", "", "cluster"), logging.Action("degraded"))
		}
	} else {
		if config.Spec.ClusterDomain != "" {
			s.clusterDomain = config.Spec.ClusterDomain
		}
	}
	return s, nil
}

// Run starts the HTTP server and blocks until the context is cancelled.
func (s *Server) Run(ctx context.Context) error {
	// cacheErr receives the informer cache's fatal error, if any; nil when the
	// server is constructed without a cache (as in tests).
	var cacheErr chan error
	// Start the informer cache that backs the A2A mesh paths and wait for it to
	// sync before serving requests. The cache is nil for directly-constructed
	// test servers. The process ends when the informer cache stops with an
	// error rather than serving a stale A2A view.
	if s.cache != nil {
		cacheErr = make(chan error, 1)
		go func() {
			if err := s.cache.Start(ctx); err != nil {
				cacheErr <- err
			}
		}()
		if !s.cache.WaitForCacheSync(ctx) {
			return fmt.Errorf("A2A informer cache did not sync before the server became ready")
		}
		s.cacheSynced.Store(true)
	}

	router := s.setupRoutes()

	s.httpServer = &http.Server{
		Addr:              s.opts.Address,
		Handler:           router,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      0, // Disabled for SSE support; regular requests use chi middleware timeout
		IdleTimeout:       120 * time.Second,
	}

	// Start server in a goroutine
	errChan := make(chan error, 1)
	go func() {
		if s.opts.TLSCertPath != "" && s.opts.TLSKeyPath != "" {
			tlsCfg, cw, err := newServerTLSConfig(s.opts.TLSCertPath, s.opts.TLSKeyPath)
			if err != nil {
				s.httpServer.Close()
				errChan <- err
				return
			}
			s.httpServer.TLSConfig = tlsCfg
			// Reload the certificate when the files change (a mounted Secret
			// update reaches the pod without a restart). GetCertificate serves
			// the latest cached certificate on every handshake.
			go func() {
				if err := cw.Start(ctx); err != nil {
					logging.Log(log, logging.LevelError, "serve the TLS certificate", err,
						logging.Object("Server", "", s.opts.Address), logging.Action("gave-up"),
						logging.Hint("the TLS certificate watcher stopped; restart the server pod"))
				}
			}()
			log.Info("Starting HTTPS server", "address", s.opts.Address, "cert", s.opts.TLSCertPath)
			if err := s.httpServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				errChan <- err
			}
			return
		}
		log.Info("Starting HTTP server", "address", s.opts.Address)
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errChan <- err
		}
	}()

	// Wait for shutdown signal or error, ending the process if the A2A
	// informer cache stops with an error.
	select {
	case err := <-errChan:
		return err
	case err := <-cacheErr:
		return fmt.Errorf("A2A informer cache stopped: %w", err)
	case <-ctx.Done():
		log.Info("Shutting down HTTP server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return s.httpServer.Shutdown(shutdownCtx)
	}
}

// newServerTLSConfig builds a server TLS configuration that serves the
// certificate at certPath/keyPath and reloads it when the files change, using
// controller-runtime's certwatcher. TLS below version 1.2 is refused.
func newServerTLSConfig(certPath, keyPath string) (*tls.Config, *certwatcher.CertWatcher, error) {
	cw, err := certwatcher.New(certPath, keyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("load TLS certificate: %w", err)
	}
	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: cw.GetCertificate,
	}
	return cfg, cw, nil
}

// isStreamingPath reports whether path is a long-lived streaming endpoint (SSE, export, or WebSocket terminal)
// that must not be terminated by the global request timeout middleware.
func isStreamingPath(p string) bool {
	return strings.HasSuffix(p, "/logs") ||
		strings.HasSuffix(p, "/log") ||
		strings.HasSuffix(p, "/job-log") ||
		strings.HasSuffix(p, "/events") ||
		strings.HasSuffix(p, "/export") ||
		strings.HasSuffix(p, "/terminal") ||
		strings.HasSuffix(p, "/directory") ||
		// Limited by the client of the agent.
		strings.HasSuffix(p, "/worker/auth/start") ||
		strings.HasPrefix(p, "/api/v1/system/logs/")
}

// timeoutUnlessStreaming applies chi's Timeout middleware to all routes except streaming endpoints.
func timeoutUnlessStreaming(d time.Duration) func(http.Handler) http.Handler {
	timeoutMW := chimiddleware.Timeout(d)
	return func(next http.Handler) http.Handler {
		withTimeout := timeoutMW(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isStreamingPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			withTimeout.ServeHTTP(w, r)
		})
	}
}

// setupRoutes configures the HTTP router
func (s *Server) setupRoutes() *chi.Mux {
	r := chi.NewRouter()

	// Middleware
	r.Use(chimiddleware.RequestID)
	r.Use(trustedRealIPMiddleware(parseTrustedProxyCIDRs(s.opts.TrustedProxyCIDRs)))
	r.Use(structuredLogger)
	r.Use(logging.Recoverer)
	r.Use(timeoutUnlessStreaming(60 * time.Second))

	// CORS middleware
	if len(s.opts.CORSAllowedOrigins) > 0 {
		r.Use(corsMiddleware(s.opts.CORSAllowedOrigins))
	}

	// Health endpoints (no auth required)
	r.Get("/health", s.healthHandler)
	r.Get("/ready", s.readyHandler)

	// Login flow of the OIDC provider (public: it is how a token is obtained)
	if s.opts.OIDC != nil {
		s.opts.OIDC.Mount(r)
	} else {
		oidc.MountDisabled(r)
	}

	// Prometheus metrics (promhttp): the operator exports the controller
	// metrics registry plus the A2A mesh metrics (internal/a2a/metrics.go).
	r.Handle("/metrics", promhttp.Handler())

	// Every other route (share links, A2A mesh, /api/v1 objects, and the
	// self-authenticating job-create path) comes from the single route table
	// and is mounted here.
	hs := s.buildHandlers()
	s.registerRoutes(r, hs)

	// Static UI files (served from root)
	r.Handle("/*", ui.Handler(s.opts.BaseURL))

	return r
}

// healthHandler returns structured health information
func (s *Server) healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeHealthJSON(w, http.StatusOK, servertypes.HealthResponse{
		Status:  "ok",
		Version: handlers.Version,
		Uptime:  time.Since(s.startTime).Truncate(time.Second).String(),
	})
}

// readyHandler returns structured readiness information
func (s *Server) readyHandler(w http.ResponseWriter, r *http.Request) {
	// Check if we can reach Kubernetes API
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var jobs kubeadpv1alpha1.JobList
	if err := s.k8sClient.List(ctx, &jobs, client.Limit(1)); err != nil {
		logging.Fail(logging.Base(), logging.LevelWarn, "ready:kubernetes-api", "read from the Kubernetes API for the readiness probe", err,
			logging.Object("Server", "", "kubeadp-server"), logging.Action("retry"), logging.Hint("the server takes no requests until the Kubernetes API answers"))
		writeHealthJSON(w, http.StatusServiceUnavailable, servertypes.HealthResponse{
			Status:  "not ready",
			Version: handlers.Version,
			Uptime:  time.Since(s.startTime).Truncate(time.Second).String(),
		})
		return
	}

	// The A2A mesh paths read through the informer cache; the server is not
	// ready to serve them until that cache has synced. This is a non-blocking
	// snapshot of sync state (set by Run after WaitForCacheSync returns), so
	// readiness reports whether the sync has completed without waiting for it.
	if s.cache != nil && !s.cacheSynced.Load() {
		writeHealthJSON(w, http.StatusServiceUnavailable, servertypes.HealthResponse{
			Status:  "not ready",
			Version: handlers.Version,
			Uptime:  time.Since(s.startTime).Truncate(time.Second).String(),
		})
		return
	}

	writeHealthJSON(w, http.StatusOK, servertypes.HealthResponse{
		Status:  "ok",
		Version: handlers.Version,
		Uptime:  time.Since(s.startTime).Truncate(time.Second).String(),
	})
}

// writeHealthJSON writes a health JSON response
func writeHealthJSON(w http.ResponseWriter, status int, data servertypes.HealthResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// shareRequestsPerMinute limits the requests of one client to the share routes.
const shareRequestsPerMinute = 60

// buildImpersonatedClients creates a controller-runtime client and clientset
// that impersonate the given identity, sharing the server's REST mapper so API
// resource discovery runs once instead of on every request.
func (s *Server) buildImpersonatedClients(userName, uid string, groups []string) (client.Client, kubernetes.Interface, error) {
	impersonatedConfig := rest.CopyConfig(s.restConfig)
	impersonatedConfig.Impersonate = rest.ImpersonationConfig{
		UserName: userName,
		UID:      uid,
		Groups:   groups,
	}

	s.restMapperOnce.Do(func() {
		httpClient, cerr := rest.HTTPClientFor(s.restConfig)
		if cerr != nil {
			s.restMapperErr = cerr
			return
		}
		s.restMapper, s.restMapperErr = apiutil.NewDynamicRESTMapper(s.restConfig, httpClient)
	})
	if s.restMapperErr != nil {
		return nil, nil, fmt.Errorf("create REST mapper: %w", s.restMapperErr)
	}

	impersonatedClient, err := client.New(impersonatedConfig, client.Options{Scheme: scheme, Mapper: s.restMapper})
	if err != nil {
		return nil, nil, fmt.Errorf("create impersonated client: %w", err)
	}

	impersonatedClientset, err := kubernetes.NewForConfig(impersonatedConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("create impersonated clientset: %w", err)
	}

	return impersonatedClient, impersonatedClientset, nil
}

// impersonationMiddleware creates an impersonated client based on user info
func (s *Server) impersonationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userInfo := authmiddleware.GetUserInfo(r.Context())

		// If no user info (auth disabled or anonymous allowed), use default clients
		if userInfo == nil {
			ctx := context.WithValue(r.Context(), handlers.ClientContextKey{}, s.k8sClient)
			ctx = context.WithValue(ctx, handlers.ClientsetContextKey{}, s.clientset)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		impersonatedClient, impersonatedClientset, err := s.buildImpersonatedClients(userInfo.Username, userInfo.UID, userInfo.Groups)
		if err != nil {
			logging.RequestFail(r, logging.LevelError, "build the client of the caller:"+userInfo.Username,
				"create the impersonated client", err, logging.Int("status", http.StatusInternalServerError), logging.Action("gave-up"))
			http.Error(w, "Failed to create client", http.StatusInternalServerError)
			return
		}

		ctx := context.WithValue(r.Context(), handlers.ClientContextKey{}, impersonatedClient)
		ctx = context.WithValue(ctx, handlers.ClientsetContextKey{}, impersonatedClientset)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// runAwareJobCreate serves POST /api/v1/namespaces/{namespace}/jobs/ for both
// callers: a run (a session or a job) presenting its own kubeadp-mesh token, and
// a regular user. For a run it authenticates the mesh token and hands the
// resolved principal to the handler, which checks the A2A jobs:start policy and
// the run's own create-jobs right and records the starter in the origin labels;
// the Job is created by impersonating the run's ServiceAccount so Kubernetes
// RBAC and admission policies (access-policy, quota-override) see the run. For
// a user it keeps the regular authentication, impersonation and RBAC chain.

// structuredLogger is a middleware that logs HTTP requests using controller-runtime's structured logger.
func structuredLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestId := chimiddleware.GetReqID(r.Context())
		// The request id travels back to the caller in the response header
		// and forward to the worker in the request context, so a line of
		// the server, the caller and the daemon can be joined by it.
		w.Header().Set("X-Request-Id", requestId)
		ctx := logging.WithRequestID(r.Context(), requestId)
		// The state of the failure line is registered on the response writer
		// itself and released when the request ends: handlers receive the
		// writer unchanged, so http.Flusher and http.Hijacker keep working
		// for event streams and terminal WebSockets.
		ww := chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor)
		state := logging.WrapRequestResponse(ww, r)
		defer logging.ReleaseRequestResponse(ww)
		defer func() {
			route := logging.Route(r)
			status := ww.Status()
			// A probe is asked every few seconds: one line when it begins to
			// fail and one when it passes again. The handler logs the cause.
			if route == "/health" || route == "/ready" {
				logging.State(logging.Base(), "probe:"+route, status >= 500,
					"the probe fails", "the probe passes again", "the probe passes",
					logging.Str("route", route), logging.Int("status", status))
				return
			}
			// The route pattern names the path parameters but never their
			// values, so it is safe for a share link's token route; the
			// parameter values other than the token name the object. The
			// raw query string is never logged.
			access := []any{
				"method", r.Method,
				"route", route,
				"status", status,
				"bytes", ww.BytesWritten(),
				"duration", time.Since(start).String(),
				"requestId", requestId,
			}
			if params := logging.RouteParams(r, "token"); len(params) > 0 {
				access = append(access, "params", params)
				if name := params["name"]; name != "" {
					access = append(access, "object", name)
				}
			}
			// The user is known only further in, so it is kept in the request
			// state. A public route (login, share link) has none.
			if user := state.User(); user != "" {
				access = append(access, "user", user)
			}
			// A failing read is reported at info so it is visible at
			// the default level with the failure's recorded cause; only a
			// successful read runs at debug, while a write that changes state
			// is always reported at info with who made it and the object it
			// touched.
			isRead := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
			msg := "http write"
			if isRead {
				msg = "http request"
			}
			cancelled := errors.Is(r.Context().Err(), context.Canceled)
			if (status >= 500 && !cancelled) || !isRead {
				logging.Base().Info(msg, access...)
			} else {
				logging.Base().V(1).Info(msg, access...)
			}
			// A caller that went away (the browser cancelled) is debug, never a
			// server error: its request may still have answered 5xx, but no
			// without-cause error line is written for it.
			if cancelled {
				return
			}
			// Every 5xx answer must have had its cause logged at the
			// handling point; when it did not, the failure is recorded
			// here rather than being lost.
			if status >= 500 && !state.HasFailureLogged() {
				logging.RequestLog(r, logging.LevelError,
					"request answered with a server error without a recorded cause",
					nil, logging.Int("status", status), logging.Action("gave-up"))
			}
		}()
		next.ServeHTTP(ww, r.WithContext(ctx))
	})
}

// logSafePath is kept as the server's name for the shared SafePath helper:
// a share link's credential is the token in its URL path (/s/{token}/...),
// so that first segment is redacted; the raw query string is never logged.
func logSafePath(path string) string {
	return logging.SafePath(path)
}

// corsMiddleware returns a middleware that handles CORS headers for the given allowed origins.
func corsMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	originSet := make(map[string]bool, len(allowedOrigins))
	allowAll := false
	for _, o := range allowedOrigins {
		if o == "*" {
			allowAll = true
		}
		originSet[o] = true
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Origin")
			origin := r.Header.Get("Origin")
			if origin != "" && (allowAll || originSet[origin]) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Requested-With")
				w.Header().Set("Access-Control-Max-Age", "300")
			}

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// GetClientFromContext retrieves the Kubernetes client from the request context
func GetClientFromContext(ctx context.Context) client.Client {
	if c, ok := ctx.Value(handlers.ClientContextKey{}).(client.Client); ok {
		return c
	}
	return nil
}
