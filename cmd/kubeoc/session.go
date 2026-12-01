// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	kubeadp "github.com/cjblackout/kubeadp/internal/kubeadp"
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
URL plus the token from its kubeadp Secret).

Examples:
  kubeoc session ls -n production
  kubeoc session get my-session -n production
  kubeoc session start my-session -n production
  kubeoc session logs my-session -n production --tail 100`,
	}
	cmd.AddCommand(newSessionLsCmd())
	cmd.AddCommand(newSessionGetCmd())
	cmd.AddCommand(newSessionStartCmd())
	cmd.AddCommand(newSessionStopCmd())
	cmd.AddCommand(newSessionRestartCmd())
	cmd.AddCommand(newSessionLogsCmd())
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
					uptime = fmt.Sprintf("%.0fs", s.Status.UptimeSecs)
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
				uptime = fmt.Sprintf("%.0fs", s.Status.UptimeSecs)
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
