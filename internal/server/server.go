// Copyright Contributors to the kubeadp project

// Package server implements the kubeadp UI server.
package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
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

		// Info endpoints. /info and /features are authenticated-only metadata
		// (the auth middleware 401s unauthenticated callers; no SAR gate so a
		// namespaced user does not need cluster-scoped RBAC). StorageClasses
		// enforces create-or-update on agents inside the handler.
		featuresHandler := handlers.NewFeaturesHandler(s.k8sClient)
		storageClassesHandler := handlers.NewStorageClassesHandler(s.clientset)
		r.Get("/info", infoHandler.GetInfo)
		r.Get("/features", featuresHandler.Get)
		r.Get("/namespaces/{namespace}/storageclasses", storageClassesHandler.List)

		jobSessionHandler := handlers.NewJobSessionHandler(s.k8sClient, s.clusterDomain)
		jobActionHandler := handlers.NewJobActionHandler(s.k8sClient, s.clientset, s.clusterDomain)
		cronJobHandler := handlers.NewCronJobHandler(s.k8sClient)
		agentTemplateHandler := handlers.NewAgentTemplateHandler(s.k8sClient)
		agentSessionHandler := handlers.NewAgentSessionHandler(s.k8sClient, s.clientset, s.clusterDomain)
		teamHandler := handlers.NewTeamHandler(s.k8sClient)
		referencesHandler := handlers.NewReferencesHandler(s.k8sClient)
		a2aPoliciesHandler := handlers.NewA2APoliciesHandler(s.k8sClient, s.opts.AuthEnabled)
		a2aCanMessageHandler := handlers.NewA2ACanMessageHandler(a2aListReader, a2aStore)
		configHandler := handlers.NewConfigHandler(s.k8sClient)
		systemLogsHandler := handlers.NewSystemLogsHandler(s.k8sClient, s.clientset, os.Getenv("POD_NAMESPACE"), os.Getenv("POD_NAME"))
		agentTerminalHandler := handlers.NewAgentTerminalHandler(s.k8sClient, s.clientset, s.restConfig)
		agentWorkerHandler := handlers.NewAgentWorkerHandler(s.k8sClient, s.clusterDomain)
		projectHandler := handlers.NewProjectHandler(s.k8sClient, s.clusterDomain)
		accessHandler := handlers.NewAccessHandler(s.k8sClient, s.clientset, s.accessGrantAny, s.accessGrantRoles)
		rolesHandler := handlers.NewRolesHandler(s.k8sClient, s.clientset, s.controllerServiceAccount, os.Getenv("POD_NAMESPACE"))

		routeHandlers := map[string]http.HandlerFunc{
			"GET /api/v1/namespaces": infoHandler.ListNamespaces,

			// Jobs
			"GET /api/v1/jobs":                                                jobHandler.ListAll,
			"GET /api/v1/namespaces/{namespace}/jobs/":                        jobHandler.List,
			"POST /api/v1/namespaces/{namespace}/jobs/name-preview":           handlers.HandleNamePreview,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}":                  jobHandler.Get,
			"PATCH /api/v1/namespaces/{namespace}/jobs/{name}":                jobHandler.PatchDisplayName,
			"PUT /api/v1/namespaces/{namespace}/jobs/{name}/access":           jobHandler.UpdateAccess,
			"DELETE /api/v1/namespaces/{namespace}/jobs/{name}":               jobHandler.Delete,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/stop":            jobHandler.Stop,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/logs":             jobHandler.GetLogs,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/session":          jobSessionHandler.GetSession,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages": jobSessionHandler.GetSessionMessages,

			// Job actions & inspections
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/retry":               jobActionHandler.Retry,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/kill":                jobActionHandler.Kill,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/commit":              jobActionHandler.Commit,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/discard":             jobActionHandler.Discard,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/clean":               jobActionHandler.Clean,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/review":              jobActionHandler.Review,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/message":             jobActionHandler.Message,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/interrupt":           jobActionHandler.Interrupt,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/pause":               jobActionHandler.Pause,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/resume":              jobActionHandler.Resume,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/unrevert":            jobActionHandler.Unrevert,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/compact":             jobActionHandler.Compact,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/fork":                jobActionHandler.Fork,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/revert":              jobActionHandler.Revert,
			"POST /api/v1/namespaces/{namespace}/jobs/{name}/quota-override":      jobActionHandler.QuotaOverride,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/quota-override/right": jobActionHandler.QuotaOverrideRight,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/export":               jobActionHandler.Export,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/diff":                 jobActionHandler.Diff,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/files":                jobActionHandler.Files,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/cat":                  jobActionHandler.Cat,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log":              jobActionHandler.Log,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/report":               jobActionHandler.Report,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/events":               jobActionHandler.Events,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/todo":                 jobActionHandler.Todo,
			"GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions":          jobActionHandler.Permissions,

			// CronJobs
			"GET /api/v1/cronjobs":                                        cronJobHandler.ListAll,
			"GET /api/v1/namespaces/{namespace}/cronjobs/":                cronJobHandler.List,
			"POST /api/v1/namespaces/{namespace}/cronjobs/":               cronJobHandler.Create,
			"GET /api/v1/namespaces/{namespace}/cronjobs/{name}":          cronJobHandler.Get,
			"PUT /api/v1/namespaces/{namespace}/cronjobs/{name}":          cronJobHandler.Update,
			"PATCH /api/v1/namespaces/{namespace}/cronjobs/{name}":        cronJobHandler.Patch,
			"DELETE /api/v1/namespaces/{namespace}/cronjobs/{name}":       cronJobHandler.Delete,
			"POST /api/v1/namespaces/{namespace}/cronjobs/{name}/suspend": cronJobHandler.Suspend,
			"POST /api/v1/namespaces/{namespace}/cronjobs/{name}/resume":  cronJobHandler.Resume,
			"POST /api/v1/namespaces/{namespace}/cronjobs/{name}/trigger": cronJobHandler.Trigger,
			"GET /api/v1/namespaces/{namespace}/cronjobs/{name}/history":  cronJobHandler.History,

			// AgentTemplates
			"GET /api/v1/agenttemplates":                                  agentTemplateHandler.ListAll,
			"GET /api/v1/namespaces/{namespace}/agenttemplates/":          agentTemplateHandler.List,
			"POST /api/v1/namespaces/{namespace}/agenttemplates/":         agentTemplateHandler.Create,
			"GET /api/v1/namespaces/{namespace}/agenttemplates/{name}":    agentTemplateHandler.Get,
			"PUT /api/v1/namespaces/{namespace}/agenttemplates/{name}":    agentTemplateHandler.Update,
			"PATCH /api/v1/namespaces/{namespace}/agenttemplates/{name}":  agentTemplateHandler.Patch,
			"DELETE /api/v1/namespaces/{namespace}/agenttemplates/{name}": agentTemplateHandler.Delete,

			// AgentSessions
			"GET /api/v1/agentsessions":                                        agentSessionHandler.ListAll,
			"GET /api/v1/namespaces/{namespace}/agentsessions/":                agentSessionHandler.List,
			"POST /api/v1/namespaces/{namespace}/agentsessions/":               agentSessionHandler.Create,
			"POST /api/v1/namespaces/{namespace}/agentsessions/name-preview":   handlers.HandleNamePreview,
			"GET /api/v1/namespaces/{namespace}/agentsessions/{name}":          agentSessionHandler.Get,
			"PATCH /api/v1/namespaces/{namespace}/agentsessions/{name}":        agentSessionHandler.Patch,
			"PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access":   agentSessionHandler.UpdateAccess,
			"DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}":       agentSessionHandler.Delete,
			"POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start":   agentSessionHandler.Start,
			"POST /api/v1/namespaces/{namespace}/agentsessions/{name}/stop":    agentSessionHandler.Stop,
			"POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart": agentSessionHandler.Restart,
			"GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log":      agentSessionHandler.Log,
			"GET /api/v1/namespaces/{namespace}/agentsessions/{name}/files":    agentSessionHandler.Files,
			"GET /api/v1/namespaces/{namespace}/agentsessions/{name}/cat":      agentSessionHandler.Cat,
			"POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message": agentSessionHandler.Message,
			"GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal": agentSessionHandler.ServeSessionTerminal,
			"GET /api/v1/namespaces/{namespace}/agentsessions/{name}/share":    agentSessionHandler.GetShare,
			"POST /api/v1/namespaces/{namespace}/agentsessions/{name}/share":   agentSessionHandler.UpdateShare,
			"DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}/share": agentSessionHandler.DeleteShare,

			// Teams, Schemas, References, A2APolicies
			"GET /api/v1/schemas/{kind}":                                             featuresHandler.Schema,
			"GET /api/v1/namespaces/{namespace}/references/{kind}":                   referencesHandler.List,
			"GET /api/v1/namespaces/{namespace}/references/{kind}/{name}/keys":       referencesHandler.Keys,
			"GET /api/v1/namespaces/{namespace}/teams/":                              teamHandler.List,
			"POST /api/v1/namespaces/{namespace}/teams":                              teamHandler.Create,
			"GET /api/v1/namespaces/{namespace}/teams/{group}":                       teamHandler.Get,
			"PUT /api/v1/namespaces/{namespace}/teams/{group}":                       teamHandler.Update,
			"DELETE /api/v1/namespaces/{namespace}/teams/{group}":                    teamHandler.Delete,
			"POST /api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move": teamHandler.MoveMember,
			"GET /api/v1/namespaces/{namespace}/a2apolicies/":                        a2aPoliciesHandler.List,
			"POST /api/v1/namespaces/{namespace}/a2apolicies":                        a2aPoliciesHandler.Create,
			"GET /api/v1/namespaces/{namespace}/a2apolicies/{name}":                  a2aPoliciesHandler.Get,
			"PUT /api/v1/namespaces/{namespace}/a2apolicies/{name}":                  a2aPoliciesHandler.Update,
			"DELETE /api/v1/namespaces/{namespace}/a2apolicies/{name}":               a2aPoliciesHandler.Delete,
			"GET /api/v1/namespaces/{namespace}/a2a/can-message":                     a2aCanMessageHandler.Get,

			// Config & System Logs
			"GET /api/v1/config":            configHandler.Get,
			"PUT /api/v1/config":            configHandler.Update,
			"PATCH /api/v1/config":          configHandler.Patch,
			"GET /api/v1/system/logs":       systemLogsHandler.ListSources,
			"GET /api/v1/system/logs/{pod}": systemLogsHandler.GetPodLogs,

			// Agents & Worker
			"GET /api/v1/agents":                                                                     agentHandler.ListAll,
			"GET /api/v1/namespaces/{namespace}/agents/":                                             agentHandler.List,
			"POST /api/v1/namespaces/{namespace}/agents/":                                            agentHandler.Create,
			"GET /api/v1/namespaces/{namespace}/agents/{name}":                                       agentHandler.Get,
			"PUT /api/v1/namespaces/{namespace}/agents/{name}":                                       agentHandler.Update,
			"PATCH /api/v1/namespaces/{namespace}/agents/{name}":                                     agentHandler.Patch,
			"DELETE /api/v1/namespaces/{namespace}/agents/{name}":                                    agentHandler.Delete,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/suspend":                              agentHandler.Suspend,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/resume":                               agentHandler.Resume,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/update-now":                           agentHandler.UpdateNow,
			"GET /api/v1/namespaces/{namespace}/agents/{name}/terminal":                              agentTerminalHandler.ServeTerminal,
			"GET /api/v1/namespaces/{namespace}/agents/{name}/pods":                                  agentHandler.ListPods,
			"GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs":                       agentHandler.GetPodLogs,
			"GET /api/v1/namespaces/{namespace}/agents/{name}/quota":                                 agentWorkerHandler.QuotaV2,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh":                        agentWorkerHandler.QuotaRefresh,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs":                          agentWorkerHandler.StartWorkerJob,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start":                    agentWorkerHandler.AuthStart,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code":                     agentWorkerHandler.AuthCode,
			"PUT /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials":               agentWorkerHandler.AuthSetCredentials,
			"DELETE /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}": agentWorkerHandler.AuthDeleteCredentials,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc":                            agentWorkerHandler.GC,
			"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init":                          agentWorkerHandler.Init,

			// Projects
			"GET /api/v1/namespaces/{namespace}/projects":                              projectHandler.List,
			"POST /api/v1/namespaces/{namespace}/projects":                             projectHandler.Create,
			"GET /api/v1/namespaces/{namespace}/projects/{name}":                       projectHandler.Get,
			"GET /api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}":    projectHandler.GetContext,
			"PUT /api/v1/namespaces/{namespace}/projects/{name}":                       projectHandler.Update,
			"PATCH /api/v1/namespaces/{namespace}/projects/{name}":                     projectHandler.Patch,
			"DELETE /api/v1/namespaces/{namespace}/projects/{name}":                    projectHandler.Delete,
			"GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches": projectHandler.Branches,

			// Access & Roles
			"GET /api/v1/namespaces/{namespace}/access/roles":            accessHandler.GetRoles,
			"GET /api/v1/namespaces/{namespace}/access/discovery":        accessHandler.GetDiscovery,
			"GET /api/v1/namespaces/{namespace}/roles/":                  rolesHandler.ListRoles,
			"POST /api/v1/namespaces/{namespace}/roles/":                 rolesHandler.CreateRole,
			"GET /api/v1/namespaces/{namespace}/roles/{name}":            rolesHandler.GetRole,
			"PUT /api/v1/namespaces/{namespace}/roles/{name}":            rolesHandler.UpdateRole,
			"DELETE /api/v1/namespaces/{namespace}/roles/{name}":         rolesHandler.DeleteRole,
			"POST /api/v1/namespaces/{namespace}/roles/{name}/available": rolesHandler.SetRoleAvailable,
			"GET /api/v1/clusterroles":                                   rolesHandler.ListClusterRoles,
			"POST /api/v1/clusterroles":                                  rolesHandler.CreateClusterRole,
			"GET /api/v1/clusterroles/{name}":                            rolesHandler.GetClusterRole,
			"PUT /api/v1/clusterroles/{name}":                            rolesHandler.UpdateClusterRole,
			"DELETE /api/v1/clusterroles/{name}":                         rolesHandler.DeleteClusterRole,
			"POST /api/v1/clusterroles/{name}/available":                 rolesHandler.SetClusterRoleAvailable,
		}
		agentWorkerHandler.RegisterProxyRoutes(routeHandlers)
		s.mountProtectedRoutes(r, routeHandlers)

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
			// The route pattern names the path parameters but never their
			// values, so it is safe for a share link's token route; the
			// parameter values other than the token name the object. The
			// raw query string is never logged.
			access := []any{
				"method", r.Method,
				"route", logging.Route(r),
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration", time.Since(start).String(),
				"requestId", requestId,
			}
			if params := logging.RouteParams(r, "token"); len(params) > 0 {
				access = append(access, "params", params)
			}
			log.V(1).Info("http request", access...)
			// Every 5xx answer must have had its cause logged at the
			// handling point; when it did not, the failure is recorded
			// here rather than being lost.
			if ww.Status() >= 500 && !state.HasFailureLogged() {
				logging.RequestLog(r, logging.LevelError,
					"request answered with a server error without a recorded cause",
					nil, logging.Int("status", ww.Status()), logging.Action("gave-up"))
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
