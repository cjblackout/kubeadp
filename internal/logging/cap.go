// Copyright Contributors to the kubeadp project

package logging

import (
	"github.com/go-logr/logr"
)

// maxVerbosity is the highest logr verbosity that is logged. The libraries
// trace from level 4 on, and from level 8 on they print whole request and
// response bodies, Secrets included.
const maxVerbosity = 2

// capSink caps the logr level of a line. logr verbosity above debug would be
// printed by the zap backend as "Level(-2)" and friends instead of a named
// level, so the root logger and the klog bridge cap every info level at 1
// (debug); error lines pass unchanged.
type capSink struct {
	sink logr.LogSink
	max  int
}

func (s *capSink) Init(ri logr.RuntimeInfo) { s.sink.Init(ri) }

func (s *capSink) Enabled(level int) bool {
	return level <= maxVerbosity && s.sink.Enabled(min(level, s.max))
}

func (s *capSink) Info(level int, msg string, kv ...any) {
	if level > maxVerbosity {
		return
	}
	s.sink.Info(min(level, s.max), msg, kv...)
}

func (s *capSink) Error(err error, msg string, kv ...any) {
	s.sink.Error(err, msg, kv...)
}

func (s *capSink) WithValues(kv ...any) logr.LogSink {
	return &capSink{sink: s.sink.WithValues(kv...), max: s.max}
}

func (s *capSink) WithName(name string) logr.LogSink {
	return &capSink{sink: s.sink.WithName(name), max: s.max}
}

func (s *capSink) WithCallDepth(depth int) logr.LogSink {
	if cds, ok := s.sink.(logr.CallDepthLogSink); ok {
		return &capSink{sink: cds.WithCallDepth(depth), max: s.max}
	}
	return s
}

var _ logr.LogSink = (*capSink)(nil)

// CapLevels returns a logger that logs verbosity 2 as debug, so no line is
// printed with an unnamed level, and drops every higher verbosity. Error lines pass
// unchanged.
func CapLevels(logger logr.Logger) logr.Logger {
	sink := logger.GetSink()
	if sink == nil {
		return logger
	}
	return logr.New(&capSink{sink: sink, max: int(LevelDebug)})
}
