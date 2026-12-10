// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func init() {
	rootCmd.AddCommand(newJobCmd())
}

func newJobCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "job",
		Short: "Manage kubeadp jobs",
	}
	cmd.AddCommand(newJobStopCmd())
	cmd.AddCommand(newJobLogsCmd())
	return cmd
}

func newJobStopCmd() *cobra.Command {
	var namespace string

	cmd := &cobra.Command{
		Use:   "stop <job-name>",
		Short: "Stop a running job",
		Long: `Stop a running Job by setting the kubeadp.io/stop=true annotation.

The controller will gracefully terminate the Job's Pod and mark the Job
as Completed with a Stopped condition.

Examples:
  kubeoc job stop my-job -n test
  kubeoc job stop long-running-job -n production`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			jobName := args[0]
			namespace = resolveNamespace(namespace)

			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var job kubeadpv1alpha1.Job
			if err := k8sClient.Get(cmd.Context(), types.NamespacedName{
				Name:      jobName,
				Namespace: namespace,
			}, &job); err != nil {
				return fmt.Errorf("job %q not found in namespace %q: %w", jobName, namespace, err)
			}

			// Check if already stopped or completed
			phase := job.Status.Phase
			if phase == kubeadpv1alpha1.JobPhaseCompleted || phase == kubeadpv1alpha1.JobPhaseFailed {
				return fmt.Errorf("job %q is already in %s phase", jobName, phase)
			}

			// Set the stop annotation
			if job.Annotations == nil {
				job.Annotations = make(map[string]string)
			}
			job.Annotations["kubeadp.io/stop"] = "true"

			if err := k8sClient.Update(cmd.Context(), &job); err != nil {
				return fmt.Errorf("failed to stop job %q: %w", jobName, err)
			}

			fmt.Printf("Job %s/%s stop requested\n", namespace, jobName)
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Job namespace (defaults to current kubeconfig context)")
	return cmd
}

func newJobLogsCmd() *cobra.Command {
	var (
		namespace string
		container string
		follow    bool
		plane     string
		colorMode string
		verbose   bool
	)

	cmd := &cobra.Command{
		Use:   "logs <job-name>",
		Short: "View logs from a job's pod",
		Long: `Stream or view logs from the Pod associated with a Job.

Examples:
  kubeoc job logs my-job -n test
  kubeoc job logs my-job -n test -f`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			jobName := args[0]
			namespace = resolveNamespace(namespace)

			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var job kubeadpv1alpha1.Job
			if err := k8sClient.Get(cmd.Context(), types.NamespacedName{
				Name:      jobName,
				Namespace: namespace,
			}, &job); err != nil {
				return fmt.Errorf("job %q not found in namespace %q: %w", jobName, namespace, err)
			}

			podName := job.Status.PodName
			if podName == "" {
				return fmt.Errorf("job %q has no associated pod (phase: %s)", jobName, job.Status.Phase)
			}

			clientset, err := kubernetes.NewForConfig(cfg)
			if err != nil {
				return fmt.Errorf("failed to create clientset: %w", err)
			}

			opts := &corev1.PodLogOptions{
				Container: container,
				Follow:    follow,
			}

			req := clientset.CoreV1().Pods(namespace).GetLogs(podName, opts)
			stream, err := req.Stream(cmd.Context())
			if err != nil {
				return fmt.Errorf("failed to stream logs for pod %q: %w", podName, err)
			}
			defer func() { _ = stream.Close() }()

			_, err = io.Copy(os.Stdout, stream)
			if err != nil && !errors.Is(err, context.Canceled) {
				return fmt.Errorf("error reading logs: %w", err)
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Job namespace (defaults to current kubeconfig context)")
	cmd.Flags().StringVarP(&container, "container", "c", "", "Container name (optional, defaults to pod default container)")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Follow log output")
	cmd.Flags().StringVar(&plane, "plane", "data", "Log plane to display (data, control, all)")
	cmd.Flags().StringVar(&colorMode, "color", "auto", "Colorize output (auto, always, never)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Show full tool call input/output")
	return cmd
}

// newGetJobsCmd creates the "get jobs" subcommand.
func newGetJobsCmd() *cobra.Command {
	var (
		namespace string
		wide      bool
		output    string
	)

	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "List jobs",
		Long: `List jobs across all namespaces (or a specific namespace with -n).

Use --wide to show additional columns (pod name).
Use -o json or -o yaml to output in structured format.

Examples:
  kubeoc get jobs
  kubeoc get jobs -n production
  kubeoc get jobs --wide
  kubeoc get jobs -o json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := getKubeConfig()
			if err != nil {
				return fmt.Errorf("cannot connect to cluster: %w", err)
			}

			k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
			if err != nil {
				return fmt.Errorf("failed to create kubernetes client: %w", err)
			}

			var jobs kubeadpv1alpha1.JobList
			listOpts := []client.ListOption{}
			if namespace != "" {
				listOpts = append(listOpts, client.InNamespace(namespace))
			}

			if err := k8sClient.List(cmd.Context(), &jobs, listOpts...); err != nil {
				return fmt.Errorf("failed to list jobs: %w", err)
			}

			// Handle structured output formats
			if handled, err := outputFormat(output, jobs); handled {
				return err
			}

			if len(jobs.Items) == 0 {
				if namespace != "" {
					fmt.Printf("No jobs found in namespace %q\n", namespace)
				} else {
					fmt.Println("No jobs found")
				}
				return nil
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			if wide {
				_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tAGENT\tPHASE\tAGE\tPOD")
			} else {
				_, _ = fmt.Fprintln(w, "NAMESPACE\tNAME\tAGENT\tPHASE\tAGE")
			}

			for _, job := range jobs.Items {
				agent := "-"
				if job.Spec.AgentRef != nil {
					agent = job.Spec.AgentRef.Name
				}

				phase := string(job.Status.Phase)
				if phase == "" {
					phase = "Pending"
				}

				age := formatAge(job.CreationTimestamp.Time)

				if wide {
					pod := job.Status.PodName
					if pod == "" {
						pod = "-"
					}
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
						job.Namespace, job.Name, agent, phase, age, pod)
				} else {
					_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
						job.Namespace, job.Name, agent, phase, age)
				}
			}

			_ = w.Flush()
			return nil
		},
	}

	cmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Filter by namespace (default: all namespaces)")
	cmd.Flags().BoolVar(&wide, "wide", false, "Show additional columns (pod)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output format: json, yaml")
	return cmd
}

// formatAge returns a human-readable age string.
func formatAge(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}
