// Copyright Contributors to the kubeadp project

package main

import (
	"fmt"
	"slices"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	ctrlzap "sigs.k8s.io/controller-runtime/pkg/log/zap"
)

// logLevel is the minimum severity the control-plane components emit, bound
// to the --log-level flag of each command. The default is info: detail lines
// (V(1)) are hidden unless the operator chooses debug.
var logLevel = "info"

// logLevelZap is the resolved zap threshold for logLevel, filled by
// resolveLogLevel so a bad flag fails startup instead of being ignored.
var logLevelZap zapcore.Level = zapcore.Level(0)

// resolveLogLevel validates logLevel and stores the zap threshold. It must be
// called before the logger is built. logr debug (V(1)) is zap -1, info is 0,
// warn is 1 and error is 2, so the thresholds are debug:-1, info:0, warn:1,
// error:2.
func resolveLogLevel() error {
	switch strings.ToLower(logLevel) {
	case "debug":
		logLevelZap = zapcore.Level(-1)
	case "info":
		logLevelZap = zapcore.Level(0)
	case "warn":
		logLevelZap = zapcore.Level(1)
	case "error":
		logLevelZap = zapcore.Level(2)
	default:
		return fmt.Errorf("invalid --log-level %q (want debug, info, warn or error)", logLevel)
	}
	return nil
}

// structuredLogOptions returns the zap options the control plane (controller,
// server, tracker-bridge) uses to log. Every line is a single JSON object so
// the Logs page in the console can parse it into time, level, component and
// text. The encoder keeps stable keys: ts for the time, level for the
// severity, logger for the component (the logr name) and msg for the text;
// any other field a call site adds is shown when a row is opened.
//
// Kubernetes objects are expanded into apiVersion, kind, namespace and name
// fields, which is how the Object column is derived. The level is the
// --log-level threshold: detail lines (V(1)) are visible only at debug, so a
// quiet system stays quiet.
func structuredLogOptions() *ctrlzap.Options {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "ts"
	encoderConfig.EncodeTime = zapcore.RFC3339NanoTimeEncoder
	encoderConfig.EncodeLevel = zapcore.LowercaseLevelEncoder

	return &ctrlzap.Options{
		Development: false,
		Level:       logLevelZap,
		Encoder:     zapcore.NewJSONEncoder(encoderConfig),
		ZapOpts: []zap.Option{zap.WrapCore(func(core zapcore.Core) zapcore.Core {
			return &objectOnceCore{Core: core}
		})},
	}
}

// objectOnceCore writes the object of a reconcile line once. controller-runtime
// names it three times (a field named after the kind, namespace and name, and
// the group) and adds the id of the reconcile, which only helps to follow a
// single reconcile: that id stays on debug, warn and error lines. The fields of
// a derived logger are held back until a line is written, because they are
// encoded and can no longer be removed after With.
type objectOnceCore struct {
	zapcore.Core
	fields []zapcore.Field
}

func (c *objectOnceCore) With(fields []zapcore.Field) zapcore.Core {
	return &objectOnceCore{Core: c.Core, fields: append(slices.Clip(c.fields), fields...)}
}

func (c *objectOnceCore) Check(entry zapcore.Entry, checked *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return checked.AddCore(entry, c)
	}
	return checked
}

func (c *objectOnceCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	all := append(slices.Clip(c.fields), fields...)
	last := make(map[string]int, len(all))
	kind := ""
	for i, f := range all {
		last[f.Key] = i
		if f.Key == "controllerKind" {
			kind = f.String
		}
	}
	out := make([]zapcore.Field, 0, len(all))
	for i, f := range all {
		switch {
		case last[f.Key] != i, // a later field of the same name wins
			f.Key == "controllerGroup",
			kind != "" && f.Key == kind,
			kind != "" && (f.Key == "objectKind" || f.Key == "objectName") && c.isReconciled(all, last, kind),
			f.Key == "reconcileID" && entry.Level == zapcore.InfoLevel:
			continue
		}
		out = append(out, f)
	}
	return c.Core.Write(entry, out)
}

// isReconciled reports whether the object a line names is the reconciled one.
func (c *objectOnceCore) isReconciled(all []zapcore.Field, last map[string]int, kind string) bool {
	k, hasKind := last["objectKind"]
	n, hasName := last["objectName"]
	name, reconciled := last["name"]
	return hasKind && hasName && reconciled && all[k].String == kind && all[n].String == all[name].String
}
