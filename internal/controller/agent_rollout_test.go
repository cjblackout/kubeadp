// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/utils/ptr"
)

// An Agent is only ready when its Deployment has fully rolled out the current spec: serving from an old
// pod while a new one starts (or before the change is observed) is not ready.
func TestDeploymentRolledOut(t *testing.T) {
	mk := func(gen, observed int64, replicas *int32, st appsv1.DeploymentStatus) *appsv1.Deployment {
		d := &appsv1.Deployment{Spec: appsv1.DeploymentSpec{Replicas: replicas}, Status: st}
		d.Generation = gen
		d.Status.ObservedGeneration = observed
		return d
	}
	cases := []struct {
		name string
		d    *appsv1.Deployment
		want bool
	}{
		{"steady state", mk(2, 2, ptr.To(int32(1)), appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}), true},
		{"default replicas is one", mk(1, 1, nil, appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}), true},
		{"spec change not yet observed (old pod still ready)", mk(3, 2, ptr.To(int32(1)), appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}), false},
		{"rolling: old pod ready, new pod starting", mk(3, 3, ptr.To(int32(1)), appsv1.DeploymentStatus{Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}), false},
		{"recreate: old pod gone, new one not ready", mk(3, 3, ptr.To(int32(1)), appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 0}), false},
		{"old replica left after the new one is ready", mk(3, 3, ptr.To(int32(1)), appsv1.DeploymentStatus{Replicas: 2, UpdatedReplicas: 1, ReadyReplicas: 2, AvailableReplicas: 2}), false},
		{"scaled to zero", mk(1, 1, ptr.To(int32(0)), appsv1.DeploymentStatus{}), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deploymentRolledOut(tc.d); got != tc.want {
				t.Fatalf("deploymentRolledOut = %v, want %v", got, tc.want)
			}
		})
	}
}
