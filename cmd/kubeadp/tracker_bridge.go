// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/tracker"
)

var (
	trackerConfigPath  string
	trackerListenAddr  string
	trackerHTTPTimeout time.Duration
	trackerMetricsAddr string
	trackerProbeAddr   string
)

var trackerBridgeCmd = &cobra.Command{
	Use:   "tracker-bridge",
	Short: "Run the external task-tracker webhook and write-back bridge",
	Long:  "Bridges external task tracker events (such as Vikunja webhooks) to kubeadp Jobs and writes Job state transitions back to the tracker.",
	RunE: func(_ *cobra.Command, _ []string) error {
		return runTrackerBridge()
	},
}

func init() {
	trackerBridgeCmd.Flags().StringVar(&trackerConfigPath, "config", "/etc/kubeadp-tracker/config/config.yaml", "Path to tracker bridge YAML configuration file")
	trackerBridgeCmd.Flags().StringVar(&trackerListenAddr, "address", ":8090", "HTTP listen address for tracker webhooks")
	trackerBridgeCmd.Flags().DurationVar(&trackerHTTPTimeout, "http-timeout", 15*time.Second, "Timeout for tracker API requests and webhook handling")
	trackerBridgeCmd.Flags().StringVar(&trackerMetricsAddr, "metrics-bind-address", "0", "Address for controller-runtime metrics (0 disables)")
	trackerBridgeCmd.Flags().StringVar(&trackerProbeAddr, "health-probe-bind-address", ":8081", "Address for controller-runtime health probes")
	trackerBridgeCmd.Flags().StringVar(&logLevel, "log-level", "info",
		"Minimum severity the tracker bridge emits: debug, info, warn or error.")
	rootCmd.AddCommand(trackerBridgeCmd)
}

// syncedServer waits for the manager's informer caches to sync before starting
// the embedded manager.Server and flipping the readiness flag.
type syncedServer struct {
	cache  cache.Cache
	synced *atomic.Bool
	server *manager.Server
}

func (s *syncedServer) Start(ctx context.Context) error {
	if !s.cache.WaitForCacheSync(ctx) {
		return fmt.Errorf("cache failed to sync before webhook server start")
	}
	s.synced.Store(true)
	return s.server.Start(ctx)
}

func runTrackerBridge() error {
	if err := resolveLogLevel(); err != nil {
		return err
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(structuredLogOptions())))

	cfg, err := tracker.LoadConfig(trackerConfigPath)
	if err != nil {
		return fmt.Errorf("load tracker bridge config: %w", err)
	}

	trk, err := tracker.NewVikunja(cfg.Tracker.URL, cfg.WebhookSecret(), trackerHTTPTimeout)
	if err != nil {
		return fmt.Errorf("init tracker client: %w", err)
	}

	s := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(s))
	utilruntime.Must(kubeadpv1alpha1.AddToScheme(s))

	defaultNamespaces := make(map[string]cache.Config, len(cfg.Namespaces()))
	for _, ns := range cfg.Namespaces() {
		defaultNamespaces[ns] = cache.Config{}
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 s,
		Metrics:                metricsserver.Options{BindAddress: trackerMetricsAddr},
		HealthProbeBindAddress: trackerProbeAddr,
		Cache:                  cache.Options{DefaultNamespaces: defaultNamespaces},
	})
	if err != nil {
		return fmt.Errorf("create manager: %w", err)
	}

	var cacheSynced atomic.Bool
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("register healthz check: %w", err)
	}
	if err := mgr.AddReadyzCheck("cache-sync", func(_ *http.Request) error {
		if !cacheSynced.Load() {
			return fmt.Errorf("caches not synced")
		}
		return nil
	}); err != nil {
		return fmt.Errorf("register readyz check: %w", err)
	}

	reporter := &tracker.JobReporter{
		Client:  mgr.GetClient(),
		Tracker: trk,
		Config:  cfg,
		Timeout: trackerHTTPTimeout,
	}
	if err := reporter.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("setup job reporter: %w", err)
	}

	bridge := &tracker.Bridge{
		Client:  mgr.GetClient(),
		Tracker: trk,
		Config:  cfg,
		Timeout: trackerHTTPTimeout,
	}

	// Keep the HTTP server write timeout strictly above the webhook handler timeout.
	writeTimeout := trackerHTTPTimeout + 15*time.Second
	shutdownTimeout := 10 * time.Second
	webhookServer := &manager.Server{
		Name:            "tracker-webhook",
		ShutdownTimeout: &shutdownTimeout,
		Server: &http.Server{
			Addr:              trackerListenAddr,
			Handler:           bridge.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       60 * time.Second,
		},
	}

	if err := mgr.Add(&syncedServer{
		cache:  mgr.GetCache(),
		synced: &cacheSynced,
		server: webhookServer,
	}); err != nil {
		return fmt.Errorf("register webhook server: %w", err)
	}

	return mgr.Start(ctrl.SetupSignalHandler())
}
