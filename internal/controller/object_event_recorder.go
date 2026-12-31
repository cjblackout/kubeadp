// Copyright Contributors to the kubeadp project

package controller

import (
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
)

// objectEventRecorder decorates an event recorder so that an event about a
// single object also carries that object in the related slot. The event log
// sink records the event's related object as the "object" of the line; the
// operator only records events about one object, so the regarding object is
// the object of the line. Passing it as related keeps the object out of
// being written as null.
type objectEventRecorder struct {
	inner events.EventRecorder
}

var _ events.EventRecorder = (*objectEventRecorder)(nil)

func (r *objectEventRecorder) Eventf(regarding runtime.Object, related runtime.Object, eventtype, reason, action, note string, args ...interface{}) {
	if related == nil {
		related = regarding
	}
	r.inner.Eventf(regarding, related, eventtype, reason, action, note, args...)
}

// WithObjectRecorder wraps an event recorder so that the object an event is
// about is also recorded as its related object, keeping the object in the
// event log line. Wrapping is idempotent and a nil recorder is returned
// unchanged.
func WithObjectRecorder(inner events.EventRecorder) events.EventRecorder {
	if inner == nil {
		return nil
	}
	if _, ok := inner.(*objectEventRecorder); ok {
		return inner
	}
	return &objectEventRecorder{inner: inner}
}
