// Copyright Contributors to the kubeadp project

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func init() {
	rootCmd.AddCommand(newGetCmd())
}

func newGetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get",
		Short: "Display kubeadp resources",
	}
	cmd.AddCommand(newGetAgentsCmd())
	cmd.AddCommand(newGetAgentTemplatesCmd())
	cmd.AddCommand(newGetAgentSessionsCmd())
	cmd.AddCommand(newGetJobsCmd())
	cmd.AddCommand(newGetCronJobsCmd())
	cmd.AddCommand(newGetProjectsCmd())
	cmd.AddCommand(newGetRegistriesCmd())
	return cmd
}

func newGetProjectsCmd() *cobra.Command {
	var (
		namespace string
		output    string
	)

	cmd := &cobra.Command{
		Use:     "projects",
		Aliases: []string{"project", "proj"},
		Short:   "List projects",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var list kubeadpv1alpha1.ProjectList
			var opts []client.ListOption
			if namespace != "" {
				opts = append(opts, client.InNamespace(namespace))
			} else {
				opts = append(opts, client.InNamespace(resolveNamespace("")))
			}

			if err := k8sClient.List(cmd.Context(), &list, opts...); err != nil {
				return fmt.Errorf("failed to list projects: %w", err)
			}

			if output == "json" {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(list.Items)
			}
			if output == "yaml" {
				data, err := yaml.Marshal(list.Items)
				if err != nil {
					return err
				}
				fmt.Print(string(data))
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 3, ' ', 0)
			fmt.Fprintln(w, "NAME\tDISPLAY NAME\tREPOS\tAGENTS\tAGE")
			for _, p := range list.Items {
				fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\n",
					p.Name,
					p.Spec.DisplayName,
					len(p.Spec.Repos),
					len(p.Status.Agents),
					formatAge(p.CreationTimestamp.Time),
				)
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace (defaults to current kubeconfig context)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

func newGetAgentSessionsCmd() *cobra.Command {
	var (
		namespace string
		output    string
	)

	cmd := &cobra.Command{
		Use:     "agentsessions",
		Aliases: []string{"agentsession", "sessions", "session"},
		Short:   "List agent sessions",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var list kubeadpv1alpha1.AgentSessionList
			var opts []client.ListOption
			if namespace != "" {
				opts = append(opts, client.InNamespace(namespace))
			}
			if err := k8sClient.List(cmd.Context(), &list, opts...); err != nil {
				return fmt.Errorf("failed to list agent sessions: %w", err)
			}

			if handled, err := outputFormat(output, list.Items); handled {
				return err
			}

			if len(list.Items) == 0 {
				fmt.Println("No agent sessions found.")
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 3, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tAGENT\tPHASE")
			for _, s := range list.Items {
				phase := string(s.Status.Phase)
				if phase == "" {
					phase = "Unknown"
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Namespace, s.Name, s.Spec.AgentRef.Name, phase)
			}
			return w.Flush()
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Filter by namespace (default: all namespaces)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

// outputFormat prints items as JSON or YAML if the output flag is set.
// Returns true if output was handled (caller should return), false if table output should be used.
func outputFormat(output string, items interface{}) (bool, error) {
	switch output {
	case "json":
		data, err := json.MarshalIndent(items, "", "  ")
		if err != nil {
			return true, fmt.Errorf("failed to marshal JSON: %w", err)
		}
		fmt.Println(string(data))
		return true, nil
	case "yaml":
		data, err := yaml.Marshal(items)
		if err != nil {
			return true, fmt.Errorf("failed to marshal YAML: %w", err)
		}
		fmt.Print(string(data))
		return true, nil
	case "":
		return false, nil
	default:
		return true, fmt.Errorf("unknown output format %q (supported: json, yaml)", output)
	}
}

func newGetAgentsCmd() *cobra.Command {
	var (
		namespace string
		wide      bool
		output    string
	)

	cmd := &cobra.Command{
		Use:   "agents",
		Short: "List available agents",
		Long: `List agents across all namespaces (or a specific namespace with -n).

Use --wide to show additional columns (profile, template).
Use -o json or -o yaml to output in structured format.

Examples:
  kubeoc get agents
  kubeoc get agents -n production
  kubeoc get agents --wide
  kubeoc get agents -o json
  kubeoc get agents -o yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var agents kubeadpv1alpha1.AgentList
			listOpts := []client.ListOption{}
			if namespace != "" {
				listOpts = append(listOpts, client.InNamespace(namespace))
			}

			if err := k8sClient.List(cmd.Context(), &agents, listOpts...); err != nil {
				return fmt.Errorf("failed to list agents: %w", err)
			}

			// Handle structured output formats
			if handled, err := outputFormat(output, agents); handled {
				return err
			}

			if len(agents.Items) == 0 {
				if namespace != "" {
					fmt.Printf("No agents found in namespace %q\n", namespace)
				} else {
					fmt.Println("No agents found")
				}
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			if wide {
				_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tSTATUS\tPROFILE\tTEMPLATE")
			} else {
				_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tSTATUS")
			}

			for _, agent := range agents.Items {
				var status string
				switch {
				case agent.Status.Suspended:
					status = "Suspended"
				case agent.Status.Ready:
					status = "Ready"
				default:
					status = "Not Ready"
				}

				if wide {
					profile := agent.Spec.Profile
					if len(profile) > 50 {
						profile = profile[:47] + "..."
					}

					template := "-"
					if agent.Spec.TemplateRef != nil {
						template = agent.Spec.TemplateRef.Name
					}

					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
						agent.Namespace, agent.Name, status, profile, template)
				} else {
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n",
						agent.Namespace, agent.Name, status)
				}
			}

			_ = w.Flush()
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Filter by namespace (default: all namespaces)")
	cmd.Flags().BoolVar(&wide, "wide", false, "Show additional columns (profile, template)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")

	return cmd
}
