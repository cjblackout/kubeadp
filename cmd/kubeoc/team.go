// Copyright Contributors to the kubeadp project

package main

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/teams"
)

func init() {
	rootCmd.AddCommand(newTeamCmd())
}

func newTeamCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "team",
		Short: "Inspect agent teams (peer groups)",
		Long: `Teams are the Agents of a namespace that share the same spec.peerGroup:
they authenticate under one shared Secret and an orchestrator Agent can
start jobs on the worker Agents of its group. Teams are computed from the
namespace's Agents, AgentSessions and Jobs; they are not a CRD.

Examples:
  kubeoc team ls -n production
  kubeoc team describe my-team -n production
  kubeoc team ls -n production -o json`,
	}
	cmd.AddCommand(newTeamLsCmd())
	cmd.AddCommand(newTeamDescribeCmd())
	return cmd
}

// getK8sClient returns a controller-runtime client for the cluster.
func getK8sClient() (client.Client, error) {
	cfg, err := getKubeConfig()
	if err != nil {
		return nil, fmt.Errorf("cannot connect to cluster: %w", err)
	}
	return client.New(cfg, client.Options{Scheme: scheme})
}

func newTeamLsCmd() *cobra.Command {
	var (
		namespace string
		output    string
	)

	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List teams in a namespace",
		RunE: func(cmd *cobra.Command, args []string) error {
			ns := resolveNamespace(namespace)
			k8sClient, err := getK8sClient()
			if err != nil {
				return err
			}

			teamList, err := teams.LoadAll(cmd.Context(), k8sClient, ns)
			if err != nil {
				return fmt.Errorf("failed to list teams: %w", err)
			}

			if handled, err := outputFormat(output, teamList); handled {
				return err
			}

			if len(teamList) == 0 {
				fmt.Printf("No teams found in namespace %q\n", ns)
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "GROUP\tMEMBERS\tSTATUS\tRUNNING\tQUEUED\tADOPTED")
			for _, t := range teamList {
				status := "Valid"
				if !t.Valid {
					status = "Not Ready"
				}
				_, _ = fmt.Fprintf(w, "%s\t%d\t%s\t%d\t%d\t%d\n",
					t.Group, len(t.Members), status, t.Jobs.Running, t.Jobs.Queued, t.Jobs.Adopted)
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace to list teams in (default: current context namespace)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

func newTeamDescribeCmd() *cobra.Command {
	var (
		namespace string
		output    string
	)

	cmd := &cobra.Command{
		Use:   "describe <group>",
		Short: "Describe a team in a namespace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ns := resolveNamespace(namespace)
			k8sClient, err := getK8sClient()
			if err != nil {
				return err
			}

			team, err := teams.Load(cmd.Context(), k8sClient, ns, args[0])
			if err != nil {
				return fmt.Errorf("failed to describe team %q: %w", args[0], err)
			}

			if handled, err := outputFormat(output, team); handled {
				return err
			}

			fmt.Printf("Team:      %s\n", team.Group)
			fmt.Printf("Namespace: %s\n", ns)
			fmt.Printf("Secret:    %s\n", team.SecretName)
			fmt.Printf("Status:    %s\n", conditionStatus(team.Conditions))

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "\nMEMBER\tROLE\tREADY\tSUSPENDED\tACTIVE JOBS")
			for _, m := range team.Members {
				ready := "yes"
				if !m.Ready {
					ready = "no"
				}
				suspended := "no"
				if m.Suspended {
					suspended = "yes"
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\n",
					m.Name, m.Role, ready, suspended, m.ActiveJobs)
				for _, s := range m.Sessions {
					_, _ = fmt.Fprintf(w, "  \u2192 session %s\t%s\t\t\t%s\n",
						s.Name, s.Phase, sessionJobNames(s.Jobs))
					for _, j := range s.Jobs {
						_, _ = fmt.Fprintf(w, "    \u2192 job %s\t%s\n", j.Name, j.State)
					}
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}

			fmt.Printf("\nJobs: running=%d queued=%d adopted=%d\n",
				team.Jobs.Running, team.Jobs.Queued, team.Jobs.Adopted)
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace of the team (default: current context namespace)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

// conditionStatus renders the first team condition as a short status line.
func conditionStatus(conditions []teams.Condition) string {
	if len(conditions) == 0 {
		return "Unknown"
	}
	c := conditions[0]
	switch c.Status {
	case "True":
		return "Valid (" + c.Reason + ")"
	case "False":
		return "Not Ready (" + c.Reason + ")"
	default:
		return "Unknown"
	}
}

// sessionJobNames renders the job list of a session as "name, name".
func sessionJobNames(jobs []teams.JobInfo) string {
	names := make([]string, 0, len(jobs))
	for _, j := range jobs {
		names = append(names, j.Name)
	}
	return strings.Join(names, ", ")
}
