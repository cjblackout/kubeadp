// Copyright Contributors to the kubeadp project

package controller

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// captureSink records the lines written through it so tests can assert on
// level, message and fields of a logReconcileFailure line.
type captureSink struct {
	level int
	msg   string
	kv    []interface{}
}

func (s *captureSink) Enabled(int) bool { return true }
func (s *captureSink) Info(level int, msg string, kv ...interface{}) {
	s.level = level
	s.msg = msg
	s.kv = kv
}
func (s *captureSink) Error(err error, msg string, kv ...interface{}) {
	s.level = 100
	s.msg = msg
	s.kv = kv
}

func (s *captureSink) Init(logr.RuntimeInfo)                  {}
func (s *captureSink) WithValues(...interface{}) logr.LogSink { return s }
func (s *captureSink) WithName(string) logr.LogSink           { return s }
func (s *captureSink) WithCallDepth(int) logr.LogSink         { return s }

func namespaceTerminatingError() error {
	// The API server answers a write into a terminating namespace with a
	// Forbidden status that carries the NamespaceTerminating cause.
	return &apierrors.StatusError{ErrStatus: metav1.Status{
		Status: metav1.StatusFailure,
		Code:   403,
		Reason: metav1.StatusReasonForbidden,
		Details: &metav1.StatusDetails{
			Group: "kubeadp.io",
			Kind:  "jobs",
			Name:  "j1",
			Causes: []metav1.StatusCause{{
				Type:    corev1.NamespaceTerminatingCause,
				Message: "the namespace is being deleted",
			}},
		},
	}}
}

func TestIsWriteConflict(t *testing.T) {
	conflict := apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io", Resource: "jobs"}, "j1", errors.New("the object has been modified"))
	if !isWriteConflict(conflict) {
		t.Fatal("a conflict must be classified as a write conflict")
	}
	if isWriteConflict(errors.New("boom")) {
		t.Fatal("an ordinary failure is not a write conflict")
	}
	if isWriteConflict(nil) {
		t.Fatal("nil is not a write conflict")
	}
}

func TestIsNamespaceTerminatingRefusal(t *testing.T) {
	refusal := namespaceTerminatingError()
	if !apierrors.HasStatusCause(refusal, corev1.NamespaceTerminatingCause) {
		t.Fatalf("the fixture itself must carry the namespace-terminating cause, got %v", refusal)
	}
	if isNamespaceTerminatingRefusal(errors.New("boom")) {
		t.Fatal("an ordinary failure is not a namespace-deleting refusal")
	}
	if isNamespaceTerminatingRefusal(nil) {
		t.Fatal("nil is not a namespace-deleting refusal")
	}
}

func TestObjectKind(t *testing.T) {
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "ns1"}}
	if kind := objectKind(job); kind != "Job" {
		t.Fatalf("objectKind = %q, want %q", kind, "Job")
	}
	if kind := objectKind(nil); kind != "" {
		t.Fatalf("objectKind(nil) = %q, want the empty string", kind)
	}
}

func TestLogReconcileFailureConflictIsDebugWithoutRetry(t *testing.T) {
	sink := &captureSink{}
	logger := logr.New(sink)
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "ns1"}}

	logReconcileFailure(logger, apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io", Resource: "jobs"}, "j1", errors.New("modified")), "unable to update the job status", job)

	if int(sink.level) != int(logging.LevelDebug) {
		t.Fatalf("level = %d, want debug (%d)", sink.level, logging.LevelDebug)
	}
	if hasField(sink.kv, "action", "ignored") {
		return
	}
	t.Fatalf("the conflict line must carry action=ignored, got %v", sink.kv)
}

func TestLogReconcileFailureRealErrorIsErrorWithObject(t *testing.T) {
	sink := &captureSink{}
	logger := logr.New(sink)
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "ns1"}}

	logReconcileFailure(logger, errors.New("connection refused"), "refresh the worker status of the job", job)

	if sink.level != 100 {
		t.Fatalf("level = %d, want an error line", sink.level)
	}
	if !hasField(sink.kv, "objectKind", "Job") || !hasField(sink.kv, "namespace", "ns1") || !hasField(sink.kv, "objectName", "j1") {
		t.Fatalf("the error line must name the object, got %v", sink.kv)
	}
	if hasField(sink.kv, "error", nil) && !strings.Contains(fieldValue(sink.kv, "error"), "connection refused") {
		t.Fatalf("the error line must carry the cause, got %v", sink.kv)
	}
}

func TestLogReconcileFailureNamespacedTerminatingIsDebug(t *testing.T) {
	sink := &captureSink{}
	logger := logr.New(sink)
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "ns1"}}

	logReconcileFailure(logger, namespaceTerminatingError(), "unable to update the job status", job)

	if int(sink.level) != int(logging.LevelDebug) {
		t.Fatalf("level = %d, want debug (%d)", sink.level, logging.LevelDebug)
	}
	if !hasField(sink.kv, "action", "ignored") {
		t.Fatalf("the refusal line must carry action=ignored, got %v", sink.kv)
	}
}

// hasField reports whether kv carries key with the expected value.
func hasField(kv []interface{}, key string, want interface{}) bool {
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == key && (want == nil || kv[i+1] == want) {
			return true
		}
	}
	return false
}

// fieldValue returns the value of key in kv or the empty string.
func fieldValue(kv []interface{}, key string) string {
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == key {
			if s, ok := kv[i+1].(string); ok {
				return s
			}
		}
	}
	return ""
}

func TestIsOwnObjectGone(t *testing.T) {
	notFound := func(group, resource, name string) error {
		return apierrors.NewNotFound(schema.GroupResource{Group: group, Resource: resource}, name)
	}
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"the deleted job itself":       {notFound("kubeadp.io", "jobs", "a"), true},
		"wrapped":                      {fmt.Errorf("update status: %w", notFound("kubeadp.io", "jobs", "a")), true},
		"another job":                  {notFound("kubeadp.io", "jobs", "b"), false},
		"an agent with the same name":  {notFound("kubeadp.io", "agents", "a"), false},
		"a batch job of the same name": {notFound("batch", "jobs", "a"), false},
		"another failure":              {errors.New("refused"), false},
		"no failure":                   {nil, false},
	} {
		if got := isOwnObjectGone(tc.err, "Job", "a"); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}
