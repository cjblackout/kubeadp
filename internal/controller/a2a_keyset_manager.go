// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"os"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/cjblackout/kubeadp/internal/a2a"
)

// A2AKeysetManager is a leader-elected runnable that initializes and rotates
// the operator's Ed25519 signing keyset stored in a Kubernetes Secret.
type A2AKeysetManager struct {
	Client           client.Client
	Namespace        string
	SecretName       string
	RotationInterval time.Duration
	OverlapWindow    time.Duration
	CheckInterval    time.Duration
}

// NeedLeaderElection ensures only the active controller leader mutates the signing Secret.
func (m *A2AKeysetManager) NeedLeaderElection() bool {
	return true
}

// Start runs the initial keyset sync and periodic rotation loop.
func (m *A2AKeysetManager) Start(ctx context.Context) error {
	logger := log.FromContext(ctx).WithName("a2a-keyset-manager")
	ns := m.Namespace
	if ns == "" {
		ns = os.Getenv("POD_NAMESPACE")
	}
	if ns == "" {
		ns = "kubeadp-system"
	}
	secretName := m.SecretName
	if secretName == "" {
		secretName = a2a.DefaultSigningSecretName
	}
	rot := m.RotationInterval
	if rot <= 0 {
		rot = a2a.DefaultRotationInterval
	}
	overlap := m.OverlapWindow
	if overlap <= 0 {
		overlap = a2a.DefaultOverlapWindow
	}
	check := m.CheckInterval
	if check <= 0 {
		check = 15 * time.Minute
	}

	if err := m.ReconcileOnce(ctx, ns, secretName, rot, overlap, time.Now()); err != nil {
		logger.Error(err, "initial a2a signing keyset sync failed")
	}

	ticker := time.NewTicker(check)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			if err := m.ReconcileOnce(ctx, ns, secretName, rot, overlap, now); err != nil {
				logger.Error(err, "periodic a2a signing keyset sync failed")
			}
		}
	}
}

// ReconcileOnce ensures the signing Secret exists and has an active, non-expired key.
func (m *A2AKeysetManager) ReconcileOnce(ctx context.Context, ns, secretName string, rot, overlap time.Duration, now time.Time) error {
	var sec corev1.Secret
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: secretName}, &sec)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}

	var ks *a2a.Keyset
	if apierrors.IsNotFound(err) {
		ks = &a2a.Keyset{}
	} else {
		ks, err = a2a.ParseKeyset(sec.Data[a2a.DefaultSigningSecretKey])
		if err != nil {
			return err
		}
	}

	changed, err := ks.EnsureActive(now, rot, overlap)
	if err != nil {
		return err
	}
	if !changed && !apierrors.IsNotFound(err) && sec.Name != "" {
		return nil
	}

	raw, err := ks.Marshal()
	if err != nil {
		return err
	}

	if sec.Name == "" {
		sec = corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      secretName,
				Namespace: ns,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "kubeadp-controller",
					"kubeadp.io/component":         "a2a-signing-keys",
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				a2a.DefaultSigningSecretKey: raw,
			},
		}
		return m.Client.Create(ctx, &sec)
	}

	if sec.Data == nil {
		sec.Data = make(map[string][]byte)
	}
	sec.Data[a2a.DefaultSigningSecretKey] = raw
	return m.Client.Update(ctx, &sec)
}
