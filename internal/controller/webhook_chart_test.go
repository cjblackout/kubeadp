// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"os"
	"strings"
	"testing"
)

func readChartFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../charts/kubeadp/" + name)
	if err != nil {
		t.Fatalf("read chart %s: %v", name, err)
	}
	return string(b)
}

// TestWebhookChartWiring checks that the admission webhook chart wiring lines
// up: the certificate the controller provisions is the one the webhook server
// reads, so the Secret name, Service name, ValidatingWebhookConfiguration name,
// the cert-directory mount path and the controller flag values all reference the
// same values.
func TestWebhookChartWiring(t *testing.T) {
	values := readChartFile(t, "values.yaml")
	deploy := readChartFile(t, "templates/controller/deployment.yaml")
	webhook := readChartFile(t, "templates/controller/webhook.yaml")

	// The webhook values exist (port and cert directory).
	for _, want := range []string{"certDir:", "/tmp/k8s-webhook-server/serving-certs", "9443"} {
		if !strings.Contains(values, want) {
			t.Errorf("values.yaml is missing %q", want)
		}
	}

	// The deployment passes the cert directory to the webhook server flag AND
	// mounts the certificate Secret at that same directory, from the same value.
	if n := strings.Count(deploy, ".Values.webhook.certDir"); n < 2 {
		t.Errorf("the cert-dir flag and the Secret mount must both use .Values.webhook.certDir (found %d)", n)
	}
	for _, want := range []string{
		"--webhook-enabled", "--webhook-port=", "--webhook-cert-dir=",
		"--webhook-secret-name=", "--webhook-service-name=", "--webhook-config-name=",
	} {
		if !strings.Contains(deploy, want) {
			t.Errorf("deployment is missing flag %q", want)
		}
	}
	// The volume's Secret name and the --webhook-secret-name flag reference the
	// same Secret.
	if n := strings.Count(deploy, "webhook-server-cert"); n < 2 {
		t.Errorf("the volume Secret and the --webhook-secret-name flag must both reference the webhook-server-cert Secret (found %d)", n)
	}

	// The webhook resources: the Secret (cert), the Service (route) and the
	// ValidatingWebhookConfiguration, plus the Service port -> webhook port.
	for _, want := range []string{
		"kind: Secret", "kind: Service", "kind: ValidatingWebhookConfiguration",
		"webhook-server-cert", "quota-webhook", "443", ".Values.webhook.port",
	} {
		if !strings.Contains(webhook, want) {
			t.Errorf("webhook.yaml is missing %q", want)
		}
	}
}
