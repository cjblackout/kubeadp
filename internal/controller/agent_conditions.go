// Copyright Contributors to the kubeadp project

package controller

// AgentConditionReady reports whether the Agent is usable. It follows
// status.ready: a current init container failure overrides it with reason
// InitFailed; otherwise the condition is True with reason Ready, or False
// with reason Suspended, DeploymentNotFound, DeploymentNotReady or
// WorkerNotReady, mirroring why status.ready is false.
const AgentConditionReady = "Ready"
