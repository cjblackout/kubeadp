// Copyright Contributors to the KubeOpenCode project

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrustedRealIPMiddleware(t *testing.T) {
	t.Run("ignores spoofed True-Client-IP and X-Forwarded-For when no trusted proxies configured", func(t *testing.T) {
		var gotRemoteAddr string
		mw := trustedRealIPMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotRemoteAddr = r.RemoteAddr
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/s/tok/info", nil)
		req.RemoteAddr = "198.51.100.99:54321"
		req.Header.Set("True-Client-IP", "10.0.0.1")
		req.Header.Set("X-Real-IP", "10.0.0.1")
		req.Header.Set("X-Forwarded-For", "10.0.0.1")

		mw.ServeHTTP(httptest.NewRecorder(), req)
		if gotRemoteAddr != "198.51.100.99:54321" {
			t.Fatalf("expected RemoteAddr unchanged, got %q", gotRemoteAddr)
		}
	})

	t.Run("extracts rightmost untrusted X-Forwarded-For IP when peer is trusted proxy", func(t *testing.T) {
		var gotRemoteAddr string
		trusted := parseTrustedProxyCIDRs([]string{"10.0.0.0/8"})
		mw := trustedRealIPMiddleware(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotRemoteAddr = r.RemoteAddr
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/s/tok/info", nil)
		req.RemoteAddr = "10.1.2.3:443"
		req.Header.Set("True-Client-IP", "192.0.2.1")
		req.Header.Set("X-Forwarded-For", "192.0.2.1, 203.0.113.5, 10.9.9.9")

		mw.ServeHTTP(httptest.NewRecorder(), req)
		if gotRemoteAddr != "203.0.113.5" {
			t.Fatalf("expected rightmost untrusted IP 203.0.113.5, got %q", gotRemoteAddr)
		}
	})
}
