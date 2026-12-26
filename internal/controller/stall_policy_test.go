// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestResolveStallPolicyClampsMaxRetries(t *testing.T) {
	cases := []struct {
		name   string
		input  *int32
		expect int32
	}{
		{"nil keeps default", nil, DefaultStallMaxRetries},
		{"negative clamps to zero", ptrInt32(-5), 0},
		{"zero stays zero", ptrInt32(0), 0},
		{"in range unchanged", ptrInt32(3), 3},
		{"at upper bound unchanged", ptrInt32(MaxStallMaxRetries), MaxStallMaxRetries},
		{"above upper bound clamps", ptrInt32(100), MaxStallMaxRetries},
		{"int32 max clamps", ptrInt32(2147483647), MaxStallMaxRetries},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sp *kubeadpv1alpha1.StallPolicy
			if tc.input != nil {
				sp = &kubeadpv1alpha1.StallPolicy{MaxRetries: tc.input}
			}
			res := resolveStallPolicy(sp, nil, nil)
			if res.MaxRetries != tc.expect {
				t.Fatalf("MaxRetries = %d, want %d", res.MaxRetries, tc.expect)
			}
		})
	}
}
