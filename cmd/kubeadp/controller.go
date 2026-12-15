// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"os"
	"strings"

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
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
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
	metricsAddr          string
	probeAddr            string
	enableLeaderElection bool
	secureMetrics        bool
	enableHTTP2          bool
	a2aOperatorURL       string
	defaultAgentImage    string
	defaultExecutorImage string
)

func init() {
	controllerCmd.Flags().StringVar(&metricsAddr, "metrics-bind-address", ":8080",
		"The address the metric endpoint binds to.")
	controllerCmd.Flags().StringVar(&probeAddr, "health-probe-bind-address", ":8081",
		"The address the probe endpoint binds to.")
	controllerCmd.Flags().BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	controllerCmd.Flags().BoolVar(&secureMetrics, "metrics-secure", false,
		"If set the metrics endpoint is served securely")
	controllerCmd.Flags().BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	controllerCmd.Flags().StringVar(&a2aOperatorURL, "a2a-operator-url", "",
		"The base URL of the operator control-plane server (which serves the A2A "+
			"directory). Injected into agent and job pods as KUBEADP_A2A_OPERATOR_URL. "+
			"When empty the well-known default (kubeadp-server.<namespace>.svc) is used.")
	controllerCmd.Flags().StringVar(&defaultAgentImage, "default-agent-image", "",
		"Default kubeadp-agent server image for Agent pods when Agent.spec.kubeadpImage "+
			"is unset. Falls back to KUBEADP_DEFAULT_AGENT_IMAGE, then the built-in digest.")
	controllerCmd.Flags().StringVar(&defaultExecutorImage, "default-executor-image", "",
		"Default executor image for Agent pods when Agent.spec.executorImage "+
			"is unset. Falls back to KUBEADP_DEFAULT_EXECUTOR_IMAGE, then the built-in default.")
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

func runController(cmd *cobra.Command, args []string) error {
	if img, set, err := resolveDefaultImageFlag("default-agent-image", defaultAgentImage, cmd.Flags().Changed("default-agent-image"), "KUBEADP_DEFAULT_AGENT_IMAGE"); err != nil {
		return err
	} else if set {
		controller.SetDefaultKubeadpImage(img)
	}
	if img, set, err := resolveDefaultImageFlag("default-executor-image", defaultExecutorImage, cmd.Flags().Changed("default-executor-image"), "KUBEADP_DEFAULT_EXECUTOR_IMAGE"); err != nil {
		return err
	} else if set {
		controller.SetDefaultExecutorImage(img)
	}
	controller.SetOperatorURL(a2aOperatorURL)

	opts := zap.Options{
		Development: true,
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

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

	webhookServer := webhook.NewServer(webhook.Options{
		TLSOpts: tlsOpts,
	})

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Metrics: metricsserver.Options{
			BindAddress:   metricsAddr,
			SecureServing: secureMetrics,
			TLSOpts:       tlsOpts,
		},
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "kubeadp.io",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	jobReconcileEvents := make(chan event.GenericEvent, 256)
	sessionReconcileEvents := make(chan event.GenericEvent, 256)

	jobReconciler := controller.NewJobReconciler(
		mgr.GetClient(),
		mgr.GetScheme(),
		mgr.GetEventRecorder("job-controller"),
	)
	jobReconciler.APIReader = mgr.GetAPIReader()
	jobReconciler.ReenqueueEvents = jobReconcileEvents
	if clientset, csErr := kubernetes.NewForConfig(mgr.GetConfig()); csErr == nil {
		jobReconciler.PodLogReader = func(ctx context.Context, namespace, pod, container string, limitBytes int64) (string, error) {
			stream, err := clientset.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container, LimitBytes: &limitBytes}).Stream(ctx)
			if err != nil {
				return "", err
			}
			defer func() { _ = stream.Close() }()
			b, err := io.ReadAll(stream)
			return string(b), err
		}
	} else {
		setupLog.Error(csErr, "no clientset: the worker job id is learned when the job-submit pod ends")
	}
	if err = jobReconciler.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Job")
		os.Exit(1)
	}

	if err = (&controller.AgentReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: mgr.GetEventRecorder("agent-controller"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Agent")
		os.Exit(1)
	}

	if err = (&controller.JobAdoptionReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: mgr.GetEventRecorder("job-adoption-controller"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "JobAdoption")
		os.Exit(1)
	}

	if err = (&controller.AgentTemplateReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "AgentTemplate")
		os.Exit(1)
	}

	if err = (&controller.CronJobReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: mgr.GetEventRecorder("cronjob-controller"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "CronJob")
		os.Exit(1)
	}

	if err = (&controller.AgentSessionReconciler{
		Client:          mgr.GetClient(),
		Scheme:          mgr.GetScheme(),
		Recorder:        mgr.GetEventRecorder("agentsession-controller"),
		ReenqueueEvents: sessionReconcileEvents,
		Gate:            jobReconciler.Gate,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "AgentSession")
		os.Exit(1)
	}

	if err = (&controller.ProjectReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Project")
		os.Exit(1)
	}

	if err = (&controller.RegistryReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Registry")
		os.Exit(1)
	}

	if err = (&controller.A2APolicyReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "A2APolicy")
		os.Exit(1)
	}

	if err = (&controller.TeamReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Team")
		os.Exit(1)
	}

	if err = mgr.Add(&controller.PeriodicReenqueuer{
		Client:        mgr.GetClient(),
		Cache:         mgr.GetCache(),
		JobEvents:     jobReconcileEvents,
		SessionEvents: sessionReconcileEvents,
	}); err != nil {
		setupLog.Error(err, "unable to register periodic anti-entropy reenqueuer")
		os.Exit(1)
	}

	if clientset, csErr := kubernetes.NewForConfig(mgr.GetConfig()); csErr == nil {
		if err = mgr.Add(&controller.A2AOIDCMirror{
			Client:    mgr.GetClient(),
			Clientset: clientset,
		}); err != nil {
			setupLog.Error(err, "unable to register a2a oidc mirror")
			os.Exit(1)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}

	return nil
}
