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
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/httprate"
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

	// Share link routes (no auth required — token-based access)
	// The token is a 256-bit secret. Every request lists the share Secrets without
	// a cache, so that a revoked link stops working at once; the limits keep a
	// token scan from loading the API server.
	shareHandler := handlers.NewShareHandler(s.k8sClient, s.clientset, s.restConfig)
	r.Route("/s/{token}", func(r chi.Router) {
		r.Use(chimiddleware.Throttle(20)) // max 20 concurrent share requests
		r.Use(httprate.LimitByIP(shareRequestsPerMinute, time.Minute))
		r.Get("/", ui.ShareHandler(s.opts.BaseURL))
		r.Get("/info", shareHandler.ServeShareInfo)
		r.Get("/terminal", shareHandler.ServeShareTerminal)
	})

	// A2A mesh control plane: operator directory (index + watch).
	//
	// Mounted OUTSIDE the /api/v1 user-auth chain on purpose: daemons present a
	// kubeadp-mesh ServiceAccount token that the regular TokenReview (default
	// audience kubernetes.default.svc) rejects, and their ServiceAccounts have
	// no agents-list RBAC. The handler authenticates mesh tokens itself (mesh
	// TokenReview + ServiceAccount -> Agent mapping) and falls back to the
	// regular user/CLI path (RBAC on agents list) for everyone else.
	authConfig := authmiddleware.AuthConfig{
		Enabled:        s.opts.AuthEnabled,
		AllowAnonymous: s.opts.AuthAllowAnonymous,
	}
	if s.opts.OIDC != nil {
		authConfig.OIDC = s.opts.OIDC
	}

	// The A2A mesh paths read Agents, AgentSessions, Jobs, Teams and A2APolicies
	// from the shared informer cache (s.cache) so a request never issues a
	// per-request Kubernetes List against the API server. When the server was
	// constructed directly in a test (no cache), the handlers fall back to
	// s.k8sClient.
	var a2aListReader client.Reader = s.k8sClient
	if s.cache != nil {
		a2aListReader = s.cache
	}

	a2aDirectoryHandler := handlers.NewA2ADirectoryHandler(s.k8sClient, s.clientset, s.clusterDomain, authConfig)
	a2aDirectoryHandler = a2aDirectoryHandler.WithListReader(a2aListReader)
	r.Get("/api/v1/a2a/v1/directory", a2aDirectoryHandler.GetDirectory)

	// A2A mesh control plane: the audit sink. Same mounting rationale as
	// the directory: daemons POST batches with a kubeadp-mesh ServiceAccount
	// token (sender derived from the token), users GET the ring with RBAC on
	// the agents "a2a/audit" subresource (the RouteAuthzTable entry documents
	// the user contract; the handler enforces it itself).
	a2aAuditHandler := handlers.NewA2AAuditHandler(s.k8sClient, s.clientset, authConfig)
	r.Post("/api/v1/a2a/v1/audit", a2aAuditHandler.PostAudit)
	r.Get("/api/v1/a2a/v1/audit", a2aAuditHandler.GetAudit)

	// One shared compiled-policy store drives the messages and policy paths, so
	// both see the same snapshot and rebuild only when mesh state changes. It is
	// the server's own store, marked dirty by the mesh informers.
	a2aStore := s.a2aStore

	// Prometheus metrics (promhttp). The operator process exports the
	// controller metrics registry plus the A2A mesh metrics
	// (internal/a2a/metrics.go).
	r.Handle("/metrics", promhttp.Handler())

	// A2A mesh control plane: the messages path (sessions/jobs -> the
	// server -> the receiving agent). Same self-authenticating mounting as the
	// directory: daemons present their own kubeadp-mesh token and have no
	// agents-list RBAC, so the handler authenticates them itself and evaluates
	// the A2A policy server-side.
	a2aMessagesHandler := handlers.NewA2AMessagesHandler(a2aListReader, s.k8sClient, s.clusterDomain, a2aStore, a2aAuditHandler)
	r.Post("/api/v1/a2a/v1/messages", a2aMessagesHandler.PostMessage)

	// A2A mesh control plane: job worktree reads. Same self-authenticating
	// mounting as the messages route.
	a2aReadHandler := handlers.NewA2AReadHandler(a2aListReader, s.k8sClient, s.clusterDomain, a2aStore, a2aAuditHandler)
	r.Post("/api/v1/a2a/v1/read", a2aReadHandler.PostRead)

	// A2A mesh control plane: policy bundle. Same self-authenticating
	// mounting as the directory. DEPRECATED: kept for agents of the 2026.12.1
	// release for one release; it serves the same compiled bundle the server
	// evaluates itself.
	a2aPolicyHandler := handlers.NewA2APolicyHandler(a2aListReader, s.k8sClient, s.clientset, authConfig, a2aStore)
	r.Get("/api/v1/a2a/v1/policy", a2aPolicyHandler.GetPolicy)

	// Single concurrency limiter shared by the /api/v1 group and the
	// self-authenticating job-create route so both count into the same limit.
	var apiThrottle func(http.Handler) http.Handler
	if s.opts.APIRateLimit > 0 {
		apiThrottle = chimiddleware.Throttle(s.opts.APIRateLimit)
	}
	withAPIThrottle := func(h http.HandlerFunc) http.Handler {
		if apiThrottle != nil {
			return apiThrottle(h)
		}
		return h
	}

	// Job creation is self-authenticating like the A2A routes: a run (a session
	// or a job) starts a job through the operator by presenting its own
	// kubeadp-mesh ServiceAccount token, which the regular /api/v1 user-auth
	// chain rejects. The handler both authorizes the caller (the A2A jobs:start
	// policy and, for a run, the run's own create-jobs right; for a user, the
	// regular RBAC chain) and records the starter in the origin labels. Mounted
	// at the top level, this route wins over the /api/v1 subrouter the same way
	// the other self-authenticating A2A routes do, while sharing apiThrottle.
	jobHandler := handlers.NewJobHandlerWithClusterDomain(s.k8sClient, s.clusterDomain)
	jobHandler.WithMesh(s.clientset, a2aStore, a2aListReader)
	// Registered with and without a trailing slash: the historical route served
	// both forms (the jobs were POSTed to /jobs by the CLI and the console).
	createHandler := withAPIThrottle(s.runAwareJobCreate(jobHandler, authConfig))
	r.Method(http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/", createHandler)
	r.Method(http.MethodPost, "/api/v1/namespaces/{namespace}/jobs", createHandler)

	// API routes
	r.Route("/api/v1", func(r chi.Router) {
		// Add rate limiting if configured
		if apiThrottle != nil {
			r.Use(apiThrottle)
		}

		// Add authentication middleware for API routes
		authConfig := authmiddleware.AuthConfig{
			Enabled:        s.opts.AuthEnabled,
			AllowAnonymous: s.opts.AuthAllowAnonymous,
		}
		if s.opts.OIDC != nil {
			authConfig.OIDC = s.opts.OIDC
		}
		r.Use(authmiddleware.Auth(s.clientset, authConfig))

		// Create handlers with impersonation support
		agentHandler := handlers.NewAgentHandlerWithClientset(s.k8sClient, s.clientset)
		infoHandler := handlers.NewInfoHandler(s.k8sClient, AuthMode(s.opts))

		// Register impersonation middleware that creates per-request clients
		r.Use(s.impersonationMiddleware)

		// Info endpoints. /info is authenticated-only metadata (the auth
		// middleware 401s unauthenticated callers; no SAR gate so a namespaced
		// user does not need cluster-scoped RBAC).
		r.Get("/info", infoHandler.GetInfo)
		r.With(s.authzMiddleware).Get("/namespaces", infoHandler.ListNamespaces)

		// Job endpoints (all-namespaces)
		r.With(s.authzMiddleware).Get("/jobs", jobHandler.ListAll)

		// Job endpoints (namespace-scoped)
		jobSessionHandler := handlers.NewJobSessionHandler(s.k8sClient, s.clusterDomain)
		jobActionHandler := handlers.NewJobActionHandler(s.k8sClient, s.clientset, s.clusterDomain)
		r.Route("/namespaces/{namespace}/jobs", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", jobHandler.List)
			// No user-auth POST here: job creation is served by the
			// self-authenticating top-level route above (runAwareJobCreate),
			// which authorizes both runs and user callers.
			// Server-side object-name preview for a display name (the naming
			// rule lives on the server; clients never duplicate it).
			r.With(s.authzMiddleware).Post("/name-preview", handlers.HandleNamePreview)
			r.With(s.authzMiddleware).Get("/{name}", jobHandler.Get)
			// Display-name-only patch: the object name is immutable, the display
			// name is the only editable field after creation.
			r.With(s.authzMiddleware).Patch("/{name}", jobHandler.PatchDisplayName)
			r.With(s.authzMiddleware).Put("/{name}/access", jobHandler.UpdateAccess)
			r.With(s.authzMiddleware).Delete("/{name}", jobHandler.Delete)
			r.With(s.authzMiddleware).Post("/{name}/stop", jobHandler.Stop)
			r.With(s.authzMiddleware).Get("/{name}/logs", jobHandler.GetLogs)

			// Session proxy — forwards to Agent's OpenCode server
			r.With(s.authzMiddleware).Get("/{name}/session", jobSessionHandler.GetSession)
			r.With(s.authzMiddleware).Get("/{name}/session/messages", jobSessionHandler.GetSessionMessages)

			// Imperative job actions
			r.With(s.authzMiddleware).Post("/{name}/retry", jobActionHandler.Retry)
			r.With(s.authzMiddleware).Post("/{name}/kill", jobActionHandler.Kill)
			r.With(s.authzMiddleware).Post("/{name}/commit", jobActionHandler.Commit)
			r.With(s.authzMiddleware).Post("/{name}/discard", jobActionHandler.Discard)
			r.With(s.authzMiddleware).Post("/{name}/clean", jobActionHandler.Clean)
			r.With(s.authzMiddleware).Post("/{name}/review", jobActionHandler.Review)
			r.With(s.authzMiddleware).Post("/{name}/message", jobActionHandler.Message)
			r.With(s.authzMiddleware).Post("/{name}/interrupt", jobActionHandler.Interrupt)
			r.With(s.authzMiddleware).Post("/{name}/pause", jobActionHandler.Pause)
			r.With(s.authzMiddleware).Post("/{name}/compact", jobActionHandler.Compact)
			r.With(s.authzMiddleware).Post("/{name}/fork", jobActionHandler.Fork)
			r.With(s.authzMiddleware).Post("/{name}/revert", jobActionHandler.Revert)
			r.With(s.authzMiddleware).Post("/{name}/resume", jobActionHandler.Resume)
			r.With(s.authzMiddleware).Post("/{name}/unrevert", jobActionHandler.Unrevert)
			r.With(s.authzMiddleware).Post("/{name}/quota-override", jobActionHandler.QuotaOverride)
			r.With(s.authzMiddleware).Get("/{name}/quota-override/right", jobActionHandler.QuotaOverrideRight)

			// Job streams and inspections
			r.With(s.authzMiddleware).Get("/{name}/export", jobActionHandler.Export)
			r.With(s.authzMiddleware).Get("/{name}/diff", jobActionHandler.Diff)
			r.With(s.authzMiddleware).Get("/{name}/files", jobActionHandler.Files)
			r.With(s.authzMiddleware).Get("/{name}/cat", jobActionHandler.Cat)
			r.With(s.authzMiddleware).Get("/{name}/job-log", jobActionHandler.Log)
			r.With(s.authzMiddleware).Get("/{name}/report", jobActionHandler.Report)
			r.With(s.authzMiddleware).Get("/{name}/events", jobActionHandler.Events)
			r.With(s.authzMiddleware).Get("/{name}/todo", jobActionHandler.Todo)
			r.With(s.authzMiddleware).Get("/{name}/permissions", jobActionHandler.Permissions)
		})

		// CronJob endpoints
		cronJobHandler := handlers.NewCronJobHandler(s.k8sClient)
		r.With(s.authzMiddleware).Get("/cronjobs", cronJobHandler.ListAll)
		r.Route("/namespaces/{namespace}/cronjobs", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", cronJobHandler.List)
			r.With(s.authzMiddleware).Post("/", cronJobHandler.Create)
			r.With(s.authzMiddleware).Get("/{name}", cronJobHandler.Get)
			r.With(s.authzMiddleware).Put("/{name}", cronJobHandler.Update)
			r.With(s.authzMiddleware).Patch("/{name}", cronJobHandler.Patch)
			r.With(s.authzMiddleware).Delete("/{name}", cronJobHandler.Delete)
			r.With(s.authzMiddleware).Post("/{name}/suspend", cronJobHandler.Suspend)
			r.With(s.authzMiddleware).Post("/{name}/resume", cronJobHandler.Resume)
			r.With(s.authzMiddleware).Post("/{name}/trigger", cronJobHandler.Trigger)
			r.With(s.authzMiddleware).Get("/{name}/history", cronJobHandler.History)
		})

		// AgentTemplate endpoints
		agentTemplateHandler := handlers.NewAgentTemplateHandler(s.k8sClient)
		r.With(s.authzMiddleware).Get("/agenttemplates", agentTemplateHandler.ListAll)
		r.Route("/namespaces/{namespace}/agenttemplates", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", agentTemplateHandler.List)
			r.With(s.authzMiddleware).Post("/", agentTemplateHandler.Create)
			r.With(s.authzMiddleware).Get("/{name}", agentTemplateHandler.Get)
			r.With(s.authzMiddleware).Put("/{name}", agentTemplateHandler.Update)
			r.With(s.authzMiddleware).Patch("/{name}", agentTemplateHandler.Patch)
			r.With(s.authzMiddleware).Delete("/{name}", agentTemplateHandler.Delete)
		})

		// AgentSession endpoints
		agentSessionHandler := handlers.NewAgentSessionHandler(s.k8sClient, s.clientset, s.clusterDomain)
		r.With(s.authzMiddleware).Get("/agentsessions", agentSessionHandler.ListAll)
		r.Route("/namespaces/{namespace}/agentsessions", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", agentSessionHandler.List)
			r.With(s.authzMiddleware).Post("/", agentSessionHandler.Create)
			// Server-side object-name preview for a display name (the naming
			// rule lives on the server; clients never duplicate it).
			r.With(s.authzMiddleware).Post("/name-preview", handlers.HandleNamePreview)
			r.With(s.authzMiddleware).Get("/{name}", agentSessionHandler.Get)
			r.With(s.authzMiddleware).Patch("/{name}", agentSessionHandler.Patch)
			r.With(s.authzMiddleware).Put("/{name}/access", agentSessionHandler.UpdateAccess)
			r.With(s.authzMiddleware).Delete("/{name}", agentSessionHandler.Delete)
			r.With(s.authzMiddleware).Post("/{name}/start", agentSessionHandler.Start)
			r.With(s.authzMiddleware).Post("/{name}/stop", agentSessionHandler.Stop)
			r.With(s.authzMiddleware).Post("/{name}/restart", agentSessionHandler.Restart)
			r.With(s.authzMiddleware).Get("/{name}/log", agentSessionHandler.Log)
			r.With(s.authzMiddleware).Get("/{name}/files", agentSessionHandler.Files)
			r.With(s.authzMiddleware).Get("/{name}/cat", agentSessionHandler.Cat)
			r.With(s.authzMiddleware).Post("/{name}/message", agentSessionHandler.Message)
			r.With(s.authzMiddleware).Get("/{name}/terminal", agentSessionHandler.ServeSessionTerminal)
			r.With(s.authzMiddleware).Get("/{name}/share", agentSessionHandler.GetShare)
			r.With(s.authzMiddleware).Post("/{name}/share", agentSessionHandler.UpdateShare)
			r.With(s.authzMiddleware).Delete("/{name}/share", agentSessionHandler.DeleteShare)
		})

		// Team endpoints
		teamHandler := handlers.NewTeamHandler(s.k8sClient)
		featuresHandler := handlers.NewFeaturesHandler(s.k8sClient)
		referencesHandler := handlers.NewReferencesHandler(s.k8sClient)
		storageClassesHandler := handlers.NewStorageClassesHandler(s.clientset)
		r.Get("/features", featuresHandler.Get)
		r.With(s.authzMiddleware).Get("/schemas/{kind}", featuresHandler.Schema)
		r.With(s.authzMiddleware).Get("/namespaces/{namespace}/references/{kind}", referencesHandler.List)
		r.With(s.authzMiddleware).Get("/namespaces/{namespace}/references/{kind}/{name}/keys", referencesHandler.Keys)
		// Authorization (create or update on agents in the namespace) is
		// enforced inside the handler before reading with the server client.
		r.Get("/namespaces/{namespace}/storageclasses", storageClassesHandler.List)

		r.Route("/namespaces/{namespace}/teams", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", teamHandler.List)
			r.With(s.authzMiddleware).Post("/", teamHandler.Create)
			r.With(s.authzMiddleware).Get("/{group}", teamHandler.Get)
			r.With(s.authzMiddleware).Put("/{group}", teamHandler.Update)
			r.With(s.authzMiddleware).Delete("/{group}", teamHandler.Delete)
			r.With(s.authzMiddleware).Post("/{group}/members/{agent}/move", teamHandler.MoveMember)
		})

		a2aPoliciesHandler := handlers.NewA2APoliciesHandler(s.k8sClient, s.opts.AuthEnabled)
		r.Route("/namespaces/{namespace}/a2apolicies", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", a2aPoliciesHandler.List)
			r.With(s.authzMiddleware).Post("/", a2aPoliciesHandler.Create)
			r.With(s.authzMiddleware).Get("/{name}", a2aPoliciesHandler.Get)
			r.With(s.authzMiddleware).Put("/{name}", a2aPoliciesHandler.Update)
			r.With(s.authzMiddleware).Delete("/{name}", a2aPoliciesHandler.Delete)
		})

		a2aCanMessageHandler := handlers.NewA2ACanMessageHandler(a2aListReader, a2aStore)
		r.Route("/namespaces/{namespace}/a2a", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/can-message", a2aCanMessageHandler.Get)
		})

		// Config endpoint (cluster-scoped singleton)
		configHandler := handlers.NewConfigHandler(s.k8sClient)
		r.With(s.authzMiddleware).Get("/config", configHandler.Get)
		r.With(s.authzMiddleware).Put("/config", configHandler.Update)
		r.With(s.authzMiddleware).Patch("/config", configHandler.Patch)

		// System control-plane logs (this release's controller/server/tracker in
		// the server namespace; administrators only)
		systemLogsHandler := handlers.NewSystemLogsHandler(s.k8sClient, s.clientset, os.Getenv("POD_NAMESPACE"), os.Getenv("POD_NAME"))
		r.With(s.authzMiddleware).Get("/system/logs", systemLogsHandler.ListSources)
		r.With(s.authzMiddleware).Get("/system/logs/{pod}", systemLogsHandler.GetPodLogs)

		// Agent endpoints
		r.With(s.authzMiddleware).Get("/agents", agentHandler.ListAll)
		r.Route("/namespaces/{namespace}/agents", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", agentHandler.List)
			r.With(s.authzMiddleware).Post("/", agentHandler.Create)
			r.With(s.authzMiddleware).Get("/{name}", agentHandler.Get)
			r.With(s.authzMiddleware).Put("/{name}", agentHandler.Update)
			r.With(s.authzMiddleware).Patch("/{name}", agentHandler.Patch)
			r.With(s.authzMiddleware).Delete("/{name}", agentHandler.Delete)
			r.With(s.authzMiddleware).Post("/{name}/suspend", agentHandler.Suspend)
			r.With(s.authzMiddleware).Post("/{name}/resume", agentHandler.Resume)
			r.With(s.authzMiddleware).Post("/{name}/update-now", agentHandler.UpdateNow)

			// Agent terminal - WebSocket terminal to agent server pods
			agentTerminalHandler := handlers.NewAgentTerminalHandler(s.k8sClient, s.clientset, s.restConfig)
			r.With(s.authzMiddleware).Get("/{name}/terminal", agentTerminalHandler.ServeTerminal)
			r.With(s.authzMiddleware).Get("/{name}/pods", agentHandler.ListPods)
			r.With(s.authzMiddleware).Get("/{name}/pods/{pod}/logs", agentHandler.GetPodLogs)

			// Agent provider quota v2 endpoints
			agentWorkerHandler := handlers.NewAgentWorkerHandler(s.k8sClient, s.clusterDomain)
			r.With(s.authzMiddleware).Get("/{name}/quota", agentWorkerHandler.QuotaV2)
			r.With(s.authzMiddleware).Post("/{name}/quota/refresh", agentWorkerHandler.QuotaRefresh)

			// Agent Worker endpoints
			r.Route("/{name}/worker", func(wr chi.Router) {
				wr.With(s.authzMiddleware).Get("/info", agentWorkerHandler.Info)
				wr.With(s.authzMiddleware).Get("/capabilities", agentWorkerHandler.Capabilities)
				wr.With(s.authzMiddleware).Get("/models", agentWorkerHandler.Models)
				wr.With(s.authzMiddleware).Get("/quota", agentWorkerHandler.Quota)
				wr.With(s.authzMiddleware).Get("/projects", agentWorkerHandler.Projects)
				wr.With(s.authzMiddleware).Get("/jobs", agentWorkerHandler.Jobs)
				wr.With(s.authzMiddleware).Post("/jobs", agentWorkerHandler.StartWorkerJob)
				wr.With(s.authzMiddleware).Get("/auth/status", agentWorkerHandler.AuthStatus)
				wr.With(s.authzMiddleware).Get("/auth/methods", agentWorkerHandler.AuthMethods)

				wr.With(s.authzMiddleware).Post("/auth/start", agentWorkerHandler.AuthStart)
				wr.With(s.authzMiddleware).Post("/auth/code", agentWorkerHandler.AuthCode)
				wr.With(s.authzMiddleware).Post("/auth/cancel", agentWorkerHandler.AuthCancel)
				wr.With(s.authzMiddleware).Put("/auth/credentials", agentWorkerHandler.AuthSetCredentials)
				wr.With(s.authzMiddleware).Delete("/auth/credentials/{provider}", agentWorkerHandler.AuthDeleteCredentials)
				wr.With(s.authzMiddleware).Post("/gc", agentWorkerHandler.GC)
				wr.With(s.authzMiddleware).Post("/init", agentWorkerHandler.Init)
				wr.With(s.authzMiddleware).Post("/jobs/repair", agentWorkerHandler.RepairJobs)
			})
		})

		// Projects
		projectHandler := handlers.NewProjectHandler(s.k8sClient, s.clusterDomain)
		r.Route("/namespaces/{namespace}/projects", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", projectHandler.List)
			r.With(s.authzMiddleware).Post("/", projectHandler.Create)
			r.With(s.authzMiddleware).Get("/{name}", projectHandler.Get)
			r.With(s.authzMiddleware).Get("/{name}/contexts/{context}", projectHandler.GetContext)
			r.With(s.authzMiddleware).Put("/{name}", projectHandler.Update)
			r.With(s.authzMiddleware).Patch("/{name}", projectHandler.Patch)
			r.With(s.authzMiddleware).Delete("/{name}", projectHandler.Delete)
			r.With(s.authzMiddleware).Get("/{name}/repos/{repo}/branches", projectHandler.Branches)
		})

		// Access roles and cluster discovery for authoring access rules.
		accessHandler := handlers.NewAccessHandler(s.k8sClient, s.clientset, s.accessGrantAny, s.accessGrantRoles)
		r.Route("/namespaces/{namespace}/access", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/roles", accessHandler.GetRoles)
			r.With(s.authzMiddleware).Get("/discovery", accessHandler.GetDiscovery)
		})

		// Roles and ClusterRoles (rbac.authorization.k8s.io). Reads list and
		// fetch only objects labelled kubeadp.io/role=true using the server's
		// account (authorized via kubeadp.io SubjectAccessReviews). Writes run
		// as the caller through the impersonated client. The 'available'
		// subresource toggles the operator's grant object for the role.
		controllerSAName := s.controllerServiceAccount
		rolesHandler := handlers.NewRolesHandler(s.k8sClient, s.clientset, controllerSAName, os.Getenv("POD_NAMESPACE"))
		// Mounted without authzMiddleware so namespace-limited callers can list
		// their own namespaces; ListAllRoles runs per-namespace and cluster
		// SubjectAccessReviews itself.
		r.Get("/roles", rolesHandler.ListAllRoles)
		r.Route("/namespaces/{namespace}/roles", func(r chi.Router) {
			r.With(s.authzMiddleware).Get("/", rolesHandler.ListRoles)
			r.With(s.authzMiddleware).Post("/", rolesHandler.CreateRole)
			r.With(s.authzMiddleware).Get("/{name}", rolesHandler.GetRole)
			r.With(s.authzMiddleware).Put("/{name}", rolesHandler.UpdateRole)
			r.With(s.authzMiddleware).Delete("/{name}", rolesHandler.DeleteRole)
			r.With(s.authzMiddleware).Post("/{name}/available", rolesHandler.SetRoleAvailable)
		})
		r.With(s.authzMiddleware).Get("/clusterroles", rolesHandler.ListClusterRoles)
		r.With(s.authzMiddleware).Post("/clusterroles", rolesHandler.CreateClusterRole)
		r.With(s.authzMiddleware).Get("/clusterroles/{name}", rolesHandler.GetClusterRole)
		r.With(s.authzMiddleware).Put("/clusterroles/{name}", rolesHandler.UpdateClusterRole)
		r.With(s.authzMiddleware).Delete("/clusterroles/{name}", rolesHandler.DeleteClusterRole)
		r.With(s.authzMiddleware).Post("/clusterroles/{name}/available", rolesHandler.SetClusterRoleAvailable)

	})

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
func (s *Server) runAwareJobCreate(jobHandler *handlers.JobHandler, authConfig authmiddleware.AuthConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := handlers.ExtractBearerToken(r.Header.Get("Authorization"))
		if token != "" {
			run, status, err := jobHandler.ResolveMeshRun(r.Context(), token)
			if err != nil {
				logging.RequestFail(r, logging.LevelError, "authenticate the token of a run",
					"authenticate the token of a run", err, logging.Int("status", http.StatusInternalServerError), logging.Action("gave-up"))
				http.Error(w, "Failed to authenticate mesh token", http.StatusInternalServerError)
				return
			}
			if status == http.StatusForbidden {
				http.Error(w, "Forbidden: this token cannot start jobs", http.StatusForbidden)
				return
			}
			if run != nil {
				if ns := chi.URLParam(r, "namespace"); ns != run.Namespace {
					http.Error(w, "Forbidden: a run can only start jobs in its own namespace", http.StatusForbidden)
					return
				}
				groups := []string{
					"system:serviceaccounts",
					"system:serviceaccounts:" + run.Namespace,
					"system:authenticated",
				}
				impersonatedClient, impersonatedClientset, err := s.buildImpersonatedClients(run.Subject(), "", groups)
				if err != nil {
					logging.RequestFail(r, logging.LevelError, "build the client of the run:"+run.Subject(),
						"create the impersonated client", err, logging.Int("status", http.StatusInternalServerError), logging.Action("gave-up"), logging.Str("user", run.Subject()))
					http.Error(w, "Failed to create client", http.StatusInternalServerError)
					return
				}
				ctx := r.Context()
				ctx = context.WithValue(ctx, handlers.ClientContextKey{}, impersonatedClient)
				ctx = context.WithValue(ctx, handlers.ClientsetContextKey{}, impersonatedClientset)
				ctx = handlers.WithMeshRun(ctx, run)
				jobHandler.Create(w, r.WithContext(ctx))
				return
			}
		}
		user := authmiddleware.Auth(s.clientset, authConfig)(s.impersonationMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !RequireSubjectAccess(w, r, s.clientset, chi.URLParam(r, "namespace"), "jobs", "create", "") {
				return
			}
			jobHandler.Create(w, r)
		})))
		user.ServeHTTP(w, r)
	}
}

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
