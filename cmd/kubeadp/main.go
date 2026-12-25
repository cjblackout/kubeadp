// Copyright Contributors to the kubeadp project

// kubeadp is the unified binary for kubeadp, providing both controller
// and infrastructure tool functionality in a single image.
//
// Available commands:
//   - controller:    Start the Kubernetes controller
//   - context-init:  Copy ConfigMap content to workspace
//   - url-fetch:     Fetch content from remote URLs for URL Context
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// Version information set via ldflags at build time.
var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildDate = "unknown"
)

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print version information",
	Run: func(cmd *cobra.Command, args []string) {
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "kubeadp version %s\n", Version)
		fmt.Fprintf(out, "  git commit: %s\n", GitCommit)
		fmt.Fprintf(out, "  build date: %s\n", BuildDate)
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
}

var rootCmd = &cobra.Command{
	Use:   "kubeadp",
	Short: "kubeadp - Kubernetes-native AI job execution",
	Long: `kubeadp is a Kubernetes-native system for executing AI-powered jobs.

This unified binary provides:
  controller     Start the Kubernetes controller
  context-init   Copy ConfigMap content to workspace
  url-fetch      Fetch content from remote URLs for URL Context

Examples:
  # Start the controller
  kubeadp controller --metrics-bind-address=:8080

  # Fetch URL content (used in init containers)
  kubeadp url-fetch`,
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(rootCmd.ErrOrStderr(), "Error: %v\n", err)
		os.Exit(1)
	}
}
