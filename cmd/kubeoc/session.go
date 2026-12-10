// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	kubeadp "github.com/cjblackout/kubeadp/internal/kubeadp"
)

const (
	// sessionDetachKey is Ctrl-], the detach key for session attach.
	sessionDetachKey byte = 0x1d
	// kubeadpServerPort is the dashboard server port from the default chart.
	kubeadpServerPort = 2746
)

func init() {
	rootCmd.AddCommand(newSessionCmd())
}

func newSessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Manage agent sessions",
		Long: `Session commands operate on the AgentSession CRs of a namespace.
ls and get read the CRs from the cluster; start, stop, restart and logs
talk to the session's worker Agent via its local API (the Agent's status
URL plus the token from its kubeadp Secret). attach opens a live terminal
to a session running on an orchestrator agent through the kubeadp server.
apply and delete create and remove sessions through the kubeadp server
(the same REST routes the dashboard uses), so they enforce the same RBAC.

Examples:
  kubeoc session ls -n production
  kubeoc session get my-session -n production
  kubeoc session start my-session -n production
  kubeoc session apply my-session --agent my-orchestrator -n production
  kubeoc session delete my-session -n production
  kubeoc session logs my-session -n production --tail 100
  kubeoc session attach my-session -n production`,
	}
	cmd.AddCommand(newSessionLsCmd())
	cmd.AddCommand(newSessionGetCmd())
	cmd.AddCommand(newSessionStartCmd())
	cmd.AddCommand(newSessionStopCmd())
	cmd.AddCommand(newSessionRestartCmd())
	cmd.AddCommand(newSessionLogsCmd())
	cmd.AddCommand(newSessionApplyCmd())
	cmd.AddCommand(newSessionDeleteCmd())
	cmd.AddCommand(newSessionAttachCmd())
	return cmd
}

// sessionPhase renders a session phase, treating an empty phase as Pending.
func sessionPhase(s kubeadpv1alpha1.AgentSession) string {
	phase := string(s.Status.Phase)
	if phase == "" {
		phase = "Pending"
	}
	return phase
}

func newSessionLsCmd() *cobra.Command {
	var (
		namespace string
		output    string
	)

	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List agent sessions in a namespace",
		RunE: func(cmd *cobra.Command, args []string) error {
			ns := resolveNamespace(namespace)
			k8sClient, err := getK8sClient()
			if err != nil {
				return err
			}

			var list kubeadpv1alpha1.AgentSessionList
			if err := k8sClient.List(cmd.Context(), &list, client.InNamespace(ns)); err != nil {
				return fmt.Errorf("failed to list agent sessions: %w", err)
			}

			if handled, err := outputFormat(output, list.Items); handled {
				return err
			}

			if len(list.Items) == 0 {
				fmt.Printf("No agent sessions found in namespace %q\n", ns)
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tAGENT\tPHASE\tENGINE\tRESTARTS\tUPTIME")
			for _, s := range list.Items {
				uptime := ""
				if s.Status.UptimeSecs > 0 {
					uptime = fmt.Sprintf("%ds", s.Status.UptimeSecs)
				}
				engine := s.Status.Engine
				if engine == "" {
					engine = "-"
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n",
					s.Name, s.Spec.AgentRef.Name, sessionPhase(s), engine, s.Status.RestartCount, uptime)
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace to list sessions in (default: current context namespace)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

func newSessionGetCmd() *cobra.Command {
	var (
		namespace string
		output    string
	)

	cmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Get one agent session in a namespace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ns := resolveNamespace(namespace)
			k8sClient, err := getK8sClient()
			if err != nil {
				return err
			}

			var s kubeadpv1alpha1.AgentSession
			if err := k8sClient.Get(cmd.Context(), client.ObjectKey{Namespace: ns, Name: args[0]}, &s); err != nil {
				return fmt.Errorf("failed to get session %q: %w", args[0], err)
			}

			if handled, err := outputFormat(output, s); handled {
				return err
			}

			engine := s.Status.Engine
			if engine == "" {
				engine = "-"
			}
			uptime := ""
			if s.Status.UptimeSecs > 0 {
				uptime = fmt.Sprintf("%ds", s.Status.UptimeSecs)
			}
			fmt.Printf("Name:      %s\n", s.Name)
			fmt.Printf("Namespace: %s\n", ns)
			fmt.Printf("Agent:     %s\n", s.Spec.AgentRef.Name)
			fmt.Printf("Phase:     %s\n", sessionPhase(s))
			fmt.Printf("Engine:    %s\n", engine)
			fmt.Printf("Restarts:  %d\n", s.Status.RestartCount)
			fmt.Printf("Uptime:    %s\n", uptime)
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace of the session (default: current context namespace)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

// newSessionActionCmd builds a start/stop/restart command for the given action.
func newSessionActionCmd(use, short, action string) *cobra.Command {
	var namespace string

	cmd := &cobra.Command{
		Use:   fmt.Sprintf("%s <name>", use),
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ns := resolveNamespace(namespace)
			ctx := cmd.Context()
			k8sClient, err := getK8sClient()
			if err != nil {
				return err
			}
			client, err := workerClientForSession(ctx, k8sClient, ns, args[0])
			if err != nil {
				return err
			}
			var actErr error
			switch action {
			case "start":
				_, actErr = client.SessionStart(ctx, args[0])
			case "stop":
				_, actErr = client.SessionStop(ctx, args[0])
			case "restart":
				_, actErr = client.SessionRestart(ctx, args[0])
			}
			if actErr != nil {
				return fmt.Errorf("failed to %s session %q: %w", action, args[0], actErr)
			}
			fmt.Printf("Session %q %sed.\n", args[0], action)
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace of the session (default: current context namespace)")
	return cmd
}

func newSessionStartCmd() *cobra.Command {
	return newSessionActionCmd("start", "Start an agent session", "start")
}

func newSessionStopCmd() *cobra.Command {
	return newSessionActionCmd("stop", "Stop an agent session", "stop")
}

func newSessionRestartCmd() *cobra.Command {
	return newSessionActionCmd("restart", "Restart an agent session", "restart")
}

func newSessionLogsCmd() *cobra.Command {
	var (
		namespace string
		tail      int
	)

	cmd := &cobra.Command{
		Use:   "logs <name>",
		Short: "Print the logs of an agent session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ns := resolveNamespace(namespace)
			ctx := cmd.Context()
			k8sClient, err := getK8sClient()
			if err != nil {
				return err
			}
			client, err := workerClientForSession(ctx, k8sClient, ns, args[0])
			if err != nil {
				return err
			}
			var tailPtr *uint64
			if tail > 0 {
				v := uint64(tail)
				tailPtr = &v
			}
			logs, err := client.SessionLog(ctx, args[0], tailPtr)
			if err != nil {
				return fmt.Errorf("failed to fetch logs of session %q: %w", args[0], err)
			}
			if !strings.HasSuffix(logs, "\n") {
				logs += "\n"
			}
			_, _ = fmt.Fprint(cmd.OutOrStdout(), logs)
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace of the session (default: current context namespace)")
	cmd.Flags().IntVar(&tail, "tail", 0, "Number of log lines to fetch (default: all)")
	return cmd
}

func newSessionApplyCmd() *cobra.Command {
	var (
		namespace string
		agent     string
		sandbox   bool
		server    string
	)

	cmd := &cobra.Command{
		Use:   "apply <name>",
		Short: "Create a session on an orchestrator agent",
		Long: `Create a new session on an orchestrator agent through the kubeadp server,
the same route the dashboard uses, so the same RBAC (create on agentsessions)
applies. The engine is always the agent's resolved engine and cannot be set
here.

The argument is the session's display name. If it collides with an existing
session the server derives a unique resource name; the name actually created
is printed.

Examples:
  kubeoc session apply my-session --agent my-orchestrator -n production
  kubeoc session apply my-session --agent my-orchestrator --sandbox=false -n production`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			token, err := kubeconfigTokenForServer()
			if err != nil {
				return err
			}
			return runSessionApply(cmd.Context(), resolveNamespace(namespace), args[0], agent, sandbox, server, token, cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Session namespace (defaults to current kubeconfig context)")
	cmd.Flags().StringVar(&agent, "agent", "", "Orchestrator agent the session runs on (required)")
	cmd.Flags().BoolVar(&sandbox, "sandbox", true, "Run the session under sandbox containment (default true; use --sandbox=false to disable)")
	cmd.Flags().StringVar(&server, "server", "", "kubeadp server URL (defaults to KUBEADP_SERVER_URL or the in-cluster service)")
	return cmd
}

func runSessionApply(ctx context.Context, namespace, name, agentName string, sandbox bool, serverURL, token string, out io.Writer) error {
	if strings.TrimSpace(agentName) == "" {
		return fmt.Errorf("--agent is required")
	}
	base, err := sessionServerBase(ctx, namespace, serverURL)
	if err != nil {
		return err
	}

	reqBody := struct {
		Name      string `json:"name"`
		AgentName string `json:"agentName"`
		Sandbox   *bool  `json:"sandbox"`
	}{Name: name, AgentName: agentName, Sandbox: &sandbox}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("failed to encode session request: %w", err)
	}

	resp, err := sessionServerRequest(ctx, http.MethodPost,
		fmt.Sprintf("%s/api/v1/namespaces/%s/agentsessions", base, namespace),
		body, token)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("failed to read session create response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("failed to create session %q: %s", name, sessionServerErrorText(resp.StatusCode, respBody))
	}

	var created struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(respBody, &created); err == nil && created.Name != "" {
		fmt.Fprintf(out, "Session %q created on agent %q.\n", created.Name, agentName)
	} else {
		fmt.Fprintf(out, "Session %q created on agent %q.\n", name, agentName)
	}
	return nil
}

func newSessionDeleteCmd() *cobra.Command {
	var (
		namespace string
		server    string
	)

	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a session",
		Long: `Delete a session through the kubeadp server, the same route the dashboard
uses, so the same RBAC (delete on agentsessions) applies.

The argument is the session's resource name (see kubeoc session ls).

Examples:
  kubeoc session delete my-session -n production`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			token, err := kubeconfigTokenForServer()
			if err != nil {
				return err
			}
			return runSessionDelete(cmd.Context(), resolveNamespace(namespace), args[0], server, token, cmd.OutOrStdout())
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Session namespace (defaults to current kubeconfig context)")
	cmd.Flags().StringVar(&server, "server", "", "kubeadp server URL (defaults to KUBEADP_SERVER_URL or the in-cluster service)")
	return cmd
}

func runSessionDelete(ctx context.Context, namespace, name, serverURL, token string, out io.Writer) error {
	base, err := sessionServerBase(ctx, namespace, serverURL)
	if err != nil {
		return err
	}

	resp, err := sessionServerRequest(ctx, http.MethodDelete,
		fmt.Sprintf("%s/api/v1/namespaces/%s/agentsessions/%s", base, namespace, name),
		nil, token)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("failed to read session delete response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("failed to delete session %q: %s", name, sessionServerErrorText(resp.StatusCode, respBody))
	}
	fmt.Fprintf(out, "Session %q deleted.\n", name)
	return nil
}

// sessionServerBase resolves the dashboard server base URL for session apply
// and delete: the --server flag, then KUBEADP_SERVER_URL, then the in-cluster
// service URL (reading the cluster domain from KubeadpConfig when available).
func sessionServerBase(ctx context.Context, namespace, serverURL string) (string, error) {
	if serverURL == "" {
		serverURL = os.Getenv("KUBEADP_SERVER_URL")
	}
	if serverURL == "" {
		var err error
		serverURL, err = defaultServerURL(ctx, namespace)
		if err != nil {
			return "", err
		}
	}
	return strings.TrimRight(serverURL, "/"), nil
}

// sessionServerRequest performs an HTTP request against the dashboard server
// with the caller's kubeconfig bearer token.
func sessionServerRequest(ctx context.Context, method, endpoint string, body []byte, token string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, fmt.Errorf("failed to build session request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("session request failed (is the kubeadp server reachable? set KUBEADP_SERVER_URL to override): %w", err)
	}
	return resp, nil
}

// sessionServerErrorText renders a server error body (the dashboard's
// {error, message} envelope or raw text) for a non-2xx response.
func sessionServerErrorText(status int, body []byte) string {
	var env struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err == nil && env.Error != "" {
		text := env.Error
		if env.Message != "" {
			text += ": " + env.Message
		}
		return fmt.Sprintf("HTTP %d: %s", status, text)
	}
	return fmt.Sprintf("HTTP %d: %s", status, strings.TrimSpace(string(body)))
}

// workerClientForSession resolves the worker API client for a session: the
// session's Agent status URL plus the token from the Agent's kubeadp Secret
// (the group's shared Secret when the Agent has a peerGroup).
func workerClientForSession(ctx context.Context, k8sClient client.Client, namespace, name string) (*kubeadp.Client, error) {
	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		return nil, err
	}
	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: session.Spec.AgentRef.Name}, &agent); err != nil {
		return nil, err
	}
	if agent.Status.URL == "" {
		return nil, fmt.Errorf("agent %q has no server URL in status", agent.Name)
	}
	var token string
	var secret corev1.Secret
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: controller.KubeadpSecretNameFor(&agent)}, &secret); err == nil {
		if tok, ok := secret.Data[controller.KubeadpAPITokenKey]; ok {
			token = strings.TrimSpace(string(tok))
		}
	}
	return kubeadp.New(agent.Status.URL, token)
}

func newSessionAttachCmd() *cobra.Command {
	var (
		namespace string
		rw        bool
		server    string
	)

	cmd := &cobra.Command{
		Use:   "attach <session-name>",
		Short: "Attach a terminal to an orchestrator agent session",
		Long: `Attach a terminal to an AgentSession running on an orchestrator agent.

The connection goes through the kubeadp server (dashboard) attach endpoint,
which proxies the session's live terminal stream: the server first replays
the session's output ring, then streams live output.

By default the attach is read-only. Use --rw to send keystrokes back to the
session (requires the agentsessions/terminal update permission).

Detach with Ctrl-] (or Ctrl-C).

Server URL resolution (in priority order):
  1. --server flag
  2. KUBEADP_SERVER_URL environment variable
  3. In-cluster service URL http://kubeadp-server.<ns>.svc.<domain>:2746
     (only resolvable from inside the cluster, or behind a service
     port-forward)

Authentication uses your kubeconfig bearer token.

Examples:
  kubeoc session attach my-session -n test
  kubeoc session attach my-session -n test --rw
  kubeoc session attach my-session --server https://kubeadp.example.com`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSessionAttach(cmd.Context(), resolveNamespace(namespace), args[0], server, rw)
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Session namespace (defaults to current kubeconfig context)")
	cmd.Flags().BoolVar(&rw, "rw", false, "Attach read-write: send keystrokes to the session")
	cmd.Flags().StringVar(&server, "server", "", "kubeadp server URL (defaults to KUBEADP_SERVER_URL or the in-cluster service)")
	return cmd
}

func runSessionAttach(ctx context.Context, namespace, sessionName, serverURL string, rw bool) error {
	cfg, err := getKubeConfig()
	if err != nil {
		return fmt.Errorf("cannot connect to cluster: %w", err)
	}

	k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	// Validate the session exists up front and learn its agent for the
	// connection heartbeat (prevents standby auto-suspend mid-attach).
	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, types.NamespacedName{
		Name:      sessionName,
		Namespace: namespace,
	}, &session); err != nil {
		return fmt.Errorf("session %q not found in namespace %q: %w", sessionName, namespace, err)
	}
	agentName := session.Spec.AgentRef.Name

	if serverURL == "" {
		serverURL = os.Getenv("KUBEADP_SERVER_URL")
	}
	if serverURL == "" {
		serverURL, err = defaultServerURL(ctx, namespace)
		if err != nil {
			return err
		}
	}

	wsURL, err := sessionTerminalWSURL(serverURL, namespace, sessionName, rw)
	if err != nil {
		return err
	}

	mode := "read-only"
	if rw {
		mode = "read-write"
	}
	fmt.Fprintf(os.Stderr, "Attaching to session %s/%s on agent %s (%s)...\n", namespace, sessionName, agentName, mode)

	// Cancel on SIGINT/SIGTERM so the connection and deferred terminal restore
	// run cleanly.
	sessionCtx, stopSignals := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	heartbeatCancel := startSessionHeartbeat(sessionCtx, k8sClient, namespace, agentName)
	defer heartbeatCancel()

	code, err := attachSessionWS(sessionCtx, wsURL, kubeconfigBearerToken(cfg), rw,
		os.Stdin, os.Stdout, os.Stderr, int(os.Stdin.Fd()))
	if sessionCtx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if code != websocket.CloseNormalClosure {
		return fmt.Errorf("session closed unexpectedly (code %d)", code)
	}
	fmt.Fprintln(os.Stderr, "Session detached.")
	return nil
}

// startSessionHeartbeat keeps the session's orchestrator agent from being
// auto-suspended while the terminal is attached. Returns a cancel function.
func startSessionHeartbeat(ctx context.Context, k8sClient client.Client, namespace, agentName string) context.CancelFunc {
	if agentName == "" {
		return func() {}
	}

	heartbeatCtx, cancel := context.WithCancel(ctx)
	var warnOnce sync.Once
	go controller.RunConnectionHeartbeat(heartbeatCtx, k8sClient, namespace, agentName, func(err error) {
		warnOnce.Do(func() {
			fmt.Fprintf(os.Stderr, "Warning: connection heartbeat failed: %v\n", err)
		})
	})
	return cancel
}

// defaultServerURL builds the in-cluster dashboard server URL, reading the
// cluster domain from the cluster-scoped KubeadpConfig when available.
func defaultServerURL(ctx context.Context, namespace string) (string, error) {
	cfg, err := getKubeConfig()
	if err != nil {
		return "", fmt.Errorf("cannot connect to cluster: %w", err)
	}

	k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return "", fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	domain := "cluster.local"
	var config kubeadpv1alpha1.KubeadpConfig
	if err := k8sClient.Get(ctx, types.NamespacedName{Name: "cluster"}, &config); err == nil && config.Spec.ClusterDomain != "" {
		domain = config.Spec.ClusterDomain
	}

	serverNS := os.Getenv("KUBEADP_SERVER_NAMESPACE")
	if serverNS == "" {
		serverNS = "kubeadp-system"
	}
	return fmt.Sprintf("http://kubeadp-server.%s.svc.%s:%d", serverNS, domain, kubeadpServerPort), nil
}

// sessionTerminalWSURL converts a dashboard server URL into the WebSocket URL
// of the session terminal attach route.
func sessionTerminalWSURL(serverURL, namespace, sessionName string, rw bool) (string, error) {
	u, err := url.Parse(strings.TrimRight(serverURL, "/"))
	if err != nil {
		return "", fmt.Errorf("invalid server URL %q: %w", serverURL, err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported server URL scheme %q (expected http or https)", u.Scheme)
	}
	mode := "ro"
	if rw {
		mode = "rw"
	}
	u.Path += fmt.Sprintf("/api/v1/namespaces/%s/agentsessions/%s/terminal", namespace, sessionName)
	u.RawQuery = "mode=" + mode
	return u.String(), nil
}

// kubeconfigTokenForServer loads the kubeconfig and returns its bearer token
// (or empty when the config has none), for REST calls to the kubeadp server.
func kubeconfigTokenForServer() (string, error) {
	cfg, err := getKubeConfig()
	if err != nil {
		return "", fmt.Errorf("cannot connect to cluster: %w", err)
	}
	return kubeconfigBearerToken(cfg), nil
}

// kubeconfigBearerToken extracts a bearer token from a rest.Config (inline
// token, token file, or nothing).
func kubeconfigBearerToken(cfg *rest.Config) string {
	if cfg == nil {
		return ""
	}
	if cfg.BearerToken != "" {
		return cfg.BearerToken
	}
	if cfg.BearerTokenFile != "" {
		data, err := os.ReadFile(cfg.BearerTokenFile)
		if err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	return ""
}

// sessionStateFrame is the server-pushed session status frame.
type sessionStateFrame struct {
	Type           string `json:"type"`
	Status         string `json:"status"`
	PID            *int   `json:"pid,omitempty"`
	RestartCount   *int   `json:"restart_count,omitempty"`
	LastExitReason string `json:"last_exit_reason,omitempty"`
	UptimeSecs     *int64 `json:"uptime_secs,omitempty"`
}

type sessionErrorFrame struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

type sessionResizeMessage struct {
	Type string `json:"type"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// sessionFrameObserver consumes session terminal frames.
type sessionFrameObserver interface {
	onBinaryOutput(data []byte)
	onState(state sessionStateFrame)
	onErrorFrame(code, message string)
}

// dispatchSessionFrame routes a TEXT frame to the observer based on its type.
// Non-JSON or unknown frame types are ignored.
func dispatchSessionFrame(data []byte, obs sessionFrameObserver) {
	var header struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Type == "" {
		return
	}
	switch header.Type {
	case "state":
		var state sessionStateFrame
		if err := json.Unmarshal(data, &state); err == nil {
			obs.onState(state)
		}
	case "error":
		var ef sessionErrorFrame
		if err := json.Unmarshal(data, &ef); err == nil {
			obs.onErrorFrame(ef.Code, ef.Message)
		}
	}
}

// stdoutSessionObserver renders frames to a terminal: binary output to stdout,
// state and error frames to stderr.
type stdoutSessionObserver struct {
	out    io.Writer
	errOut io.Writer
}

func (o *stdoutSessionObserver) onBinaryOutput(data []byte) {
	_, _ = o.out.Write(data)
}

func (o *stdoutSessionObserver) onState(s sessionStateFrame) {
	parts := []string{s.Status}
	if s.PID != nil {
		parts = append(parts, fmt.Sprintf("pid %d", *s.PID))
	}
	if s.RestartCount != nil {
		parts = append(parts, fmt.Sprintf("restarts %d", *s.RestartCount))
	}
	if s.UptimeSecs != nil {
		parts = append(parts, fmt.Sprintf("uptime %ds", *s.UptimeSecs))
	}
	if s.LastExitReason != "" {
		parts = append(parts, "last exit: "+s.LastExitReason)
	}
	fmt.Fprintf(o.errOut, "[state] %s\n", strings.Join(parts, ", "))
}

func (o *stdoutSessionObserver) onErrorFrame(code, message string) {
	if message != "" {
		fmt.Fprintf(o.errOut, "[error] %s: %s\n", code, message)
	} else {
		fmt.Fprintf(o.errOut, "[error] %s\n", code)
	}
}

func sessionJSON(v interface{}) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		return []byte(`{}`)
	}
	return data
}

// attachSessionWS dials the session terminal WebSocket and pumps frames until
// the connection closes. It returns the server close code (or 0 when the
// connection could not be established or errored).
func attachSessionWS(ctx context.Context, wsURL, token string, rw bool, stdin io.Reader, stdout, stderr io.Writer, ttyFd int) (int, error) {
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}

	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, wsURL, hdr)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			resp.Body.Close()
			return 0, fmt.Errorf("attach failed (%s): %s", resp.Status, strings.TrimSpace(string(body)))
		}
		return 0, fmt.Errorf("attach failed: %w", err)
	}

	var writeMu sync.Mutex
	closed := make(chan struct{})
	var closeOnce sync.Once
	finalClose := func() {
		closeOnce.Do(func() {
			writeMu.Lock()
			_ = conn.Close()
			writeMu.Unlock()
			close(closed)
		})
	}
	defer finalClose()

	send := func(msgType int, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteMessage(msgType, payload)
	}

	// Close the connection when the session context is cancelled so the read
	// loop below unblocks. The watcher exits as soon as the connection is
	// closed by any path, so it does not outlive the attach.
	go func() {
		select {
		case <-ctx.Done():
			finalClose()
		case <-closed:
		}
	}()

	// Send the initial terminal size and forward window resize events for TTY
	// attaches.
	if ttyFd >= 0 && term.IsTerminal(ttyFd) {
		if cols, rows, err := term.GetSize(ttyFd); err == nil {
			msg := sessionResizeMessage{Type: "resize", Cols: uint16(cols), Rows: uint16(rows)}
			if err := send(websocket.TextMessage, sessionJSON(msg)); err != nil {
				return 0, fmt.Errorf("failed to send initial resize: %w", err)
			}
		}
		winch := make(chan os.Signal, 1)
		signal.Notify(winch, syscall.SIGWINCH)
		defer signal.Stop(winch)
		go func() {
			for {
				select {
				case <-winch:
					cols, rows, err := term.GetSize(ttyFd)
					if err != nil {
						return
					}
					msg := sessionResizeMessage{Type: "resize", Cols: uint16(cols), Rows: uint16(rows)}
					_ = send(websocket.TextMessage, sessionJSON(msg))
				case <-ctx.Done():
					return
				case <-closed:
					return
				}
			}
		}()
	}

	// Switch to raw mode for TTY read-write attaches so keystrokes reach the
	// session unbuffered.
	var rawState *term.State
	if rw && ttyFd >= 0 && term.IsTerminal(ttyFd) {
		rawState, err = term.MakeRaw(ttyFd)
		if err != nil {
			return 0, fmt.Errorf("failed to switch terminal to raw mode: %w", err)
		}
		defer func() { _ = term.Restore(ttyFd, rawState) }()
	}

	// Pump stdin into the session as binary input frames when read-write.
	var inputDone chan struct{}
	if rw && stdin != nil {
		inputDone = make(chan struct{})
		defer close(inputDone)
		go func() {
			buf := make([]byte, 1)
			for {
				select {
				case <-inputDone:
					return
				default:
				}
				n, rerr := stdin.Read(buf)
				for i := 0; i < n; i++ {
					select {
					case <-inputDone:
						return
					default:
					}
					if buf[i] == sessionDetachKey && rawState != nil {
						// Ctrl-] detaches: send a normal close and stop.
						_ = send(websocket.CloseMessage,
							websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
						return
					}
					_ = send(websocket.BinaryMessage, buf[i:i+1])
				}
				if rerr != nil {
					return
				}
			}
		}()
	}

	obs := &stdoutSessionObserver{out: stdout, errOut: stderr}
	var closeCode int
	for {
		msgType, data, rerr := conn.ReadMessage()
		if rerr != nil {
			if ctx.Err() != nil {
				return websocket.CloseNormalClosure, nil
			}
			var closeErr *websocket.CloseError
			if errors.As(rerr, &closeErr) {
				closeCode = closeErr.Code
				break
			}
			return 0, fmt.Errorf("session connection failed: %w", rerr)
		}
		switch msgType {
		case websocket.BinaryMessage:
			obs.onBinaryOutput(data)
		case websocket.TextMessage:
			dispatchSessionFrame(data, obs)
		}
	}
	return closeCode, nil
}
