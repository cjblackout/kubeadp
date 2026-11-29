// Copyright Contributors to the KubeOpenCode project

package main

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func init() {
	rootCmd.AddCommand(newCronJobCmd())
}

func newCronJobCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "cronjob",
		Aliases: []string{"ct"},
		Short:   "Manage CronJobs",
	}
	cmd.AddCommand(newCronJobTriggerCmd())
	cmd.AddCommand(newCronJobSuspendCmd())
	cmd.AddCommand(newCronJobResumeCmd())
	return cmd
}

func newCronJobTriggerCmd() *cobra.Command {
	var namespace string

	cmd := &cobra.Command{
		Use:   "trigger <cronjob-name>",
		Short: "Manually trigger a CronJob to create a Job immediately",
		Long: `Trigger a CronJob by adding the kubeopencode.io/trigger=true annotation.
The controller will create a new Job immediately regardless of the schedule.

Examples:
  kubeoc cronjob trigger daily-vuln-scan -n test
  kubeoc ct trigger my-cronjob -n production`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]

			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var cronJob kubeopenv1alpha1.CronJob
			if err := k8sClient.Get(cmd.Context(), types.NamespacedName{
				Name:      name,
				Namespace: namespace,
			}, &cronJob); err != nil {
				return fmt.Errorf("CronJob %q not found in namespace %q: %w", name, namespace, err)
			}

			patch := client.MergeFrom(cronJob.DeepCopy())
			if cronJob.Annotations == nil {
				cronJob.Annotations = make(map[string]string)
			}
			cronJob.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation] = "true"

			if err := k8sClient.Patch(cmd.Context(), &cronJob, patch); err != nil {
				return fmt.Errorf("failed to trigger CronJob %q: %w", name, err)
			}

			fmt.Printf("CronJob %s/%s triggered\n", namespace, name)
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "CronJob namespace")
	return cmd
}

func newCronJobSuspendCmd() *cobra.Command {
	var namespace string

	cmd := &cobra.Command{
		Use:   "suspend <cronjob-name>",
		Short: "Suspend a CronJob (pause scheduling)",
		Long: `Suspend a CronJob to stop creating new Jobs on schedule.
Existing running Jobs are not affected.

Examples:
  kubeoc cronjob suspend daily-vuln-scan -n test
  kubeoc ct suspend my-cronjob`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setCronJobSuspend(cmd, args[0], namespace, true)
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "CronJob namespace")
	return cmd
}

func newCronJobResumeCmd() *cobra.Command {
	var namespace string

	cmd := &cobra.Command{
		Use:   "resume <cronjob-name>",
		Short: "Resume a suspended CronJob",
		Long: `Resume a suspended CronJob to restart scheduling.

Examples:
  kubeoc cronjob resume daily-vuln-scan -n test
  kubeoc ct resume my-cronjob`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return setCronJobSuspend(cmd, args[0], namespace, false)
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "CronJob namespace")
	return cmd
}

func setCronJobSuspend(cmd *cobra.Command, name, namespace string, suspend bool) error {
	cfg, err := getKubeConfig()
	if err != nil {
		return fmt.Errorf("cannot connect to cluster: %w", err)
	}

	k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	var cronJob kubeopenv1alpha1.CronJob
	if err := k8sClient.Get(cmd.Context(), types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	}, &cronJob); err != nil {
		return fmt.Errorf("CronJob %q not found in namespace %q: %w", name, namespace, err)
	}

	cronJob.Spec.Suspend = &suspend
	if err := k8sClient.Update(cmd.Context(), &cronJob); err != nil {
		return fmt.Errorf("failed to update CronJob %q: %w", name, err)
	}

	action := "suspended"
	if !suspend {
		action = "resumed"
	}
	fmt.Printf("CronJob %s/%s %s\n", namespace, name, action)
	return nil
}

// newGetCronJobsCmd creates the "get cronjobs" subcommand.
func newGetCronJobsCmd() *cobra.Command {
	var (
		namespace string
		wide      bool
		output    string
	)

	cmd := &cobra.Command{
		Use:     "cronjobs",
		Aliases: []string{"ct"},
		Short:   "List CronJobs",
		Long: `List CronJobs across all namespaces (or a specific namespace with -n).

Use --wide to show additional columns (timezone, concurrency policy, max retained).
Use -o json or -o yaml to output in structured format.

Examples:
  kubeoc get cronjobs
  kubeoc get ct -n production
  kubeoc get cronjobs --wide
  kubeoc get cronjobs -o yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var cronJobs kubeopenv1alpha1.CronJobList
			listOpts := []client.ListOption{}
			if namespace != "" {
				listOpts = append(listOpts, client.InNamespace(namespace))
			}

			if err := k8sClient.List(cmd.Context(), &cronJobs, listOpts...); err != nil {
				return fmt.Errorf("failed to list CronJobs: %w", err)
			}

			// Handle structured output formats
			if handled, err := outputFormat(output, cronJobs); handled {
				return err
			}

			if len(cronJobs.Items) == 0 {
				if namespace != "" {
					fmt.Printf("No CronJobs found in namespace %q\n", namespace)
				} else {
					fmt.Println("No CronJobs found")
				}
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			if wide {
				_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tSCHEDULE\tSUSPEND\tACTIVE\tLAST SCHEDULE\tTZ\tPOLICY\tMAX\tAGE")
			} else {
				_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tSCHEDULE\tSUSPEND\tACTIVE\tLAST SCHEDULE\tAGE")
			}

			for _, ct := range cronJobs.Items {
				suspend := "False"
				if ct.Spec.Suspend != nil && *ct.Spec.Suspend {
					suspend = "True"
				}

				lastSchedule := "<none>"
				if ct.Status.LastScheduleTime != nil {
					lastSchedule = formatAge(ct.Status.LastScheduleTime.Time)
				}

				age := formatAge(ct.CreationTimestamp.Time)

				if wide {
					tz := "UTC"
					if ct.Spec.TimeZone != nil {
						tz = *ct.Spec.TimeZone
					}
					policy := string(ct.Spec.ConcurrencyPolicy)
					maxRetained := int32(10)
					if ct.Spec.MaxRetainedJobs != nil {
						maxRetained = *ct.Spec.MaxRetainedJobs
					}
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\t%d\t%s\n",
						ct.Namespace, ct.Name, ct.Spec.Schedule, suspend,
						ct.Status.Active, lastSchedule, tz, policy, maxRetained, age)
				} else {
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
						ct.Namespace, ct.Name, ct.Spec.Schedule, suspend,
						ct.Status.Active, lastSchedule, age)
				}
			}

			_ = w.Flush()
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Filter by namespace (default: all namespaces)")
	cmd.Flags().BoolVar(&wide, "wide", false, "Show additional columns (timezone, policy, max retained)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}
