// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"errors"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// conflictBackoff spans about two seconds: the read that follows a conflict may
// come from a cache that does not have the other write yet.
var conflictBackoff = wait.Backoff{Steps: 6, Duration: 20 * time.Millisecond, Factor: 3, Jitter: 0.1}

// updateField writes a change of single fields to obj, an object that was read
// before. The controller writes to the same objects all the time; after a
// conflict the object is read again and set is applied to what is there now.
func updateField(ctx context.Context, c client.Client, obj client.Object, set func()) error {
	return updateObject(ctx, c, obj, false, set)
}

// updateSpec replaces the spec of obj, an object that was read before. A write
// of the controller to status or metadata is no reason to refuse the change; a
// spec that somebody else changed in the meantime stays a conflict.
func updateSpec(ctx context.Context, c client.Client, obj client.Object, set func()) error {
	return updateObject(ctx, c, obj, true, set)
}

func updateObject(ctx context.Context, c client.Client, obj client.Object, sameSpec bool, set func()) error {
	key, generation := client.ObjectKeyFromObject(obj), obj.GetGeneration()
	reread := false
	var changed error
	err := retry.RetryOnConflict(conflictBackoff, func() error {
		if reread {
			reflect.ValueOf(obj).Elem().SetZero()
			if err := c.Get(ctx, key, obj); err != nil {
				return err
			}
			if sameSpec && obj.GetGeneration() != generation {
				changed = apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io"}, key.Name,
					errors.New("it was modified by someone else, reload and try again"))
				return nil
			}
		}
		reread = true
		set()
		return c.Update(ctx, obj)
	})
	if err == nil {
		err = changed
	}
	return err
}
