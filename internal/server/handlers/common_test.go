// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestValidateServerURL(t *testing.T) {
	// The guard is strict outside the fake-worker tests.
	allowLoopbackWorkers = false
	t.Cleanup(func() { allowLoopbackWorkers = true })

	tests := []struct {
		name          string
		url           string
		clusterDomain string
		wantErr       bool
	}{
		{
			name:          "valid cluster-local URL",
			url:           "http://my-agent.default.svc.cluster.local:4096",
			clusterDomain: "cluster.local",
			wantErr:       false,
		},
		{
			name:          "valid URL with custom port",
			url:           "http://agent.kubeadp-system.svc.cluster.local:8080",
			clusterDomain: "cluster.local",
			wantErr:       false,
		},
		{
			name:          "https scheme rejected",
			url:           "https://my-agent.default.svc.cluster.local:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "ftp scheme rejected",
			url:           "ftp://my-agent.default.svc.cluster.local:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "file scheme rejected",
			url:           "file:///etc/passwd",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "external host rejected",
			url:           "http://evil.example.com:4096",
			clusterDomain: "example.com",
			wantErr:       true,
		},
		{
			name:          "localhost rejected",
			url:           "http://localhost:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "IP address rejected",
			url:           "http://10.0.0.1:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "metadata endpoint rejected",
			url:           "http://169.254.169.254",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "userinfo rejected",
			url:           "http://user:pass@my-agent.default.svc.cluster.local:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "empty URL rejected",
			url:           "",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "partial cluster.local suffix rejected",
			url:           "http://evil.cluster.local:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "svc.cluster.local without service name",
			url:           "http://svc.cluster.local:4096",
			clusterDomain: "cluster.local",
			wantErr:       true,
		},
		{
			name:          "valid custom cluster URL",
			url:           "http://my-agent.default.svc.custom.local:4096",
			clusterDomain: "custom.local",
			wantErr:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateServerURL(tt.url, tt.clusterDomain)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateServerURL(%q) error = %v, wantErr %v", tt.url, err, tt.wantErr)
			}
		})
	}
}

func TestWriteWorkerError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{
			name:       "501 Not Implemented passes through",
			err:        &kubeadp.APIError{Status: http.StatusNotImplemented, Message: "unsupported"},
			wantStatus: http.StatusNotImplemented,
		},
		{
			name:       "404 Not Found passes through",
			err:        &kubeadp.APIError{Status: http.StatusNotFound, Message: "not found"},
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "500 Internal Server Error maps to 502 Bad Gateway",
			err:        &kubeadp.APIError{Status: http.StatusInternalServerError, Message: "boom"},
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "503 Service Unavailable passes through",
			err:        &kubeadp.APIError{Status: http.StatusServiceUnavailable, Message: "not_ready"},
			wantStatus: http.StatusServiceUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeWorkerError(rec, tt.err)
			if rec.Code != tt.wantStatus {
				t.Errorf("writeWorkerError() status = %d, want %d", rec.Code, tt.wantStatus)
			}
		})
	}
}

func TestWriteWorkerErrorHidesTheAddressOfAnUnreachableAgent(t *testing.T) {
	rec := httptest.NewRecorder()
	writeWorkerError(rec, fmt.Errorf("executing request: %w", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "worker_unreachable") || strings.Contains(rec.Body.String(), "refused") {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestWriteWorkerErrorSurfacesWorkerCode(t *testing.T) {
	rec := httptest.NewRecorder()
	writeWorkerError(rec, &kubeadp.APIError{
		Status:  http.StatusNotImplemented,
		Code:    "unsupported",
		Message: "OpenCode uses provider API keys in its configuration",
	})
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotImplemented)
	}
	var body types.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Code != "unsupported" {
		t.Errorf("body.code = %v, want the worker's semantic code %q", body.Code, "unsupported")
	}
	if body.Error != "WorkerError" {
		t.Errorf("body.error = %q, want %q", body.Error, "WorkerError")
	}
}
