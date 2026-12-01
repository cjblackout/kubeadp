// Copyright Contributors to the kubeadp project

package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

var (
	// JobsTotal is a gauge tracking the number of jobs by namespace and phase.
	JobsTotal = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "kubeadp_jobs_total",
			Help: "Number of jobs by namespace and phase",
		},
		[]string{"namespace", "phase"},
	)

	// JobDurationSeconds is a histogram tracking job execution duration in seconds.
	JobDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "kubeadp_job_duration_seconds",
			Help:    "Duration of job execution in seconds",
			Buckets: prometheus.ExponentialBuckets(10, 2, 10), // 10s, 20s, 40s, ... ~2.8h
		},
		[]string{"namespace", "agent"},
	)

	// AgentCapacity is a gauge tracking remaining capacity per agent.
	AgentCapacity = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "kubeadp_agent_capacity",
			Help: "Remaining concurrent job capacity per agent (maxConcurrentJobs - running)",
		},
		[]string{"agent", "namespace"},
	)

	// AgentQueueLength is a gauge tracking the number of queued jobs per agent.
	AgentQueueLength = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "kubeadp_agent_queue_length",
			Help: "Number of queued jobs per agent",
		},
		[]string{"agent", "namespace"},
	)
)

func init() {
	metrics.Registry.MustRegister(
		JobsTotal,
		JobDurationSeconds,
		AgentCapacity,
		AgentQueueLength,
	)
}
