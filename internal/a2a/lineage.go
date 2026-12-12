// Copyright Contributors to the kubeadp project

package a2a

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// ReconcileLineagePolicy ensures the operator-managed A2APolicy for a lineage
// root (an AgentSession or a user-created root Job) exists, matches the
// expected rules, and is owned by the root object so it is garbage collected
// when the root is deleted.
func ReconcileLineagePolicy(
	ctx context.Context,
	c client.Client,
	scheme *runtime.Scheme,
	owner client.Object,
	rootUID string,
) error {
	if rootUID == "" || owner == nil {
		return nil
	}
	lineageSel := &kubeadpv1alpha1.A2APrincipalSelector{
		Labels: map[string]string{LabelLineage: rootUID},
	}
	rules := []kubeadpv1alpha1.A2APolicyRule{
		{
			Name:   "lineage-mesh",
			Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
			From:   lineageSel,
			To:     lineageSel,
			Actions: []kubeadpv1alpha1.A2APolicyAction{
				"send",
				"reply",
				"read-task",
				"list",
			},
		},
		{
			Name:   "lineage-root-control",
			Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
			From:   lineageSel,
			To:     lineageSel,
			When:   fmt.Sprintf("sender.name == %q", owner.GetName()),
			Actions: []kubeadpv1alpha1.A2APolicyAction{
				"jobs:control",
			},
		},
	}

	desired := &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "lineage-" + rootUID,
			Namespace: owner.GetNamespace(),
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, c, desired, func() error {
		if desired.Labels == nil {
			desired.Labels = make(map[string]string)
		}
		desired.Labels[LabelManaged] = "true"
		desired.Labels[LabelLineage] = rootUID
		desired.Spec.Rules = rules
		return controllerutil.SetControllerReference(owner, desired, scheme)
	})
	return err
}
