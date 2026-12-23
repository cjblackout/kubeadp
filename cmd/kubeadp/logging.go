// Copyright Contributors to the kubeadp project

package main

import (
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	ctrlzap "sigs.k8s.io/controller-runtime/pkg/log/zap"
)

// structuredLogOptions returns the zap options the control plane (controller,
// server, tracker-bridge) uses to log. Every line is a single JSON object so
// the Logs page in the console can parse it into time, level, component and
// text. The encoder keeps stable keys: ts for the time, level for the
// severity, logger for the component (the logr name) and msg for the text;
// any other field a call site adds is shown when a row is opened.
//
// Kubernetes objects are expanded into apiVersion, kind, namespace and name
// fields, which is how the Object column is derived. The level stays at V(2)
// so request and reconcile detail lines (V(1)) remain visible; V(2) is used
// rather than V(1) because the production config only skips its log sampler
// when verbosity reaches V(2), and no V(2) log calls exist.
func structuredLogOptions() *ctrlzap.Options {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "ts"
	encoderConfig.EncodeTime = zapcore.RFC3339NanoTimeEncoder
	encoderConfig.EncodeLevel = zapcore.LowercaseLevelEncoder

	return &ctrlzap.Options{
		Development: false,
		Level:       zapcore.Level(-2),
		Encoder:     zapcore.NewJSONEncoder(encoderConfig),
	}
}
