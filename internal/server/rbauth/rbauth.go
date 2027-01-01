// Copyright Contributors to the kubeadp project

// Package rbauth is the single home of kubeadp.io SubjectAccessReview checks.
//
// It sits in a package of its own so that both the server package (which owns
// the route authorization table) and the handlers package (which performs
// extra in-handler checks such as jobs/commit and agentsessions/terminal) can
// use it without an import cycle: neither imports the other through here.
package rbauth

import (
	"context"
	"fmt"

	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// CheckSubjectAccessReview performs a SubjectAccessReview for the current user:
// does the caller have `verb` on `resource` (and `subresource`, if set) in the
// `kubeadp.io` API group within `namespace`? Returns true if allowed, or when
// auth is disabled or anonymous. The error is non-nil only when the SAR itself
// could not be evaluated.
func CheckSubjectAccessReview(ctx context.Context, clientset kubernetes.Interface, namespace, resource, verb, subresource string) (bool, error) {
	userInfo := authmiddleware.GetUserInfo(ctx)
	if userInfo == nil {
		// Auth disabled or anonymous allowed.
		return true, nil
	}

	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace:   namespace,
				Verb:        verb,
				Group:       "kubeadp.io",
				Resource:    resource,
				Subresource: subresource,
			},
		},
	}

	res, err := clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("failed to evaluate SubjectAccessReview: %w", err)
	}
	return res.Status.Allowed, nil
}
