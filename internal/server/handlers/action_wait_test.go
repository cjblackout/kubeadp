// Copyright Contributors to the kubeadp project

package handlers

func init() {
	// Unit tests have no controller that executes actions; do not wait for results.
	actionResultWait = 0
}
