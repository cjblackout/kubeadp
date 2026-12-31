// Copyright Contributors to the kubeadp project

package a2a

import (
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// ClusterOIDCConfigMapName is the ConfigMap in the operator namespace
	// holding the mirrored cluster ServiceAccount OIDC issuer and JWKS.
	ClusterOIDCConfigMapName = "kubeadp-a2a-cluster-oidc"
	// ClusterOIDCIssuerKey is the ConfigMap data key for the issuer URL.
	ClusterOIDCIssuerKey = "issuer"
	// ClusterOIDCJWKSKey is the ConfigMap data key for the JWKS JSON.
	ClusterOIDCJWKSKey = "jwks.json"
)

// ClusterOIDCConfig holds the mirrored cluster ServiceAccount OIDC issuer and JWKS.
type ClusterOIDCConfig struct {
	Issuer string          `json:"issuer"`
	JWKS   json.RawMessage `json:"jwks"`
}

// LoadClusterOIDC reads the mirrored cluster ServiceAccount issuer and JWKS
// from the operator ConfigMap so policy bundles can embed them.
func LoadClusterOIDC(ctx context.Context, c client.Reader, operatorNamespace string) (*ClusterOIDCConfig, error) {
	if operatorNamespace == "" {
		operatorNamespace = "kubeadp-system"
	}
	var cm corev1.ConfigMap
	if err := c.Get(ctx, types.NamespacedName{Namespace: operatorNamespace, Name: ClusterOIDCConfigMapName}, &cm); err != nil {
		return nil, fmt.Errorf("get cluster OIDC ConfigMap %s/%s: %w", operatorNamespace, ClusterOIDCConfigMapName, err)
	}
	issuer := cm.Data[ClusterOIDCIssuerKey]
	jwks := cm.Data[ClusterOIDCJWKSKey]
	if issuer == "" || jwks == "" {
		return nil, fmt.Errorf("cluster OIDC ConfigMap %s/%s is incomplete", operatorNamespace, ClusterOIDCConfigMapName)
	}
	return &ClusterOIDCConfig{
		Issuer: issuer,
		JWKS:   json.RawMessage(jwks),
	}, nil
}
