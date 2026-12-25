// Copyright Contributors to the kubeadp project

package controller

// AgentConditionReady reports whether the Agent is usable. The engine guard
// and pod readiness write it alongside status.ready.
const AgentConditionReady = "Ready"
