// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

var predeleteScheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(predeleteScheme))
	utilruntime.Must(kubeadpv1alpha1.AddToScheme(predeleteScheme))

	rootCmd.AddCommand(predeleteCmd)
}

var predeleteCmd = &cobra.Command{
	Use:   "pre-delete",
	Short: "Remove kubeadp operator finalizers before Helm uninstall",
	Long: `Remove operator finalizers (such as kubeadp.io/worker-job) from kubeadp
resources before the controller is deleted so that resource deletion does not hang.
CRDs and custom resources themselves are never deleted.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := ctrl.GetConfig()
		if err != nil {
			return fmt.Errorf("load kubeconfig: %w", err)
		}
		c, err := client.New(cfg, client.Options{Scheme: predeleteScheme})
		if err != nil {
			return fmt.Errorf("create kubernetes client: %w", err)
		}
		return runPreDelete(cmd.Context(), c, os.Stdout)
	},
}

func runPreDelete(ctx context.Context, c client.Client, out io.Writer) error {
	// Every kind whose controller holds a finalizer: Jobs (worker job),
	// AgentSessions and Teams. Without the controller nothing would ever
	// remove them and the resources would hang in Terminating.
	lists := []struct {
		kind string
		list client.ObjectList
	}{
		{"Job", &kubeadpv1alpha1.JobList{}},
		{"AgentSession", &kubeadpv1alpha1.AgentSessionList{}},
		{"Team", &kubeadpv1alpha1.TeamList{}},
	}

	cleaned := 0
	for _, l := range lists {
		if err := c.List(ctx, l.list); err != nil {
			if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
				fmt.Fprintf(out, "pre-delete: %s CRD not found — skipping\n", l.kind)
				continue
			}
			return fmt.Errorf("list %ss: %w", l.kind, err)
		}
		err := meta.EachListItem(l.list, func(o runtime.Object) error {
			obj, ok := o.(client.Object)
			if !ok {
				return nil
			}
			orig := obj.GetFinalizers()
			kept := filterOutKubeadpFinalizers(orig)
			if len(kept) == len(orig) {
				return nil
			}
			patch := client.MergeFrom(obj.DeepCopyObject().(client.Object))
			obj.SetFinalizers(kept)
			if err := c.Patch(ctx, obj, patch); err != nil {
				if apierrors.IsNotFound(err) {
					return nil
				}
				return fmt.Errorf("remove finalizers from %s %s/%s: %w", l.kind, obj.GetNamespace(), obj.GetName(), err)
			}
			cleaned++
			fmt.Fprintf(out, "pre-delete: removed operator finalizers from %s %s/%s\n", l.kind, obj.GetNamespace(), obj.GetName())
			return nil
		})
		if err != nil {
			return err
		}
	}

	if cleaned == 0 {
		fmt.Fprintln(out, "pre-delete: no operator finalizers found — nothing to do")
	}
	return nil
}

func filterOutKubeadpFinalizers(finalizers []string) []string {
	if len(finalizers) == 0 {
		return nil
	}
	var kept []string
	for _, f := range finalizers {
		if f == kubeadpv1alpha1.WorkerJobFinalizer || strings.HasPrefix(f, "kubeadp.io/") {
			continue
		}
		kept = append(kept, f)
	}
	return kept
}
