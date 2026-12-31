// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func pvcExpansionTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := appsv1.AddToScheme(s); err != nil {
		t.Fatalf("add appsv1: %v", err)
	}
	if err := storagev1.AddToScheme(s); err != nil {
		t.Fatalf("add storagev1: %v", err)
	}
	if err := rbacv1.AddToScheme(s); err != nil {
		t.Fatalf("add rbacv1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add kubeadp: %v", err)
	}
	return s
}

func makeBoundPVC(agentName, pvcName, size, scName string, phase corev1.PersistentVolumeClaimPhase) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      pvcName,
			Namespace: "ns",
			Labels:    getServerLabels(agentName),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse(size),
				},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase: phase,
		},
	}
	if scName != "" {
		sc := scName
		pvc.Spec.StorageClassName = &sc
	}
	return pvc
}

func makeStorageClass(name string, allow bool) *storagev1.StorageClass {
	return &storagev1.StorageClass{
		ObjectMeta:           metav1.ObjectMeta{Name: name},
		Provisioner:          "test.csi.io",
		AllowVolumeExpansion: &allow,
	}
}

func drainEvents(rec *events.FakeRecorder) []string {
	var out []string
	for {
		select {
		case ev := <-rec.Events:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func TestReconcilePVC_ExpansionAllowed(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	rec := events.NewFakeRecorder(10)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme, Recorder: rec}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.resizing || outcome.blocked || outcome.reason != "Resizing" {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}

	var got corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &got); err != nil {
		t.Fatalf("get pvc: %v", err)
	}
	want := resource.MustParse("5Gi")
	actual := got.Spec.Resources.Requests[corev1.ResourceStorage]
	if actual.Cmp(want) != 0 {
		t.Fatalf("pvc storage request = %s, want %s", actual.String(), want.String())
	}

	r.syncStorageExpansionCondition(agent, outcome)
	cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "Resizing" {
		t.Fatalf("expected StorageExpansion=True/Resizing, got %+v", cond)
	}
	if evs := drainEvents(rec); len(evs) != 1 {
		t.Fatalf("expected 1 event, got %d: %v", len(evs), evs)
	}
}

func TestReconcilePVC_ExpansionAllowedRetainPolicy(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerWorkspacePVCName("a"), "10Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain,
		Workspace:      &kubeadpv1alpha1.VolumePersistence{Size: "20Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "workspace", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.resizing || outcome.blocked {
		t.Fatalf("expected resizing under Retain policy, got %+v", outcome)
	}

	var got corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerWorkspacePVCName("a")}, &got); err != nil {
		t.Fatalf("get pvc: %v", err)
	}
	if gotQty := got.Spec.Resources.Requests[corev1.ResourceStorage]; gotQty.Cmp(resource.MustParse("20Gi")) != 0 {
		t.Fatalf("expected retained PVC expanded to 20Gi, got %s", gotQty.String())
	}
	if len(got.OwnerReferences) != 0 {
		t.Fatalf("expected no owner reference under Retain policy, got %+v", got.OwnerReferences)
	}
}

func TestReconcilePVC_ExpansionNotAllowed(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "local-path", corev1.ClaimBound)
	sc := makeStorageClass("local-path", false)
	rec := events.NewFakeRecorder(10)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme, Recorder: rec}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.blocked || outcome.reason != "ExpansionNotAllowed" {
		t.Fatalf("expected blocked/ExpansionNotAllowed, got %+v", outcome)
	}
	for _, want := range []string{ServerSessionPVCName("a"), "1Gi", "5Gi", "local-path", "new claim"} {
		if !strings.Contains(outcome.message, want) {
			t.Errorf("message %q missing %q", outcome.message, want)
		}
	}

	var got corev1.PersistentVolumeClaim
	_ = cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &got)
	if gotQty := got.Spec.Resources.Requests[corev1.ResourceStorage]; gotQty.Cmp(resource.MustParse("1Gi")) != 0 {
		t.Fatalf("claim must remain unchanged at 1Gi, got %s", gotQty.String())
	}

	// First sync emits one event; second identical sync emits no duplicate event.
	r.syncStorageExpansionCondition(agent, outcome)
	r.syncStorageExpansionCondition(agent, outcome)
	cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ExpansionNotAllowed" {
		t.Fatalf("unexpected condition: %+v", cond)
	}
	if evs := drainEvents(rec); len(evs) != 1 {
		t.Fatalf("expected exactly 1 event when condition begins, got %d: %v", len(evs), evs)
	}
}

func TestReconcilePVC_SmallerSizeRejected(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "10Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "2Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.blocked || outcome.reason != "ShrinkNotSupported" {
		t.Fatalf("expected blocked/ShrinkNotSupported, got %+v", outcome)
	}
	var got corev1.PersistentVolumeClaim
	_ = cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &got)
	if gotQty := got.Spec.Resources.Requests[corev1.ResourceStorage]; gotQty.Cmp(resource.MustParse("10Gi")) != 0 {
		t.Fatalf("claim must never shrink, got %s", gotQty.String())
	}
}

func TestReconcilePVC_ClassMissing(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "gone-sc", corev1.ClaimBound)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.blocked || outcome.reason != "StorageClassNotFound" {
		t.Fatalf("expected blocked/StorageClassNotFound, got %+v", outcome)
	}
	if !strings.Contains(outcome.message, "gone-sc") {
		t.Errorf("message %q missing class name gone-sc", outcome.message)
	}
}

func TestReconcilePVC_ClaimNotBound(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimPending)
	sc := makeStorageClass("expandable", true)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.blocked || outcome.reason != "ClaimNotBound" {
		t.Fatalf("expected blocked/ClaimNotBound, got %+v", outcome)
	}
	var got corev1.PersistentVolumeClaim
	_ = cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &got)
	if gotQty := got.Spec.Resources.Requests[corev1.ResourceStorage]; gotQty.Cmp(resource.MustParse("1Gi")) != 0 {
		t.Fatalf("Pending claim must not be patched, got %s", gotQty.String())
	}
}

func TestReconcilePVC_ForeignClaimUntouched(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	foreign := makeBoundPVC("other", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(foreign, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if outcome.resizing || outcome.blocked {
		t.Fatalf("foreign claim should be ignored, got %+v", outcome)
	}
	var got corev1.PersistentVolumeClaim
	_ = cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &got)
	if gotQty := got.Spec.Resources.Requests[corev1.ResourceStorage]; gotQty.Cmp(resource.MustParse("1Gi")) != 0 {
		t.Fatalf("foreign claim must not be patched, got %s", gotQty.String())
	}
}

func TestReconcilePVC_ConditionEndsWhenSizesMatch(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
		Status: kubeadpv1alpha1.AgentStatus{
			Conditions: []metav1.Condition{{
				Type:    AgentConditionStorageExpansion,
				Status:  metav1.ConditionFalse,
				Reason:  "ExpansionNotAllowed",
				Message: "previous mismatch",
			}},
		},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "5Gi", "local-path", corev1.ClaimBound)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	r.syncStorageExpansionCondition(agent, outcome)
	if cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion); cond != nil {
		t.Fatalf("expected StorageExpansion condition to be removed when sizes match, got %+v", cond)
	}
}

func TestReconcilePVC_FileSystemResizePendingAnnotationCarriedForward(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "5Gi", "expandable", corev1.ClaimBound)
	pvc.Status.Conditions = []corev1.PersistentVolumeClaimCondition{{
		Type:   corev1.PersistentVolumeClaimFileSystemResizePending,
		Status: corev1.ConditionTrue,
	}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	outcome, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome: %v", err)
	}
	if !outcome.resizePending || outcome.reason != "FileSystemResizePending" {
		t.Fatalf("expected FileSystemResizePending, got %+v", outcome)
	}
	val := r.pvcResizeAnnotationValue(context.Background(), agent, outcome)
	wantVal := ServerSessionPVCName("a") + "=5Gi"
	if val != wantVal {
		t.Fatalf("resize annotation = %q, want %q", val, wantVal)
	}

	// After the pod restarts and FileSystemResizePending clears, the existing
	// Deployment annotation must be carried forward so no second restart occurs.
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName("a"), Namespace: "ns"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{PVCResizeAnnotationKey: wantVal},
				},
			},
		},
	}
	pvc.Status.Conditions = nil
	cl2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, dep).Build()
	r2 := &AgentReconciler{Client: cl2, Scheme: scheme}
	outcome2, err := r2.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("reconcilePVCWithOutcome after resize: %v", err)
	}
	if got := r2.pvcResizeAnnotationValue(context.Background(), agent, outcome2); got != wantVal {
		t.Fatalf("carried annotation = %q, want %q", got, wantVal)
	}
}

func TestReconcilePVC_SuspendedSkipsCreateButExpandsExisting(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
		Spec:       kubeadpv1alpha1.AgentSpec{Suspend: true},
	}
	// Existing session claim expands; missing workspace claim is not created.
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions:  &kubeadpv1alpha1.VolumePersistence{Size: "3Gi"},
		Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "10Gi"},
	}
	sessOut, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", false)
	if err != nil {
		t.Fatalf("session reconcile: %v", err)
	}
	if !sessOut.resizing {
		t.Fatalf("expected existing claim to expand when suspended, got %+v", sessOut)
	}
	if _, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "workspace", false); err != nil {
		t.Fatalf("workspace reconcile: %v", err)
	}
	var ws corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerWorkspacePVCName("a")}, &ws); err == nil {
		t.Fatalf("expected missing workspace PVC not to be created while suspended")
	}
}

func TestReconcilePVC_QuotaRefusalSetsExpansionFailedAndContinues(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "team"},
			Projects:     []kubeadpv1alpha1.ProjectReference{{Name: "proj"}},
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
			},
		},
	}
	team := &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "team", Namespace: "ns"}}
	proj := &kubeadpv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", Namespace: "ns"}}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	wsPVC := makeBoundPVC("a", ServerWorkspacePVCName("a"), "10Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	rec := events.NewFakeRecorder(10)

	quotaErr := apierrors.NewForbidden(
		schema.GroupResource{Resource: "persistentvolumeclaims"},
		ServerSessionPVCName("a"),
		errString("exceeded quota: storage-quota"),
	)
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(agent).
		WithObjects(agent, team, proj, pvc, wsPVC, sc).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					return quotaErr
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a", Namespace: "ns"}}); err != nil {
		t.Fatalf("expected Reconcile to continue on quota refusal, got error: %v", err)
	}

	var updatedAgent kubeadpv1alpha1.Agent
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "a", Namespace: "ns"}, &updatedAgent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	cond := meta.FindStatusCondition(updatedAgent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ExpansionFailed" {
		t.Fatalf("expected StorageExpansion=False/ExpansionFailed, got %+v", cond)
	}
	if !strings.Contains(cond.Message, "exceeded quota: storage-quota") || !strings.Contains(cond.Message, ServerSessionPVCName("a")) {
		t.Errorf("message %q missing API error or claim name", cond.Message)
	}
	var dep appsv1.Deployment
	if err := cl.Get(context.Background(), types.NamespacedName{Name: ServerDeploymentName("a"), Namespace: "ns"}, &dep); err != nil {
		t.Fatalf("expected Deployment to still be reconciled after quota refusal: %v", err)
	}
}

func TestReconcilePVC_StorageClassForbiddenSetsExpansionFailedAndContinues(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "team"},
			Projects:     []kubeadpv1alpha1.ProjectReference{{Name: "proj"}},
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
			},
		},
	}
	team := &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "team", Namespace: "ns"}}
	proj := &kubeadpv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", Namespace: "ns"}}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	wsPVC := makeBoundPVC("a", ServerWorkspacePVCName("a"), "10Gi", "expandable", corev1.ClaimBound)
	rec := events.NewFakeRecorder(10)

	scErr := apierrors.NewForbidden(
		schema.GroupResource{Group: "storage.k8s.io", Resource: "storageclasses"},
		"expandable",
		errString("cannot get resource storageclasses"),
	)
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(agent).
		WithObjects(agent, team, proj, pvc, wsPVC).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*storagev1.StorageClass); ok {
					return scErr
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "a", Namespace: "ns"}}); err != nil {
		t.Fatalf("expected Reconcile to continue on Forbidden StorageClass, got error: %v", err)
	}

	var updatedAgent kubeadpv1alpha1.Agent
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "a", Namespace: "ns"}, &updatedAgent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	cond := meta.FindStatusCondition(updatedAgent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ExpansionFailed" {
		t.Fatalf("expected StorageExpansion=False/ExpansionFailed, got %+v", cond)
	}
	if !strings.Contains(cond.Message, "cannot get resource storageclasses") {
		t.Errorf("message %q missing API server error", cond.Message)
	}
	var dep appsv1.Deployment
	if err := cl.Get(context.Background(), types.NamespacedName{Name: ServerDeploymentName("a"), Namespace: "ns"}, &dep); err != nil {
		t.Fatalf("expected Deployment to still be reconciled after StorageClass Forbidden: %v", err)
	}
}

func TestReconcilePVC_TransientConflictStillReturnsError(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	conflictErr := apierrors.NewConflict(
		schema.GroupResource{Resource: "persistentvolumeclaims"},
		ServerSessionPVCName("a"),
		errString("object has been modified"),
	)
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(pvc, sc).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					return conflictErr
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{Client: cl, Scheme: scheme}
	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}
	if _, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true); err == nil {
		t.Fatalf("expected conflict error to remain a reconcile error")
	}
}

func TestReconcilePVC_ExpansionSequenceOneEvent(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	pvc := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}
	sc := makeStorageClass("expandable", true)
	rec := events.NewFakeRecorder(10)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pvc, sc).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
	}

	// Step 1: patched (1Gi -> 5Gi), no condition yet.
	out, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("step 1: %v", err)
	}
	r.syncStorageExpansionCondition(agent, out)
	cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "Resizing" {
		t.Fatalf("step 1 cond = %+v, want True/Resizing", cond)
	}
	if !strings.Contains(cond.Message, "1Gi") || !strings.Contains(cond.Message, "5Gi") {
		t.Errorf("step 1 message %q should name both 1Gi and 5Gi", cond.Message)
	}

	// Step 2: next reconcile after patch, still no condition yet; capacity (1Gi) < request (5Gi).
	out, err = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("step 2: %v", err)
	}
	r.syncStorageExpansionCondition(agent, out)
	cond = meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "Resizing" {
		t.Fatalf("step 2 cond = %+v, want True/Resizing while capacity < request", cond)
	}
	if !strings.Contains(cond.Message, "1Gi") || !strings.Contains(cond.Message, "5Gi") {
		t.Errorf("step 2 message %q should name both 1Gi and 5Gi", cond.Message)
	}

	// Step 3: driver sets Resizing=True.
	var stored corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &stored); err != nil {
		t.Fatalf("step 3 get: %v", err)
	}
	stored.Status.Conditions = []corev1.PersistentVolumeClaimCondition{{
		Type:   corev1.PersistentVolumeClaimResizing,
		Status: corev1.ConditionTrue,
	}}
	if err := cl.Status().Update(context.Background(), &stored); err != nil {
		t.Fatalf("step 3 status update: %v", err)
	}
	out, err = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("step 3: %v", err)
	}
	r.syncStorageExpansionCondition(agent, out)
	cond = meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "Resizing" {
		t.Fatalf("step 3 cond = %+v, want True/Resizing", cond)
	}

	// Step 4: driver sets FileSystemResizePending=True.
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &stored); err != nil {
		t.Fatalf("step 4 get: %v", err)
	}
	stored.Status.Conditions = []corev1.PersistentVolumeClaimCondition{{
		Type:   corev1.PersistentVolumeClaimFileSystemResizePending,
		Status: corev1.ConditionTrue,
	}}
	if err := cl.Status().Update(context.Background(), &stored); err != nil {
		t.Fatalf("step 4 status update: %v", err)
	}
	out, err = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("step 4: %v", err)
	}
	r.syncStorageExpansionCondition(agent, out)
	cond = meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "FileSystemResizePending" {
		t.Fatalf("step 4 cond = %+v, want True/FileSystemResizePending", cond)
	}

	// Step 5: finished — capacity reaches 5Gi and conditions clear.
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &stored); err != nil {
		t.Fatalf("step 5 get: %v", err)
	}
	stored.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}
	stored.Status.Conditions = nil
	if err := cl.Status().Update(context.Background(), &stored); err != nil {
		t.Fatalf("step 5 status update: %v", err)
	}
	out, err = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	if err != nil {
		t.Fatalf("step 5: %v", err)
	}
	r.syncStorageExpansionCondition(agent, out)
	if cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion); cond != nil {
		t.Fatalf("step 5 expected StorageExpansion removed, got %+v", cond)
	}

	// Entire expansion lifecycle emitted exactly one event.
	if evs := drainEvents(rec); len(evs) != 1 {
		t.Fatalf("expected exactly 1 event for the full expansion sequence, got %d: %v", len(evs), evs)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestReconcilePVC_BothClaimsRefusedBackoffAndMessageStable(t *testing.T) {
	scheme := pvcExpansionTestScheme(t)
	start := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	clk := &fakePassiveClock{now: start}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid-a")},
	}
	sessPVC := makeBoundPVC("a", ServerSessionPVCName("a"), "1Gi", "expandable", corev1.ClaimBound)
	wsPVC := makeBoundPVC("a", ServerWorkspacePVCName("a"), "10Gi", "expandable", corev1.ClaimBound)
	sc := makeStorageClass("expandable", true)
	rec := events.NewFakeRecorder(50)

	patchCalls := 0
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(sessPVC, wsPVC, sc).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					patchCalls++
					return apierrors.NewForbidden(
						schema.GroupResource{Resource: "persistentvolumeclaims"},
						obj.GetName(),
						errString("exceeded quota: storage-quota"),
					)
				}
				return c.Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{
		Client:    cl,
		APIReader: cl,
		Scheme:    scheme,
		Recorder:  rec,
		Clock:     clk,
	}
	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions:  &kubeadpv1alpha1.VolumePersistence{Size: "5Gi"},
		Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "20Gi"},
	}

	var firstMsg string
	for i := 0; i < 20; i++ {
		if i > 0 {
			clk.now = clk.now.Add(10 * time.Second) // 20 reconciles all within 5 minutes
		}
		sOut, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
		if err != nil {
			t.Fatalf("reconcile %d session: %v", i, err)
		}
		wOut, err := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "workspace", true)
		if err != nil {
			t.Fatalf("reconcile %d workspace: %v", i, err)
		}
		r.syncStorageExpansionCondition(agent, sOut, wOut)
		cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ExpansionFailed" {
			t.Fatalf("reconcile %d cond = %+v, want False/ExpansionFailed", i, cond)
		}
		if i == 0 {
			firstMsg = cond.Message
		} else if cond.Message != firstMsg {
			t.Fatalf("reconcile %d message changed (doubled?):\nfirst: %s\ngot:   %s", i, firstMsg, cond.Message)
		}
	}

	if patchCalls != 2 {
		t.Fatalf("expected 2 patch calls within 5 minutes (1 per claim), got %d", patchCalls)
	}
	if evs := drainEvents(rec); len(evs) != 1 {
		t.Fatalf("expected 1 event within 5 minutes, got %d: %v", len(evs), evs)
	}

	// Advance past 5 minutes: one more try per claim.
	clk.now = start.Add(5*time.Minute + time.Second)
	sOut, _ := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	wOut, _ := r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "workspace", true)
	r.syncStorageExpansionCondition(agent, sOut, wOut)
	if patchCalls != 4 {
		t.Fatalf("expected 4 patch calls after 5 minutes, got %d", patchCalls)
	}

	// Advance 30 seconds after the 5m retry: still backed off (no tight loop!).
	clk.now = clk.now.Add(30 * time.Second)
	sOut, _ = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	wOut, _ = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "workspace", true)
	r.syncStorageExpansionCondition(agent, sOut, wOut)
	if patchCalls != 4 {
		t.Fatalf("expected still 4 patch calls 30s after retry, got %d", patchCalls)
	}

	// Advance past 10 minutes: one more try per claim.
	clk.now = start.Add(10*time.Minute + 2*time.Second)
	sOut, _ = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "session", true)
	wOut, _ = r.reconcilePVCWithOutcome(context.Background(), agent, persistence, "workspace", true)
	r.syncStorageExpansionCondition(agent, sOut, wOut)
	if patchCalls != 6 {
		t.Fatalf("expected 6 patch calls after 10 minutes, got %d", patchCalls)
	}

	// Revert spec back to claim sizes: condition disappears and refusal state clears.
	reverted := &kubeadpv1alpha1.PersistenceConfig{
		Sessions:  &kubeadpv1alpha1.VolumePersistence{Size: "1Gi"},
		Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "10Gi"},
	}
	sOut, _ = r.reconcilePVCWithOutcome(context.Background(), agent, reverted, "session", true)
	wOut, _ = r.reconcilePVCWithOutcome(context.Background(), agent, reverted, "workspace", true)
	r.syncStorageExpansionCondition(agent, sOut, wOut)
	if cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion); cond != nil {
		t.Fatalf("expected StorageExpansion removed after reverting spec, got %+v", cond)
	}
}
