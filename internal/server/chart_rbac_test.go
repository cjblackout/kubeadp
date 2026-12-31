// Copyright Contributors to the kubeadp project

package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every CRD shipped by the chart must be readable by the controller and the
// server, or their informer caches never start.
func TestChartRBACCoversEveryCRD(t *testing.T) {
	chart := filepath.Join("..", "..", "charts", "kubeadp")
	crds, err := filepath.Glob(filepath.Join(chart, "crds", "kubeadp.io_*.yaml"))
	if err != nil || len(crds) == 0 {
		t.Fatalf("no CRDs found: %v", err)
	}
	for _, role := range []string{"rbac/controller-clusterrole.yaml", "server/clusterrole.yaml"} {
		data, err := os.ReadFile(filepath.Join(chart, "templates", filepath.FromSlash(role)))
		if err != nil {
			t.Fatal(err)
		}
		for _, crd := range crds {
			plural := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(crd), "kubeadp.io_"), ".yaml")
			if !regexp.MustCompile(`(?m)(^\s*- |")` + plural + `("|\s*$)`).Match(data) {
				t.Errorf("%s grants nothing on %s", role, plural)
			}
		}
	}
}
