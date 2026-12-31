// Copyright Contributors to the kubeadp project

package main

import (
	"os"
	"strings"

	"github.com/open-policy-agent/cert-controller/pkg/rotator"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// webhookCertificateReady reports whether the admission webhook serving
// certificate is in place (1) or not (0). The controller is never blocked by a
// missing certificate; it is reflected here and in the logs instead.
var webhookCertificateReady = prometheus.NewGauge(
	prometheus.GaugeOpts{
		Name: "kubeadp_webhook_certificate_ready",
		Help: "Whether the admission webhook serving certificate is in place (1) or not (0)",
	},
)

func init() {
	metrics.Registry.MustRegister(webhookCertificateReady)
}

// buildWebhookCertRotator builds the cert-controller rotator that provisions
// and rotates the admission webhook serving certificate. The certificate is
// written to the Secret the controller pod mounts read-only at the webhook cert
// directory (the kubelet syncs it), and the CA is injected into the
// ValidatingWebhookConfiguration named by --webhook-config-name. The rotator
// closes IsReady once the certificate is ready; the webhook server is started
// only after that, because the controller-runtime webhook server stops the
// manager while the certificate files are missing.
func buildWebhookCertRotator() *rotator.CertRotator {
	serviceDNS := webhookServiceName + "." + webhookNamespace + ".svc"
	rotor := &rotator.CertRotator{
		SecretKey:      types.NamespacedName{Namespace: webhookNamespace, Name: webhookSecretName},
		CertDir:        webhookCertDir,
		CAName:         "kubeadp-quota-webhook-ca",
		CAOrganization: "kubeadp",
		DNSName:        serviceDNS,
		ExtraDNSNames: []string{
			serviceDNS + ".cluster.local",
			"localhost",
		},
		IsReady:               make(chan struct{}),
		RequireLeaderElection: false,
	}
	if webhookConfigName != "" {
		rotor.Webhooks = []rotator.WebhookInfo{{Name: webhookConfigName, Type: rotator.Validating}}
	}
	return rotor
}

// resolveWebhookNamespace fills the webhook namespace from the flag, the
// POD_NAMESPACE environment variable or the service account mount.
func resolveWebhookNamespace() string {
	if webhookNamespace != "" {
		return webhookNamespace
	}
	if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
		return ns
	}
	if b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil {
		if ns := strings.TrimSpace(string(b)); ns != "" {
			return ns
		}
	}
	return "default"
}
