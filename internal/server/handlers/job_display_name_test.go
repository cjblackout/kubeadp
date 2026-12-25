// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kvalidation "k8s.io/apimachinery/pkg/util/validation"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func strPtr(s string) *string { return &s }

func displayTestJob(name string, phase kubeadpv1alpha1.JobPhase) *kubeadpv1alpha1.Job {
	return &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			Description: strPtr("test"),
			AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "worker"},
			Project:     "web",
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: phase},
	}
}

func TestJobPatchDisplayName(t *testing.T) {
	workerAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	job := displayTestJob("j1", kubeadpv1alpha1.JobPhaseRunning)
	finished := displayTestJob("done", kubeadpv1alpha1.JobPhaseCompleted)
	stale := displayTestJob("stale", kubeadpv1alpha1.JobPhaseRunning)
	stale.Generation = 5

	c := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(workerAgent, job, finished, stale).
		Build()
	h := NewJobHandler(c)

	r := chi.NewRouter()
	r.Patch("/api/v1/namespaces/{namespace}/jobs/{name}", h.PatchDisplayName)
	patch := func(name, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/namespaces/default/jobs/"+name, strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// The display name can be changed on a running job.
	rec := patch("j1", `{"spec":{"displayName":"Fix login bug"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad response: %v", err)
	}
	if resp.DisplayName != "Fix login bug" {
		t.Fatalf("unexpected displayName %q", resp.DisplayName)
	}

	// Anything but spec.displayName is refused.
	for _, body := range []string{
		`{"spec":{"displayName":"x","description":"y"}}`,
		`{"spec":{"description":"y"}}`,
		`{"spec":{"displayName":5}}`,
	} {
		if rec := patch("j1", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: expected 400, got %d: %s", body, rec.Code, rec.Body.String())
		}
	}

	// Over-long and control-character display names are refused with the field named.
	if rec := patch("j1", `{"spec":{"displayName":"`+strings.Repeat("a", 129)+`"}}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "128 characters") {
		t.Fatalf("expected 400 naming the 128-character limit, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := patch("j1", `{"spec":{"displayName":"bad\u0001"}}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "control characters") {
		t.Fatalf("expected 400 naming control characters, got %d: %s", rec.Code, rec.Body.String())
	}

	// Finished jobs refuse the change.
	if rec := patch("done", `{"spec":{"displayName":"late"}}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for finished job, got %d: %s", rec.Code, rec.Body.String())
	}

	// A stale generation is a conflict.
	if rec := patch("stale", `{"generation":3,"spec":{"displayName":"late"}}`); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for stale generation, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unknown jobs are a 404.
	if rec := patch("missing", `{"spec":{"displayName":"x"}}`); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleNamePreviewStrict(t *testing.T) {
	preview := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/jobs/name-preview", bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		HandleNamePreview(rec, req)
		return rec
	}

	// A normal preview.
	rec := preview(`{"displayName":"Fix login bug","agentName":"orch"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.NamePreviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Name != "fix-login-bug-orch" {
		t.Fatalf("unexpected preview name %q", resp.Name)
	}

	// An empty display name previews an empty name (the caller keeps its behaviour).
	if rec := preview(`{"displayName":"","agentName":"orch"}`); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty display name, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unknown fields are refused.
	if rec := preview(`{"displayName":"x","agentName":"o","bogus":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown field, got %d: %s", rec.Code, rec.Body.String())
	}

	// Over-long and control-character display names are refused with the field named.
	// The limit counts characters, not bytes, like the CRD.
	if rec := preview(`{"displayName":"a` + strings.Repeat("ü", 127) + `","agentName":"o"}`); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for 128 characters, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := preview(`{"displayName":"` + strings.Repeat("a", 129) + `","agentName":"o"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "128 characters") {
		t.Fatalf("expected 400 naming the 128-character limit, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := preview(`{"displayName":"bad\u0001","agentName":"o"}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "control characters") {
		t.Fatalf("expected 400 naming control characters, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestComputeResourceNameBounded verifies the derived object name of a long
// display name stays a valid DNS label and is deterministic.
func TestComputeResourceNameBounded(t *testing.T) {
	long := strings.Repeat("a", 63)
	name1, err := computeResourceName(long, "orch-1")
	if err != nil {
		t.Fatalf("computeResourceName: %v", err)
	}
	if errs := kvalidation.IsDNS1123Label(name1); len(errs) != 0 {
		t.Fatalf("derived name %q is not a valid DNS label: %v", name1, errs)
	}
	name2, err := computeResourceName(long, "orch-1")
	if err != nil {
		t.Fatalf("computeResourceName: %v", err)
	}
	if name1 != name2 {
		t.Fatalf("derived name is not deterministic: %q vs %q", name1, name2)
	}
	other, err := computeResourceName(strings.Repeat("a", 62)+"b", "orch-1")
	if err != nil {
		t.Fatalf("computeResourceName: %v", err)
	}
	if name1 == other {
		t.Fatalf("distinct long display names must not collide: %q", name1)
	}
}
