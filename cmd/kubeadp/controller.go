// Copyright Contributors to the kubeadp project

package main

import (
	"crypto/tls"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/open-policy-agent/cert-controller/pkg/rotator"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/logging"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kubeadpv1alpha1.AddToScheme(scheme))

	rootCmd.AddCommand(controllerCmd)
}

var controllerCmd = &cobra.Command{
	Use:   "controller",
	Short: "Start the kubeadp controller",
	Long: `Start the kubeadp Kubernetes controller.

The controller watches for Job resources and manages their execution
as Kubernetes Jobs using the referenced Agent configuration.

Example:
  kubeadp controller --metrics-bind-address=:8080 --health-probe-bind-address=:8081`,
	RunE: runController,
}

// Controller flags
var (
	metricsAddr                 string
	probeAddr                   string
	enableLeaderElection        bool
	secureMetrics               bool
	enableHTTP2                 bool
	a2aOperatorURL              string
	defaultAgentImage           string
	defaultAgentImagePullPolicy string
	serverCASecret              string
	serverCAKey                 string
	serverCANamespace           string

	leaseDuration time.Duration
	renewDeadline time.Duration
	retryPeriod   time.Duration

	quotaHeldRefreshInterval time.Duration

	// Provider-quota admission webhook. The cert-controller rotator writes the
	// serving certificate into --webhook-secret-name; the pod mounts that
	// Secret read-only at --webhook-cert-dir (the kubelet syncs it), and the
	// rotator injects the CA bundle into the ValidatingWebhookConfiguration
	// named by --webhook-config-name.
	webhookEnabled     bool
	webhookPort        int
	webhookCertDir     string
	webhookSecretName  string
	webhookServiceName string
	webhookConfigName  string
	webhookNamespace   string
)

func init() {
	controllerCmd.Flags().StringVar(&metricsAddr, "metrics-bind-address", ":8080",
		"The address the metric endpoint binds to.")
	controllerCmd.Flags().StringVar(&probeAddr, "health-probe-bind-address", ":8081",
		"The address the probe endpoint binds to.")
	controllerCmd.Flags().BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	controllerCmd.Flags().DurationVar(&leaseDuration, "leader-elect-lease-duration", 60*time.Second,
		"How long another replica waits before it takes over a lease that is not renewed.")
	controllerCmd.Flags().DurationVar(&renewDeadline, "leader-elect-renew-deadline", 45*time.Second,
		"How long the leader keeps trying to renew its lease before it stops. "+
			"An outage of the Kubernetes API shorter than this does not restart the controller.")
	controllerCmd.Flags().DurationVar(&retryPeriod, "leader-elect-retry-period", 5*time.Second,
		"Time between two attempts to take or renew the lease.")
	controllerCmd.Flags().DurationVar(&quotaHeldRefreshInterval, "quota-held-refresh-interval", 10*time.Minute,
		"Maximum interval between provider quota refreshes for held Jobs, per provider "+
			"account (shared across all Jobs and Agents of the account). Jobs held for "+
			"provider quota are re-checked continuously; only the refreshes are bounded.")
	controllerCmd.Flags().BoolVar(&webhookEnabled, "webhook-enabled", false,
		"Enable the provider-quota admission webhook for Job CREATE. The webhook "+
			"re-reads the agent's provider quota at submission (Warn returns an admission "+
			"warning, Strict denies); an agent that does not answer means the quota is "+
			"unreadable, which Strict refuses and Warn holds at the start gate. Only a "+
			"controller that is down lets the creation pass (failurePolicy Ignore).")
	controllerCmd.Flags().IntVar(&webhookPort, "webhook-port", 9443,
		"Port the admission webhook server listens on.")
	controllerCmd.Flags().StringVar(&webhookCertDir, "webhook-cert-dir", "/tmp/k8s-webhook-server/serving-certs",
		"Directory the webhook server reads the serving certificate (tls.crt/"+
			"tls.key) from. The cert-controller rotator writes the certificate "+
			"into --webhook-secret-name; the pod mounts that Secret read-only here.")
	controllerCmd.Flags().StringVar(&webhookSecretName, "webhook-secret-name", "kubeadp-webhook-server-cert",
		"Name of the Secret (in --webhook-namespace) holding the webhook serving "+
			"certificate and CA. When it does not hold a certificate yet, the "+
			"controller issues a self-signed pair and stores it there.")
	controllerCmd.Flags().StringVar(&webhookServiceName, "webhook-service-name", "",
		"Name of the Service (in --webhook-namespace) that routes API-server webhook "+
			"calls to this port. Used to build the certificate DNS names.")
	controllerCmd.Flags().StringVar(&webhookConfigName, "webhook-config-name", "",
		"Name of the ValidatingWebhookConfiguration whose webhooks get the CA "+
			"bundle. Empty leaves the webhook configurations untouched (the "+
			"certificate is still created).")
	controllerCmd.Flags().StringVar(&webhookNamespace, "webhook-namespace", "",
		"Namespace of the webhook Service, Secret and ValidatingWebhookConfiguration. "+
			"Defaults to the controller's own namespace (POD_NAMESPACE or the service "+
			"account file).")
	controllerCmd.Flags().BoolVar(&secureMetrics, "metrics-secure", false,
		"If set the metrics endpoint is served securely")
	controllerCmd.Flags().BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	controllerCmd.Flags().StringVar(&a2aOperatorURL, "a2a-operator-url", "",
		"The base URL of the operator control-plane server (which serves the A2A "+
			"directory). Injected into agent pods as KUBEADP_A2A_OPERATOR_URL. "+
			"When empty the well-known default (kubeadp-server.<namespace>.svc) is used.")
	controllerCmd.Flags().StringVar(&defaultAgentImage, "default-agent-image", "",
		"Default kubeadp-agent server image for Agent pods when Agent.spec.kubeadpImage "+
			"is unset. Falls back to KUBEADP_DEFAULT_AGENT_IMAGE, then the built-in digest.")
	controllerCmd.Flags().StringVar(&defaultAgentImagePullPolicy, "default-agent-image-pull-policy", "",
		"Image pull policy for agent and repo-sync containers (Always, IfNotPresent, or Never). "+
			"Falls back to KUBEADP_DEFAULT_AGENT_IMAGE_PULL_POLICY, then IfNotPresent.")
	controllerCmd.Flags().StringVar(&serverCASecret, "server-ca-secret", "",
		"Name of a Secret (in the controller namespace) holding the CA certificate of the "+
			"operator server's TLS certificate (key --server-ca-secret-key). When set, the operator "+
			"is expected to serve HTTPS and this CA is injected into every agent pod so agents trust "+
			"the server. The Helm chart passes the server TLS/CA Secret when server.tls is configured. "+
			"Empty leaves agents on the plain-HTTP path.")
	controllerCmd.Flags().StringVar(&serverCAKey, "server-ca-secret-key", "ca.crt",
		"Key within --server-ca-secret holding the CA certificate.")
	controllerCmd.Flags().StringVar(&serverCANamespace, "server-ca-secret-namespace", "",
		"Namespace of --server-ca-secret. Defaults to the controller's own namespace.")
	controllerCmd.Flags().StringVar(&logLevel, "log-level", "info",
		"Minimum severity the controller emits: debug, info, warn or error.")
}

func resolveDefaultImageFlag(flagName, flagVal string, flagChanged bool, envName string) (string, bool, error) {
	if flagChanged {
		v := strings.TrimSpace(flagVal)
		if v == "" || !strings.Contains(v, "/") {
			return "", false, fmt.Errorf("invalid --%s %q: must be a non-empty image reference containing '/'", flagName, flagVal)
		}
		return v, true, nil
	}
	if envVal, ok := os.LookupEnv(envName); ok {
		v := strings.TrimSpace(envVal)
		if v == "" || !strings.Contains(v, "/") {
			return "", false, fmt.Errorf("invalid %s %q: must be a non-empty image reference containing '/'", envName, envVal)
		}
		return v, true, nil
	}
	return "", false, nil
}

func resolveDefaultPullPolicyFlag(flagName, flagVal string, flagChanged bool, envName string) (corev1.PullPolicy, bool, error) {
	validate := func(src, raw string) (corev1.PullPolicy, error) {
		v := corev1.PullPolicy(strings.TrimSpace(raw))
		switch v {
		case corev1.PullAlways, corev1.PullIfNotPresent, corev1.PullNever:
			return v, nil
		default:
			return "", fmt.Errorf("invalid %s %q: must be Always, IfNotPresent, or Never", src, raw)
		}
	}
	if flagChanged {
		p, err := validate("--"+flagName, flagVal)
		if err != nil {
			return "", false, err
		}
		return p, true, nil
	}
	if envVal, ok := os.LookupEnv(envName); ok {
		p, err := validate(envName, envVal)
		if err != nil {
			return "", false, err
		}
		return p, true, nil
	}
	return "", false, nil
}

// splitComma splits a comma-separated list, trimming whitespace and dropping
// empty entries.
func splitComma(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runController(cmd *cobra.Command, args []string) error {
	if err := resolveLogLevel(); err != nil {
		return err
	}
	if img, set, err := resolveDefaultImageFlag("default-agent-image", defaultAgentImage, cmd.Flags().Changed("default-agent-image"), "KUBEADP_DEFAULT_AGENT_IMAGE"); err != nil {
		return err
	} else if set {
		controller.SetDefaultKubeadpImage(img)
	}
	if policy, set, err := resolveDefaultPullPolicyFlag("default-agent-image-pull-policy", defaultAgentImagePullPolicy, cmd.Flags().Changed("default-agent-image-pull-policy"), "KUBEADP_DEFAULT_AGENT_IMAGE_PULL_POLICY"); err != nil {
		return err
	} else if set {
		controller.SetDefaultKubeadpImagePullPolicy(policy)
	}
	controller.SetOperatorURL(a2aOperatorURL)
	controller.SetServerCA(serverCASecret, serverCAKey, serverCANamespace)
	controller.SetHeldQuotaRefreshInterval(quotaHeldRefreshInterval)
	accessAny := os.Getenv("KUBEADP_ACCESS_GRANT_ANY") == "true"
	accessRoles := splitComma(os.Getenv("KUBEADP_ACCESS_GRANTABLE_ROLES"))

	// One JSON logger for everything: cap the logr verbosity at debug so no
	// line is printed with an unnamed level, install it as the root logger,
	// and route the klog output of the libraries through the same logger.
	jsonLogger := logging.CapLevels(zap.New(zap.UseFlagOptions(structuredLogOptions())))
	ctrl.SetLogger(jsonLogger)
	logging.SetBase(jsonLogger)
	logging.BridgeKlog(jsonLogger)

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancelation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	tlsOpts := []func(*tls.Config){}
	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	webhookOptions := webhook.Options{
		TLSOpts: tlsOpts,
	}

	ctx := ctrl.SetupSignalHandler()
	cfg := ctrl.GetConfigOrDie()
	// Every reconcile of a pod can bring the same API warning back: log each once.
	cfg.WarningHandlerWithContext = ctrllog.NewKubeAPIWarningLogger(ctrllog.KubeAPIWarningLoggerOptions{Deduplicate: true})
	if err := waitForAPIServer(ctx, cfg, probeAddr); err != nil {
		logging.Log(setupLog, logging.LevelError, "the Kubernetes API server is not reachable", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		os.Exit(1)
	}

	// The webhook serving certificate is provisioned by the cert-controller
	// rotator: it writes the certificate to the Secret the controller pod mounts
	// read-only at --webhook-cert-dir (the kubelet syncs the Secret into the
	// mount) and injects the CA into the ValidatingWebhookConfiguration. The
	// admission webhook server is started only once the certificate is ready
	// (see below), because the controller-runtime webhook server stops the
	// manager while the certificate files are missing. Until then the controller
	// runs without the webhook, and a failure to set up the rotator does not stop
	// the controller.
	var certRotor *rotator.CertRotator
	if webhookEnabled {
		webhookNamespace = resolveWebhookNamespace()
		if webhookServiceName == "" {
			return fmt.Errorf("--webhook-service-name is required when the webhook is enabled")
		}
		certRotor = buildWebhookCertRotator()
		webhookOptions.Port = webhookPort
		webhookOptions.CertDir = webhookCertDir
	}

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme: scheme,
		Metrics: metricsserver.Options{
			BindAddress:   metricsAddr,
			SecureServing: secureMetrics,
			TLSOpts:       tlsOpts,
		},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "kubeadp.io",
		LeaseDuration:          &leaseDuration,
		RenewDeadline:          &renewDeadline,
		RetryPeriod:            &retryPeriod,
		// The process ends as soon as the manager stops, so the lease can be given
		// back: a restarted controller takes over at once instead of waiting for
		// the lease to expire.
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to start manager", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		os.Exit(1)
	}

	jobReconcileEvents := make(chan event.GenericEvent, 256)
	sessionReconcileEvents := make(chan event.GenericEvent, 256)

	// The operator answers "may I bind this role" with a SelfSubjectAccessReview
	// asked of the API server, so the installation's grantableRoles stay as
	// rights on the controller ClusterRole while the review is the runtime truth.
	accessCfg := controller.NewAccessConfig(accessAny, accessRoles, mgr.GetClient())

	jobReconciler := controller.NewJobReconciler(
		mgr.GetClient(),
		mgr.GetScheme(),
		controller.WithObjectRecorder(mgr.GetEventRecorder("job-controller")),
	)
	jobReconciler.APIReader = mgr.GetAPIReader()
	jobReconciler.ReenqueueEvents = jobReconcileEvents
	jobReconciler.AccessConfig = accessCfg
	if err = jobReconciler.SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "Job"))
		os.Exit(1)
	}

	if webhookEnabled && certRotor != nil {
		// The rotator provisions the certificate and injects the CA. It runs as a
		// manager component (a namespaced cache, a reconciler and the rotation
		// runnable). A failure to add it is logged and does not stop the
		// controller; the webhook simply is not started.
		if err := rotator.AddRotator(mgr, certRotor); err != nil {
			logging.Log(setupLog, logging.LevelError, "unable to add the webhook certificate rotator; the webhook will not start", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		} else {
			quotaWebhook := &controller.JobQuotaWebhook{
				Client: mgr.GetClient(),
				Gate:   jobReconciler.Gate,
			}
			// Start the webhook server only once the certificate is ready: the
			// controller-runtime webhook server stops the manager while the
			// certificate files are missing. If the server ends, the gauge is
			// reset and the server is started again after a delay, until the
			// context ends.
			go func() {
				<-certRotor.IsReady
				for {
					webhookCertificateReady.Set(1)
					ws := webhook.NewServer(webhookOptions)
					ws.Register("/validate-kubeadp-io-v1alpha1-job", &webhook.Admission{Handler: quotaWebhook})
					err := ws.Start(ctx)
					webhookCertificateReady.Set(0)
					if ctx.Err() != nil {
						return
					}
					logging.Log(setupLog, logging.LevelError, "webhook server stopped; restarting in 10s", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
					select {
					case <-ctx.Done():
						return
					case <-time.After(10 * time.Second):
					}
				}
			}()
		}
	}

	if err = (&controller.AgentReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: controller.WithObjectRecorder(mgr.GetEventRecorder("agent-controller")),
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "Agent"))
		os.Exit(1)
	}

	if err = (&controller.AgentTemplateReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "AgentTemplate"))
		os.Exit(1)
	}

	if err = (&controller.CronJobReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: controller.WithObjectRecorder(mgr.GetEventRecorder("cronjob-controller")),
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "CronJob"))
		os.Exit(1)
	}

	if err = (&controller.AgentSessionReconciler{
		Client:          mgr.GetClient(),
		Scheme:          mgr.GetScheme(),
		Recorder:        controller.WithObjectRecorder(mgr.GetEventRecorder("agentsession-controller")),
		ReenqueueEvents: sessionReconcileEvents,
		Gate:            jobReconciler.Gate,
		AccessConfig:    accessCfg,
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "AgentSession"))
		os.Exit(1)
	}

	if err = (&controller.ProjectReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "Project"))
		os.Exit(1)
	}

	if err = (&controller.A2APolicyReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "A2APolicy"))
		os.Exit(1)
	}

	if err = (&controller.TeamReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to create controller", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"), logging.Str("controller", "Team"))
		os.Exit(1)
	}

	if err = mgr.Add(&controller.PeriodicReenqueuer{
		Client:        mgr.GetClient(),
		Cache:         mgr.GetCache(),
		JobEvents:     jobReconcileEvents,
		SessionEvents: sessionReconcileEvents,
	}); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to register periodic anti-entropy reenqueuer", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		os.Exit(1)
	}

	if clientset, csErr := kubernetes.NewForConfig(mgr.GetConfig()); csErr == nil {
		if err = mgr.Add(&controller.A2AOIDCMirror{
			Client:    mgr.GetClient(),
			Clientset: clientset,
		}); err != nil {
			logging.Log(setupLog, logging.LevelError, "unable to register a2a oidc mirror", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
			os.Exit(1)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to set up health check", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		os.Exit(1)
	}
	// Readiness is independent of the admission webhook: a certificate or
	// webhook problem must not take the controller out of its ready state. The
	// webhook degrades on its own and is retried by the certificate rotator.
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		logging.Log(setupLog, logging.LevelError, "unable to set up ready check", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		logging.Log(setupLog, logging.LevelError, "problem running manager", err, logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		os.Exit(1)
	}

	return nil
}
