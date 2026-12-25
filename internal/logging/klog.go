// Copyright Contributors to the kubeadp project

package logging

import (
	"github.com/go-logr/logr"
	"k8s.io/klog/v2"
)

// BridgeKlog routes the klog output of the libraries (client-go,
// controller-runtime internals) through the same JSON logger the components
// use, so the log keeps one format. The lines are capped at debug verbosity,
// so a library's V(2) call is printed as debug instead of an unnamed level.
// Call it once at startup, after the root logger is installed.
func BridgeKlog(logger logr.Logger) {
	klog.SetLogger(CapLevels(logger))
}
