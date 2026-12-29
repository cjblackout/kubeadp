// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

var preflightScheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(preflightScheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(preflightScheme))
	utilruntime.Must(kubeadpv1alpha1.AddToScheme(preflightScheme))

	rootCmd.AddCommand(preflightCmd)
}

var preflightCmd = &cobra.Command{
	Use:   "preflight",
	Short: "Run pre-install/pre-upgrade checks for kubeadp",
	Long: `Verify that kubeadp CRDs are present and current and that all existing
Agents specify a valid spec.teamRef pointing to an existing Team.
On a fresh install where no kubeadp CRDs exist yet, preflight succeeds.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		logger := initLogger("preflight")
		cfg, err := ctrl.GetConfig()
		if err != nil {
			initFail(logger, "load the kubeconfig", err)
		}
		c, err := client.New(cfg, client.Options{Scheme: preflightScheme})
		if err != nil {
			initFail(logger, "create the kubernetes client", err)
		}
		if err := runPreflight(cmd.Context(), c, logger); err != nil {
			initFail(logger, "run the preflight checks", err)
		}
		return nil
	},
}

var requiredNewCRDs = []string{
	"teams.kubeadp.io",
	"a2apolicies.kubeadp.io",
}

func runPreflight(ctx context.Context, c client.Client, logger logr.Logger) error {
	var agentsCRD apiextensionsv1.CustomResourceDefinition
	err := c.Get(ctx, client.ObjectKey{Name: "agents.kubeadp.io"}, &agentsCRD)
	if apierrors.IsNotFound(err) {
		logging.Log(logger, logging.LevelInfo, "the agents.kubeadp.io CRD is not installed (fresh install) — OK", nil)
		return nil
	}
	if err != nil {
		return fmt.Errorf("check agents.kubeadp.io CRD: %w", err)
	}

	var crdIssues []string
	for _, name := range requiredNewCRDs {
		var crd apiextensionsv1.CustomResourceDefinition
		if err := c.Get(ctx, client.ObjectKey{Name: name}, &crd); err != nil {
			if apierrors.IsNotFound(err) {
				crdIssues = append(crdIssues, fmt.Sprintf("missing CRD %q", name))
			} else {
				return fmt.Errorf("check CRD %s: %w", name, err)
			}
		}
	}

	if !crdHasTeamRef(&agentsCRD) {
		crdIssues = append(crdIssues, `CRD "agents.kubeadp.io" is outdated (missing spec.teamRef); apply the 2026.12.1 CRDs first`)
	}

	if len(crdIssues) > 0 {
		return fmt.Errorf("preflight CRD check failed:\n  - %s", strings.Join(crdIssues, "\n  - "))
	}

	var agents kubeadpv1alpha1.AgentList
	if err := c.List(ctx, &agents); err != nil {
		return fmt.Errorf("list Agents: %w", err)
	}

	var agentIssues []string
	for i := range agents.Items {
		ag := &agents.Items[i]
		if ag.Spec.TeamRef == nil || strings.TrimSpace(ag.Spec.TeamRef.Name) == "" {
			agentIssues = append(agentIssues, fmt.Sprintf("%s/%s: missing spec.teamRef", ag.Namespace, ag.Name))
			continue
		}
		var team kubeadpv1alpha1.Team
		err := c.Get(ctx, client.ObjectKey{Namespace: ag.Namespace, Name: ag.Spec.TeamRef.Name}, &team)
		if apierrors.IsNotFound(err) {
			agentIssues = append(agentIssues, fmt.Sprintf("%s/%s: references missing Team %q", ag.Namespace, ag.Name, ag.Spec.TeamRef.Name))
		} else if err != nil {
			return fmt.Errorf("get Team %s/%s: %w", ag.Namespace, ag.Spec.TeamRef.Name, err)
		}
	}

	if len(agentIssues) > 0 {
		return fmt.Errorf("preflight Agent check failed:\n  - %s", strings.Join(agentIssues, "\n  - "))
	}

	logging.Log(logger, logging.LevelInfo, "the agents are verified and the CRDs are current — OK", nil, logging.Int("agents", len(agents.Items)))
	return nil
}

func crdHasTeamRef(crd *apiextensionsv1.CustomResourceDefinition) bool {
	for _, v := range crd.Spec.Versions {
		if !v.Served || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		specProp, ok := v.Schema.OpenAPIV3Schema.Properties["spec"]
		if !ok {
			continue
		}
		if _, ok := specProp.Properties["teamRef"]; ok {
			return true
		}
	}
	return false
}
