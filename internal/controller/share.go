// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// ShareSecretSuffix is appended to the Agent name to form the share Secret name.
	ShareSecretSuffix = "-share"

	// ShareTokenKey is the key in the share Secret that stores the token.
	ShareTokenKey = "token"

	// ShareTokenLength is the number of random bytes used to generate the token.
	// 32 bytes = 256 bits of entropy, encoded as base64url (~43 characters).
	ShareTokenLength = 32

	// LabelShareToken is the label applied to share Secrets for efficient lookup.
	LabelShareToken = "kubeadp.io/share-token" //nolint:gosec // Not a credential, it's a label key

	// AnnotationShareSessionName stores the AgentSession name on the share Secret.
	AnnotationShareSessionName = "kubeadp.io/session-name"

	// AnnotationShareSessionNamespace stores the AgentSession namespace on the share Secret.
	AnnotationShareSessionNamespace = "kubeadp.io/session-namespace"

	// SessionConditionShareReady indicates whether the share link is active.
	SessionConditionShareReady = "ShareReady"

	// legacyShareAgentNameAnnotation is the annotation older releases put on
	// Agent share Secrets (<agent>-share).
	legacyShareAgentNameAnnotation = "kubeadp.io/agent-name"
)

// isLegacyAgentShareSecret reports whether s is a leftover Agent share Secret
// created by an older release.
func isLegacyAgentShareSecret(s *corev1.Secret) bool {
	return s != nil &&
		s.Labels[LabelShareToken] == "true" &&
		s.Annotations[legacyShareAgentNameAnnotation] != "" &&
		s.Annotations[AnnotationShareSessionName] == ""
}

// cleanupLegacyAgentShareSecret deletes a leftover <agent>-share Secret from
// an older release during upgrade. It only deletes Secrets carrying both the
// share-token label and the legacy agent-name annotation for this agent.
func cleanupLegacyAgentShareSecret(ctx context.Context, c client.Client, agent *kubeadpv1alpha1.Agent) error {
	secretName := ShareSecretName(agent.Name)
	var existing corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: secretName}, &existing); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !isLegacyAgentShareSecret(&existing) || existing.Annotations[legacyShareAgentNameAnnotation] != agent.Name {
		return nil
	}
	if err := c.Delete(ctx, &existing); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// ShareSecretName returns the name of the share Secret for a given AgentSession.
func ShareSecretName(sessionName string) string {
	return sessionName + ShareSecretSuffix
}

// reconcileShare manages the share token lifecycle for an AgentSession.
// When spec.share.enabled is true, it ensures a share Secret exists with a valid token.
// When spec.share is nil or enabled is false, it cleans up the Secret.
// Returns a requeue duration if the share link has an expiry time.
func (r *AgentSessionReconciler) reconcileShare(ctx context.Context, session *kubeadpv1alpha1.AgentSession) (time.Duration, error) {
	logger := log.FromContext(ctx)

	shareEnabled := session.Spec.Share != nil && session.Spec.Share.Enabled

	if !shareEnabled {
		return 0, r.cleanupShare(ctx, session)
	}

	// Share is enabled — ensure Secret exists
	secretName := ShareSecretName(session.Name)
	var existing corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: session.Namespace, Name: secretName}, &existing)

	needCreate := false
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return 0, fmt.Errorf("failed to get share Secret: %w", err)
		}
		needCreate = true
	} else if !metav1.IsControlledBy(&existing, session) {
		if isLegacyAgentShareSecret(&existing) {
			logger.Info("Deleting legacy Agent share Secret colliding with AgentSession", "secret", secretName, "session", session.Name)
			if err := r.Delete(ctx, &existing); err != nil && !apierrors.IsNotFound(err) {
				return 0, fmt.Errorf("failed to delete legacy share Secret: %w", err)
			}
			needCreate = true
		} else {
			session.Status.Share = nil
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionShareReady,
				Status:             metav1.ConditionFalse,
				Reason:             "SecretConflict",
				Message:            fmt.Sprintf("Secret %q already exists and is not owned by this AgentSession", secretName),
				ObservedGeneration: session.Generation,
			})
			return 0, nil
		}
	}

	if needCreate {
		// Generate new token and create Secret
		token, genErr := generateShareToken()
		if genErr != nil {
			return 0, fmt.Errorf("failed to generate share token: %w", genErr)
		}

		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      secretName,
				Namespace: session.Namespace,
				Labels: map[string]string{
					LabelShareToken: "true",
				},
				Annotations: map[string]string{
					AnnotationShareSessionName:      session.Name,
					AnnotationShareSessionNamespace: session.Namespace,
				},
			},
			Data: map[string][]byte{
				ShareTokenKey: []byte(token),
			},
		}

		// Set owner reference for automatic cleanup
		if err := controllerutil.SetControllerReference(session, secret, r.Scheme); err != nil {
			return 0, fmt.Errorf("failed to set owner reference on share Secret: %w", err)
		}

		logger.Info("Creating share Secret for AgentSession", "secret", secretName)
		if err := r.Create(ctx, secret); err != nil {
			return 0, fmt.Errorf("failed to create share Secret: %w", err)
		}
	}

	// Check expiry
	expired := false
	var requeueAfter time.Duration
	if session.Spec.Share.ExpiresAt != nil {
		remaining := time.Until(session.Spec.Share.ExpiresAt.Time)
		if remaining <= 0 {
			expired = true
		} else {
			requeueAfter = remaining
		}
	}

	paused := session.Spec.Suspended || session.Status.Paused || session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseStopped
	ready := session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseRunning && !paused

	// Update share status
	session.Status.Share = &kubeadpv1alpha1.ShareStatus{
		SecretName: secretName,
		Active:     !expired && ready,
	}

	// Set condition
	switch {
	case expired:
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionShareReady,
			Status:             metav1.ConditionFalse,
			Reason:             "Expired",
			Message:            fmt.Sprintf("Share link expired at %s", session.Spec.Share.ExpiresAt.Format(time.RFC3339)),
			ObservedGeneration: session.Generation,
		})
	case paused:
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionShareReady,
			Status:             metav1.ConditionFalse,
			Reason:             "SessionPaused",
			Message:            "Share link is inactive because the session is paused",
			ObservedGeneration: session.Generation,
		})
	case !ready:
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionShareReady,
			Status:             metav1.ConditionFalse,
			Reason:             "SessionNotReady",
			Message:            "Share link is inactive because the session is not running",
			ObservedGeneration: session.Generation,
		})
	default:
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionShareReady,
			Status:             metav1.ConditionTrue,
			Reason:             "Active",
			Message:            "Share link is active",
			ObservedGeneration: session.Generation,
		})
	}

	return requeueAfter, nil
}

// cleanupShare removes the share Secret and clears status/conditions.
func (r *AgentSessionReconciler) cleanupShare(ctx context.Context, session *kubeadpv1alpha1.AgentSession) error {
	logger := log.FromContext(ctx)

	secretName := ShareSecretName(session.Name)
	var existing corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: session.Namespace, Name: secretName}, &existing); err == nil {
		if metav1.IsControlledBy(&existing, session) ||
			(existing.Labels[LabelShareToken] == "true" && existing.Annotations[AnnotationShareSessionName] == session.Name) {
			logger.Info("Deleting share Secret for AgentSession", "secret", secretName)
			if err := r.Delete(ctx, &existing); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("failed to delete share Secret: %w", err)
			}
		}
	}

	// Clear share status
	session.Status.Share = nil

	// Remove share condition if it exists
	meta.RemoveStatusCondition(&session.Status.Conditions, SessionConditionShareReady)

	return nil
}

// generateShareToken generates a cryptographically random token encoded as base64url.
func generateShareToken() (string, error) {
	b := make([]byte, ShareTokenLength)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
