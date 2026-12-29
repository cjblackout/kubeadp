// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
)

// writeTestCert writes a self-signed certificate with the given serial number
// to dir/tls.crt and dir/tls.key, and returns the parseable certificate.
func writeTestCert(t *testing.T, dir string, serial int64) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "kubeadp-server-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"kubeadp-server.kubeadp-system.svc.cluster.local"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(dir, "tls.crt"), certPEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tls.key"), keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	return cert
}

// startTLSServer builds an https.Server wired the same way as the kubeadp
// server (certwatcher-backed GetCertificate) and returns the started certwatcher
// and the listener port.
func startTLSServer(t *testing.T, dir string) (*certwatcher.CertWatcher, int) {
	t.Helper()
	tlsConfig, cw, err := newServerTLSConfig(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		t.Fatalf("newServerTLSConfig: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	watchErr := make(chan error, 1)
	go func() {
		if err := cw.Start(ctx); err != nil && ctx.Err() == nil {
			watchErr <- err
		}
	}()

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "ok")
	})}
	srv.TLSConfig = tlsConfig
	serveErr := make(chan error, 1)
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && err != http.ErrServerClosed {
			serveErr <- err
		}
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		cancel()
		for _, ch := range []chan error{serveErr, watchErr} {
			select {
			case err := <-ch:
				t.Errorf("server/certwatcher returned error: %v", err)
			case <-time.After(2 * time.Second):
			}
		}
	})

	return cw, ln.Addr().(*net.TCPAddr).Port
}

// servedByPeer connects over TLS without verifying (so the served certificate
// can be read regardless of trust) and returns the server's leaf certificate.
func servedByPeer(t *testing.T, port int) *x509.Certificate {
	t.Helper()
	conn, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port), &tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // reading the served cert, not authenticating
		ServerName:         "kubeadp-server.kubeadp-system.svc.cluster.local",
	})
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	defer conn.Close()
	return conn.ConnectionState().PeerCertificates[0]
}

func TestServerServesTLS(t *testing.T) {
	dir := t.TempDir()
	first := writeTestCert(t, dir, 1)
	_, port := startTLSServer(t, dir)

	// Trust the served certificate via a CA pool and request the endpoint over
	// TLS: the server must answer when its certificate is trusted.
	pool := x509.NewCertPool()
	pool.AddCert(first)

	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "kubeadp-server.kubeadp-system.svc.cluster.local"},
	}}
	resp, err := client.Get(fmt.Sprintf("https://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatalf("https get with trusted CA: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
}

func TestServerServesNewCertWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	writeTestCert(t, dir, 1)
	_, port := startTLSServer(t, dir)

	// The server initially presents the first certificate.
	if got := servedByPeer(t, port).SerialNumber.Int64(); got != 1 {
		t.Fatalf("initial served cert serial = %d, want 1", got)
	}

	// Replace the certificate on disk and wait for the certwatcher to reload it
	// without restarting the listener.
	second := writeTestCert(t, dir, 2)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if served := servedByPeer(t, port); served.SerialNumber.Int64() == 2 {
			if !served.Equal(second) {
				t.Fatalf("reloaded cert does not match the new one")
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("server never switched to the new certificate without a restart")
}

func TestServerTLSOffByDefault(t *testing.T) {
	// The TLS config helper is only engaged when a certificate path is given;
	// empty paths fail, which keeps the server on plain HTTP by default.
	if _, _, err := newServerTLSConfig("", ""); err == nil {
		t.Fatalf("newServerTLSConfig with empty paths should error, got nil")
	}
}
