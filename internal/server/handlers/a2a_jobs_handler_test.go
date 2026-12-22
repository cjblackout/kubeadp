// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

func newJobsHandlerFixture(t *testing.T, users map[string]string, jobAgent string) (*A2AJobsHandler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	kc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "agents"},
			Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
		},
		&kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "agents"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: jobAgent}},
		},
	).Build()
	cs := k8sfake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		tr := action.(k8stesting.CreateAction).GetObject().(*authv1.TokenReview)
		user, ok := users[tr.Spec.Token]
		return true, &authv1.TokenReview{Status: authv1.TokenReviewStatus{
			Authenticated: ok,
			User:          authv1.UserInfo{Username: user, UID: "starter-uid"},
		}}, nil
	})
	return NewA2AJobsHandler(kc, cs), kc
}

func registerJobCall(h *A2AJobsHandler, namespace string) *httptest.ResponseRecorder {
	body := `{"jobId":"job-1","namespace":"` + namespace + `","starterToken":"starter"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/v1/jobs", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer worker")
	rec := httptest.NewRecorder()
	h.RegisterJob(rec, req)
	return rec
}

func TestRegisterJob_StampsLineageForOwningAgent(t *testing.T) {
	h, kc := newJobsHandlerFixture(t, map[string]string{
		"worker":  "system:serviceaccount:agents:kubeadp-agent-orch-1",
		"starter": "system:serviceaccount:agents:starter-sa",
	}, "orch-1")
	rec := registerJobCall(h, "agents")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var job kubeadpv1alpha1.Job
	if err := kc.Get(t.Context(), client.ObjectKey{Namespace: "agents", Name: "job-1"}, &job); err != nil {
		t.Fatal(err)
	}
	if job.Labels[a2a.LabelLineage] != "starter-uid" {
		t.Fatalf("lineage label = %q, want starter-uid", job.Labels[a2a.LabelLineage])
	}
}

func TestRegisterJob_Refusals(t *testing.T) {
	cases := []struct {
		name     string
		users    map[string]string
		jobAgent string
		ns       string
	}{
		{"worker of another namespace", map[string]string{
			"worker":  "system:serviceaccount:other:orch-sa",
			"starter": "system:serviceaccount:agents:starter-sa",
		}, "orch-1", "agents"},
		{"starter of another namespace", map[string]string{
			"worker":  "system:serviceaccount:agents:kubeadp-agent-orch-1",
			"starter": "system:serviceaccount:other:starter-sa",
		}, "orch-1", "agents"},
		{"worker is not an Agent", map[string]string{
			"worker":  "system:serviceaccount:agents:random-sa",
			"starter": "system:serviceaccount:agents:starter-sa",
		}, "orch-1", "agents"},
		{"job belongs to another Agent", map[string]string{
			"worker":  "system:serviceaccount:agents:kubeadp-agent-orch-1",
			"starter": "system:serviceaccount:agents:starter-sa",
		}, "someone-else", "agents"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, kc := newJobsHandlerFixture(t, tc.users, tc.jobAgent)
			rec := registerJobCall(h, tc.ns)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
			}
			var job kubeadpv1alpha1.Job
			if err := kc.Get(t.Context(), client.ObjectKey{Namespace: "agents", Name: "job-1"}, &job); err != nil {
				t.Fatal(err)
			}
			if _, ok := job.Labels[a2a.LabelLineage]; ok {
				t.Fatal("lineage must not be stamped on a refused registration")
			}
		})
	}
}
