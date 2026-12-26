// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	apiServerWaitTimeout  = 10 * time.Minute
	apiServerProbeTimeout = 10 * time.Second
)

// apiServerBackoff is the pause between two attempts to reach the API server.
var apiServerBackoff = wait.Backoff{Duration: time.Second, Factor: 2, Jitter: 0.1, Steps: 6, Cap: 30 * time.Second}

// waitForAPIServer returns once the Kubernetes API server answers, so that a
// short outage while the controller starts does not end the process. Meanwhile
// it serves the probes on probeAddr: alive, but not ready.
func waitForAPIServer(ctx context.Context, cfg *rest.Config, probeAddr string) error {
	probeCfg := rest.CopyConfig(cfg)
	probeCfg.Timeout = apiServerProbeTimeout
	clientset, err := kubernetes.NewForConfig(probeCfg)
	if err != nil {
		return fmt.Errorf("create the Kubernetes client: %w", err)
	}
	if probeAddr != "" && probeAddr != "0" {
		stop := serveWaitingProbes(probeAddr)
		defer stop()
	}

	ctx, cancel := context.WithTimeout(ctx, apiServerWaitTimeout)
	defer cancel()
	var lastErr error
	err = apiServerBackoff.DelayFunc().Until(ctx, true, true, func(context.Context) (bool, error) {
		_, lastErr = clientset.Discovery().ServerVersion()
		if lastErr == nil || apierrors.IsForbidden(lastErr) || apierrors.IsUnauthorized(lastErr) {
			return true, nil
		}
		setupLog.Info("waiting for the Kubernetes API server", "error", lastErr.Error())
		return false, nil
	})
	if err != nil {
		return errors.Join(err, lastErr)
	}
	return nil
}

// waitingProbes answers the probes of a controller that is not started yet.
func waitingProbes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "waiting for the Kubernetes API server", http.StatusServiceUnavailable)
	})
	return mux
}

// serveWaitingProbes serves waitingProbes on addr until the returned function is
// called; the manager then listens on the same address.
func serveWaitingProbes(addr string) func() {
	srv := &http.Server{Addr: addr, Handler: waitingProbes(), ReadHeaderTimeout: 5 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			logging.Log(setupLog, logging.LevelError, "serve the probes while waiting for the Kubernetes API server", err,
				logging.Object("Command", "", "controller"), logging.Action("gave-up"))
		}
	}()
	return func() {
		_ = srv.Close()
		<-done
	}
}
