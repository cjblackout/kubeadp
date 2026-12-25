// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const oidcMirrorSyncInterval = 10 * time.Minute

// A2AOIDCMirror is a leader-elected runnable that mirrors the cluster
// ServiceAccount OIDC issuer and JWKS into a ConfigMap in the operator namespace.
type A2AOIDCMirror struct {
	Client            client.Client
	Clientset         kubernetes.Interface
	OperatorNamespace string
}

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (m *A2AOIDCMirror) NeedLeaderElection() bool {
	return true
}

// Start runs the initial OIDC/JWKS mirror sync and periodic refresh loop.
func (m *A2AOIDCMirror) Start(ctx context.Context) error {
	logger := log.FromContext(ctx).WithName("a2a-oidc-mirror")
	ns := m.OperatorNamespace
	if ns == "" {
		ns = os.Getenv("POD_NAMESPACE")
	}
	if ns == "" {
		ns = "kubeadp-system"
	}

	if err := m.SyncOnce(ctx, ns); err != nil {
		logging.Fail(logger, logging.LevelError, "oidc-mirror-sync:"+ns, "sync the cluster OIDC/JWKS mirror", err,
			logging.Object("ConfigMap", ns, a2a.ClusterOIDCConfigMapName), logging.Action("retry"), logging.NextRetry(oidcMirrorSyncInterval))
	}

	ticker := time.NewTicker(oidcMirrorSyncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := m.SyncOnce(ctx, ns); err != nil {
				logging.Fail(logger, logging.LevelError, "oidc-mirror-sync:"+ns, "sync the cluster OIDC/JWKS mirror", err,
					logging.Object("ConfigMap", ns, a2a.ClusterOIDCConfigMapName), logging.Action("retry"), logging.NextRetry(oidcMirrorSyncInterval))
			}
		}
	}
}

// SyncOnce fetches /.well-known/openid-configuration and /openid/v1/jwks from
// the Kubernetes API server and stores them in ClusterOIDCConfigMapName.
func (m *A2AOIDCMirror) SyncOnce(ctx context.Context, ns string) error {
	restClient := m.Clientset.Discovery().RESTClient()
	oidcRaw, err := restClient.Get().AbsPath("/.well-known/openid-configuration").DoRaw(ctx)
	if err != nil {
		return fmt.Errorf("fetch openid-configuration: %w", err)
	}
	var oidcDoc struct {
		Issuer string `json:"issuer"`
	}
	if err := json.Unmarshal(oidcRaw, &oidcDoc); err != nil {
		return fmt.Errorf("parse openid-configuration issuer: %w", err)
	}
	if oidcDoc.Issuer == "" {
		return fmt.Errorf("openid-configuration missing issuer")
	}

	jwksRaw, err := restClient.Get().AbsPath("/openid/v1/jwks").DoRaw(ctx)
	if err != nil {
		return fmt.Errorf("fetch openid jwks: %w", err)
	}
	if !json.Valid(jwksRaw) {
		return fmt.Errorf("invalid jwks JSON from apiserver")
	}

	key := types.NamespacedName{Namespace: ns, Name: a2a.ClusterOIDCConfigMapName}
	var cm corev1.ConfigMap
	err = m.Client.Get(ctx, key, &cm)
	if apierrors.IsNotFound(err) {
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      a2a.ClusterOIDCConfigMapName,
				Namespace: ns,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "kubeadp-operator",
				},
			},
			Data: map[string]string{
				a2a.ClusterOIDCIssuerKey: oidcDoc.Issuer,
				a2a.ClusterOIDCJWKSKey:   string(jwksRaw),
			},
		}
		return m.Client.Create(ctx, &cm)
	}
	if err != nil {
		return err
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	if cm.Data[a2a.ClusterOIDCIssuerKey] != oidcDoc.Issuer || cm.Data[a2a.ClusterOIDCJWKSKey] != string(jwksRaw) {
		cm.Data[a2a.ClusterOIDCIssuerKey] = oidcDoc.Issuer
		cm.Data[a2a.ClusterOIDCJWKSKey] = string(jwksRaw)
		return m.Client.Update(ctx, &cm)
	}
	return nil
}
