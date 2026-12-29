// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRecordQuotaReadError(t *testing.T) {
	ctx := context.Background()
	stored := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}}
	c := fake.NewClientBuilder().WithScheme(accessTestScheme()).WithObjects(stored).WithStatusSubresource(stored).Build()
	read := func() *kubeadpv1alpha1.Agent {
		t.Helper()
		agent := &kubeadpv1alpha1.Agent{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(stored), agent); err != nil {
			t.Fatalf("get the agent: %v", err)
		}
		return agent
	}
	start := time.Now().Truncate(time.Second)

	recordQuotaReadError(ctx, c, read(), nil, start)
	if got := read().Status.Quota; got != nil {
		t.Fatalf("a successful read was recorded as a failure: %+v", got)
	}

	recordQuotaReadError(ctx, c, read(), errors.New("no reading"), start)
	got := read().Status.Quota
	if got == nil || got.LastReadError != "no reading" || !got.LastFailedReadAt.Time.Equal(start) {
		t.Fatalf("status.quota = %+v, want the read error", got)
	}

	// The same failure is not written again at once.
	recordQuotaReadError(ctx, c, read(), errors.New("no reading"), start.Add(10*time.Second))
	if got := read().Status.Quota.LastFailedReadAt.Time; !got.Equal(start) {
		t.Fatalf("lastFailedReadAt = %s, want %s", got, start)
	}
	recordQuotaReadError(ctx, c, read(), errors.New("no reading"), start.Add(2*time.Minute))
	if got := read().Status.Quota.LastFailedReadAt.Time; !got.Equal(start.Add(2 * time.Minute)) {
		t.Fatalf("lastFailedReadAt = %s, want two minutes later", got)
	}
}
