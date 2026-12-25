// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// AgentSyncStaleThreshold is how long an Agent may go without a successful
	// worker sync before WorkerSyncStale is raised.
	AgentSyncStaleThreshold = 2 * time.Minute

	// AgentDefaultSyncInterval is the normal sync interval for a healthy Agent.
	AgentDefaultSyncInterval = 30 * time.Second

	// AgentFastSyncInterval is used when the Agent is starting or unreachable.
	AgentFastSyncInterval = 5 * time.Second
)

// AgentStateInput is the pure input to decideAgentState.
type AgentStateInput struct {
	Now               time.Time
	Suspended         bool
	Deleting          bool
	DeploymentReady   bool
	PodUID            string
	ObservedPodUID    string
	WorkerReachable   bool
	LastSyncTime      *time.Time
	UnreachableSince  *time.Time
	WorkerBootID      string
	ObservedBootID    string
	WorkerVersion     string
	OperatorVersion   string
	WorkerFeatures    []string
	RequiredFeatures  []string
	CapabilitiesCount int
}

// AgentStateDecision is the pure output of decideAgentState.
type AgentStateDecision struct {
	Ready             bool
	PodRestarted      bool
	BootIDChanged     bool
	SyncStale         bool
	VersionSkew       bool
	VersionSkewDetail string
	MissingFeatures   []string
	ShouldRequeueJobs bool
	RequeueAfter      time.Duration
	Reason            string
	Message           string
}

// decideAgentState is a pure decision function for Agent readiness, restart
// detection, sync staleness, and N-1/N+1 version/capability skew tolerance.
func decideAgentState(in AgentStateInput) AgentStateDecision {
	if in.Deleting {
		return AgentStateDecision{
			Ready:   false,
			Reason:  "Deleting",
			Message: "Agent is being deleted",
		}
	}

	if in.Suspended {
		return AgentStateDecision{
			Ready:        false,
			RequeueAfter: AgentDefaultSyncInterval,
			Reason:       kubeadpReasonSuspended(),
			Message:      "Agent is suspended",
		}
	}

	podRestarted := in.PodUID != "" && in.ObservedPodUID != "" && in.PodUID != in.ObservedPodUID
	bootChanged := in.WorkerBootID != "" && in.ObservedBootID != "" && in.WorkerBootID != in.ObservedBootID

	skew, skewDetail := checkVersionSkew(in.OperatorVersion, in.WorkerVersion)
	missing := missingFeatures(in.WorkerFeatures, in.RequiredFeatures)

	if !in.DeploymentReady {
		return AgentStateDecision{
			Ready:             false,
			PodRestarted:      podRestarted,
			BootIDChanged:     bootChanged,
			SyncStale:         isAgentSyncStale(in),
			VersionSkew:       skew,
			VersionSkewDetail: skewDetail,
			MissingFeatures:   missing,
			ShouldRequeueJobs: podRestarted || bootChanged,
			RequeueAfter:      AgentFastSyncInterval,
			Reason:            "DeploymentNotReady",
			Message:           "Agent deployment is not ready",
		}
	}

	if !in.WorkerReachable {
		return AgentStateDecision{
			Ready:             false,
			PodRestarted:      podRestarted,
			BootIDChanged:     bootChanged,
			SyncStale:         isAgentSyncStale(in),
			VersionSkew:       skew,
			VersionSkewDetail: skewDetail,
			MissingFeatures:   missing,
			ShouldRequeueJobs: podRestarted || bootChanged,
			RequeueAfter:      AgentFastSyncInterval,
			Reason:            "WorkerUnreachable",
			Message:           "The runtime API is not reachable",
		}
	}

	return AgentStateDecision{
		Ready:             true,
		PodRestarted:      podRestarted,
		BootIDChanged:     bootChanged,
		SyncStale:         false,
		VersionSkew:       skew,
		VersionSkewDetail: skewDetail,
		MissingFeatures:   missing,
		ShouldRequeueJobs: podRestarted || bootChanged,
		RequeueAfter:      AgentDefaultSyncInterval,
		Reason:            "Ready",
		Message:           "Agent deployment and runtime are ready",
	}
}

func kubeadpReasonSuspended() string {
	return "Suspended"
}

func isAgentSyncStale(in AgentStateInput) bool {
	if in.LastSyncTime != nil {
		return in.Now.Sub(*in.LastSyncTime) > AgentSyncStaleThreshold
	}
	if in.UnreachableSince != nil {
		return in.Now.Sub(*in.UnreachableSince) > AgentSyncStaleThreshold
	}
	return false
}

// checkVersionSkew compares major.minor versions between operator and worker.
// Empty or unparseable versions (e.g. "dev") are treated as unknown (no skew).
func checkVersionSkew(operatorVer, workerVer string) (bool, string) {
	opMaj, opMin, ok1 := parseMajorMinor(operatorVer)
	wkMaj, wkMin, ok2 := parseMajorMinor(workerVer)
	if !ok1 || !ok2 {
		return false, ""
	}
	if opMaj != wkMaj {
		return true, fmt.Sprintf("major version skew: operator=%s server=%s", operatorVer, workerVer)
	}
	diff := opMin - wkMin
	if diff < 0 {
		diff = -diff
	}
	if diff > 1 {
		return true, fmt.Sprintf("minor version skew > 1: operator=%s server=%s", operatorVer, workerVer)
	}
	return false, ""
}

func parseMajorMinor(v string) (int, int, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if v == "" {
		return 0, 0, false
	}
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return maj, min, true
}

func missingFeatures(have, required []string) []string {
	if len(required) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(have))
	for _, f := range have {
		set[f] = struct{}{}
	}
	var missing []string
	for _, req := range required {
		if _, ok := set[req]; !ok {
			missing = append(missing, req)
		}
	}
	return missing
}
