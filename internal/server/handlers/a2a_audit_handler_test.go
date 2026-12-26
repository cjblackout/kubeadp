// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/prometheus/client_golang/prometheus"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type testAuditReactors struct {
	meshAuthed    bool
	meshUsername  string
	meshAudiences []string
	meshPodName   string
	meshPodUID    string
	userAuthed    bool
	userUsername  string
	// sarAllowed applies to cluster-wide SubjectAccessReviews (empty
	// namespace); sarAllowedNS applies to namespace-scoped ones. nil means
	// "same as sarAllowed".
	sarAllowed   bool
	sarAllowedNS *bool
}

func (r testAuditReactors) sarFor(namespace string) bool {
	if namespace != "" && r.sarAllowedNS != nil {
		return *r.sarAllowedNS
	}
	return r.sarAllowed
}

func testAuditConfig(enabled bool) *kubeadpv1alpha1.KubeadpConfig {
	return &kubeadpv1alpha1.KubeadpConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec: kubeadpv1alpha1.KubeadpConfigSpec{
			A2A: &kubeadpv1alpha1.A2AConfig{
				Audit: &kubeadpv1alpha1.A2AAuditConfig{
					Enabled: enabled,
				},
			},
		},
	}
}

func newTestAuditHandler(t *testing.T, reactors testAuditReactors, objs ...runtime.Object) (*A2AAuditHandler, *chi.Mux) {
	t.Helper()

	hasConfig := false
	for _, obj := range objs {
		if _, ok := obj.(*kubeadpv1alpha1.KubeadpConfig); ok {
			hasConfig = true
			break
		}
	}
	if !hasConfig {
		objs = append(objs, testAuditConfig(true))
	}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	k8sClient := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()

	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		user := reactors.userUsername
		authed := reactors.userAuthed
		audiences := []string{"kubernetes.default.svc"}
		extra := map[string]authv1.ExtraValue{}
		if len(tr.Spec.Audiences) > 0 {
			user = reactors.meshUsername
			authed = reactors.meshAuthed
			audiences = reactors.meshAudiences
			if reactors.meshPodName != "" {
				extra["authentication.kubernetes.io/pod-name"] = authv1.ExtraValue{reactors.meshPodName}
			}
			if reactors.meshPodUID != "" {
				extra["authentication.kubernetes.io/pod-uid"] = authv1.ExtraValue{reactors.meshPodUID}
			}
		}
		tr.Status = authv1.TokenReviewStatus{
			Authenticated: authed,
			User:          authv1.UserInfo{Username: user, Extra: extra},
			Audiences:     audiences,
		}
		return true, tr, nil
	})
	cs.PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview).DeepCopy()
		namespace := ""
		if sar.Spec.ResourceAttributes != nil {
			namespace = sar.Spec.ResourceAttributes.Namespace
		}
		sar.Status.Allowed = reactors.sarFor(namespace)
		return true, sar, nil
	})

	h := NewA2AAuditHandler(k8sClient, cs, authmiddleware.AuthConfig{Enabled: true})

	r := chi.NewRouter()
	r.Post("/api/v1/a2a/v1/audit", h.PostAudit)
	r.Get("/api/v1/a2a/v1/audit", h.GetAudit)
	return h, r
}

// testAuditAgent returns an Agent + its pod (the mesh credential's principal).
func testAuditAgent(name, namespace, peerGroup string) (*kubeadpv1alpha1.Agent, *corev1.Pod) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: peerGroup},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true, URL: fmt.Sprintf("http://%s.%s.svc.cluster.local:4096", name, namespace)},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name + "-abcde",
			Namespace: namespace,
			Labels:    map[string]string{"kubeadp.io/agent": name},
			UID:       k8stypes.UID("pod-uid-" + name),
		},
	}
	return agent, pod
}

func meshReactors(agent *kubeadpv1alpha1.Agent) testAuditReactors {
	return testAuditReactors{
		meshAuthed:    true,
		meshUsername:  "system:serviceaccount:" + agent.Namespace + ":" + a2a.AgentSAName(agent.Name),
		meshAudiences: []string{a2a.DefaultMeshAudience},
		meshPodName:   agent.Name + "-abcde",
		meshPodUID:    "pod-uid-" + agent.Name,
	}
}

func postAuditBatch(t *testing.T, r *chi.Mux, token string, rows []types.A2AAuditEntry) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(types.A2AAuditIngestRequest{Rows: rows})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/v1/audit", bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func auditRow(timestamp int64, from, to, messageID, outcome, reason string) types.A2AAuditEntry {
	return types.A2AAuditEntry{
		Timestamp:   timestamp,
		FromAgentID: from,
		ToAgentID:   to,
		MessageID:   messageID,
		MessageSize: 128,
		Outcome:     outcome,
		Reason:      reason,
	}
}

// metricValue returns the sample value of a gauge/counter family (single
// sample) from the default registry, or -1 when absent.
func metricValue(t *testing.T, family, namespace string) float64 {
	t.Helper()
	gatherers, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, mf := range gatherers {
		if mf.GetName() != family {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, label := range m.GetLabel() {
				if label.GetName() == "namespace" && label.GetValue() == namespace {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	return -1
}

func TestPostAudit_MeshTokenIngestsBatch(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	h, r := newTestAuditHandler(t, meshReactors(agent), agent, pod)

	rows := []types.A2AAuditEntry{
		auditRow(1700000100, "worker-1", "worker-2", "m-1", "injected", ""),
		auditRow(1700000200, "worker-1", "worker-2", "m-2", "rejected", "policy_denied"),
	}
	rec := postAuditBatch(t, r, "mesh-token", rows)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2AAuditIngestResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Accepted != 2 {
		t.Fatalf("expected 2 accepted, got %d", resp.Accepted)
	}

	// The rows carry the sender namespace derived from the token, never from
	// the body (the body sends no namespace at all).
	rowsGot, total := h.query(&readScope{clusterWide: true}, "", 10)
	if total != 2 || len(rowsGot) != 2 {
		t.Fatalf("expected 2 rows in the ring, got %d", total)
	}
	for _, row := range rowsGot {
		if row.Namespace != "team-a" {
			t.Fatalf("expected namespace team-a stamped by the operator, got %+v", row)
		}
		if strings.ContainsAny(row.MessageID, "{}") {
			t.Fatalf("unexpected message id: %+v", row)
		}
	}
}

func TestPostAudit_RejectedWithoutMeshToken(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")

	// No token at all.
	_, r := newTestAuditHandler(t, meshReactors(agent), agent, pod)
	rec := postAuditBatch(t, r, "", []types.A2AAuditEntry{auditRow(1, "a", "b", "m", "queued", "")})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d: %s", rec.Code, rec.Body.String())
	}

	// A valid user token is not a mesh credential: daemons only.
	_, r = newTestAuditHandler(t, testAuditReactors{
		userAuthed:   true,
		userUsername: "alice@example.com",
		sarAllowed:   true,
	}, agent, pod)
	rec = postAuditBatch(t, r, "user-token", []types.A2AAuditEntry{auditRow(1, "a", "b", "m", "queued", "")})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for user token POST, got %d: %s", rec.Code, rec.Body.String())
	}

	// A mesh-audience token bound to a pod that is not an Agent pod.
	otherPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "team-a", UID: "uid-other"},
	}
	_, r = newTestAuditHandler(t, testAuditReactors{
		meshAuthed:    true,
		meshUsername:  "system:serviceaccount:team-a:default",
		meshAudiences: []string{a2a.DefaultMeshAudience},
		meshPodName:   "other",
		meshPodUID:    "uid-other",
	}, agent, pod, otherPod)
	rec = postAuditBatch(t, r, "mesh-token", []types.A2AAuditEntry{auditRow(1, "a", "b", "m", "queued", "")})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-agent pod mesh token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPostAudit_BoundsBodyAndRows(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	_, r := newTestAuditHandler(t, meshReactors(agent), agent, pod)

	// More than maxAuditBatchRows rows is rejected.
	rows := make([]types.A2AAuditEntry, 0, maxAuditBatchRows+1)
	for i := 0; i < maxAuditBatchRows+1; i++ {
		rows = append(rows, auditRow(int64(i), "a", "b", fmt.Sprintf("m-%d", i), "queued", ""))
	}
	rec := postAuditBatch(t, r, "mesh-token", rows)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized batch, got %d: %s", rec.Code, rec.Body.String())
	}

	// Garbage body is a 400.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/v1/audit", strings.NewReader("not json"))
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for garbage body, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPostAudit_RateLimitsPerSender(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	_, r := newTestAuditHandler(t, meshReactors(agent), agent, pod)

	var lastCode int
	for i := 0; i < auditRateLimitBatches+5; i++ {
		rec := postAuditBatch(t, r, "mesh-token", []types.A2AAuditEntry{auditRow(int64(i), "a", "b", "m", "queued", "")})
		lastCode = rec.Code
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after %d batches, got %d", auditRateLimitBatches+5, lastCode)
	}
}

func TestPostAudit_RecordsDenialEventsAndMetrics(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	h, r := newTestAuditHandler(t, meshReactors(agent), agent, pod)

	rows := []types.A2AAuditEntry{
		auditRow(1700000100, "worker-1", "worker-2", "m-1", "rejected", "policy_denied"),
		auditRow(1700000200, "worker-1", "worker-2", "m-2", "rejected", "token_revoked"),
		auditRow(1700000300, "worker-1", "worker-2", "m-3", "injected", ""),
	}
	rec := postAuditBatch(t, r, "mesh-token", rows)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", rec.Code, rec.Body.String())
	}

	events, err := h.clientset.CoreV1().Events("team-a").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	reasons := map[string]bool{}
	for _, ev := range events.Items {
		reasons[ev.Reason] = true
		if ev.InvolvedObject.Kind != "Agent" || ev.InvolvedObject.Name != "worker-1" {
			t.Fatalf("unexpected involved object: %+v", ev.InvolvedObject)
		}
	}
	if !reasons["A2ADenied"] || !reasons["A2ARevoked"] {
		t.Fatalf("expected A2ADenied and A2ARevoked events, got %v", reasons)
	}

	if got := metricValue(t, "kubeadp_a2a_denied_total", "team-a"); got < 2 {
		t.Fatalf("expected at least 2 denied samples for team-a, got %v", got)
	}
}

func TestGetAudit_MeshCallerSeesOwnNamespaceOnly(t *testing.T) {
	agentA, podA := testAuditAgent("worker-1", "team-a", "mesh-a")
	agentB, podB := testAuditAgent("worker-2", "team-b", "mesh-b")

	_, rA := newTestAuditHandler(t, meshReactors(agentA), agentA, podA, agentB, podB)
	rec := postAuditBatch(t, rA, "mesh-token", []types.A2AAuditEntry{auditRow(1700000100, "worker-1", "worker-2", "m-1", "queued", "")})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}

	// team-b's daemon cannot see team-a's rows.
	_, rB := newTestAuditHandler(t, meshReactors(agentB), agentA, podA, agentB, podB)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer mesh-token-b")
	rec = httptest.NewRecorder()
	rB.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.A2AAuditQueryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 0 || len(resp.Rows) != 0 {
		t.Fatalf("team-b must see no team-a rows, got %d: %+v", resp.Total, resp.Rows)
	}
}

func TestGetAudit_UserScopedByRBAC(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	reactors := meshReactors(agent)
	reactors.userAuthed = true
	reactors.userUsername = "admin@example.com"
	reactors.sarAllowed = true
	_, r := newTestAuditHandler(t, reactors, agent, pod)
	rec := postAuditBatch(t, r, "mesh-token", []types.A2AAuditEntry{auditRow(1700000100, "worker-1", "worker-2", "m-1", "queued", "")})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}

	// Cluster-wide a2a/audit read: all rows.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200 for cluster-wide reader, got %d: %s", recorder.Code, recorder.Body.String())
	}
	var resp types.A2AAuditQueryResponse
	if err := json.NewDecoder(recorder.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 || len(resp.Rows) != 1 || resp.Rows[0].Namespace != "team-a" {
		t.Fatalf("expected the ingested row, got %d: %+v", resp.Total, resp.Rows)
	}

	// No permission anywhere: 403.
	_, rNone := newTestAuditHandler(t, testAuditReactors{
		userAuthed:   true,
		userUsername: "restricted@example.com",
		sarAllowed:   false,
	}, agent, pod)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	recorder = httptest.NewRecorder()
	rNone.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for user without a2a/audit, got %d: %s", recorder.Code, recorder.Body.String())
	}

	// Namespace-scoped permission (per-namespace SAR allowed, cluster-wide
	// denied): the rows of that namespace are visible.
	nsAllowed := true
	nsReactors := meshReactors(agent)
	nsReactors.userAuthed = true
	nsReactors.userUsername = "scoped@example.com"
	nsReactors.sarAllowed = false
	nsReactors.sarAllowedNS = &nsAllowed
	_, rNS := newTestAuditHandler(t, nsReactors, agent, pod)
	if rec := postAuditBatch(t, rNS, "mesh-token", []types.A2AAuditEntry{auditRow(1700000100, "worker-1", "worker-2", "m-1", "queued", "")}); rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	recorder = httptest.NewRecorder()
	rNS.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200 for namespace-scoped reader, got %d: %s", recorder.Code, recorder.Body.String())
	}
	resp = types.A2AAuditQueryResponse{}
	if err := json.NewDecoder(recorder.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 1 {
		t.Fatalf("expected 1 row for namespace-scoped reader, got %d: %+v", resp.Total, resp.Rows)
	}
}

func TestGetAudit_NewestFirstAndLimit(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	reactors := meshReactors(agent)
	reactors.userAuthed = true
	reactors.userUsername = "admin@example.com"
	reactors.sarAllowed = true
	_, r := newTestAuditHandler(t, reactors, agent, pod)

	rows := []types.A2AAuditEntry{}
	for i := 0; i < 5; i++ {
		rows = append(rows, auditRow(int64(1700000000+i), "worker-1", "worker-2", fmt.Sprintf("m-%d", i), "queued", ""))
	}
	if rec := postAuditBatch(t, r, "mesh-token", rows); rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit?limit=2", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var resp types.A2AAuditQueryResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Truncated || resp.Total != 5 || len(resp.Rows) != 2 {
		t.Fatalf("expected truncated 2-of-5, got total=%d rows=%d truncated=%v", resp.Total, len(resp.Rows), resp.Truncated)
	}
	if resp.Rows[0].MessageID != "m-4" || resp.Rows[1].MessageID != "m-3" {
		t.Fatalf("expected newest-first m-4,m-3, got %s,%s", resp.Rows[0].MessageID, resp.Rows[1].MessageID)
	}
}

func TestGetAuditRejectsNonIntegerLimit(t *testing.T) {
	agent, pod := testAuditAgent("worker-1", "team-a", "mesh-a")
	reactors := meshReactors(agent)
	reactors.userAuthed = true
	reactors.userUsername = "admin@example.com"
	reactors.sarAllowed = true
	_, r := newTestAuditHandler(t, reactors, agent, pod)

	for _, limit := range []string{"5x", "1.5", "99999999999999999999"} {
		t.Run(limit, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit?limit="+limit, nil)
			req.Header.Set("Authorization", "Bearer user-token")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("limit=%s: expected 400, got %d", limit, rec.Code)
			}
		})
	}
}

func TestA2AAuditDisabledStoresNothingAndReportsDisabled(t *testing.T) {
	agent, pod := testAuditAgent("worker-a", "team-alpha", "alpha")
	reactors := meshReactors(agent)
	reactors.userAuthed = true
	reactors.userUsername = "admin@example.com"
	reactors.sarAllowed = true
	_, r := newTestAuditHandler(t, reactors, agent, pod, testAuditConfig(false))

	rows := []types.A2AAuditEntry{
		{
			Timestamp:   1700000000,
			FromAgentID: "worker-a",
			ToAgentID:   "worker-b",
			MessageID:   "m-disabled",
			MessageSize: 12,
			Outcome:     "queued",
		},
	}
	rec := postAuditBatch(t, r, "mesh-token", rows)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", rec.Code)
	}
	var ingestResp types.A2AAuditIngestResponse
	if err := json.NewDecoder(rec.Body).Decode(&ingestResp); err != nil {
		t.Fatalf("decode ingest: %v", err)
	}
	if ingestResp.Accepted != 0 {
		t.Fatalf("expected Accepted=0 when audit disabled, got %d", ingestResp.Accepted)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer user-token")
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, req)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", getRec.Code)
	}
	var queryResp types.A2AAuditQueryResponse
	if err := json.NewDecoder(getRec.Body).Decode(&queryResp); err != nil {
		t.Fatalf("decode query: %v", err)
	}
	if queryResp.Enabled {
		t.Fatalf("expected Enabled=false when audit disabled")
	}
	if queryResp.Total != 0 || len(queryResp.Rows) != 0 {
		t.Fatalf("expected empty rows when audit disabled, got total=%d rows=%d", queryResp.Total, len(queryResp.Rows))
	}
}
