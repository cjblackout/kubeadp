// Copyright Contributors to the kubeadp project

package main

import (
	"os"
	"strings"

	"github.com/go-logr/logr"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	ctrlzap "sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/cjblackout/kubeadp/internal/logging"
)

// terminationMessageFile is the path Kubernetes reads a container's
// termination message from; the API server defaults every container to it.
const terminationMessageFile = "/dev/termination-log"

// initLogger returns the JSON logger the one-shot commands (the init
// containers and the pre-delete and preflight hooks) log through. One JSON
// object per line keeps their output parseable by the same pipeline as the
// control plane logs.
func initLogger(component string) logr.Logger {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "ts"
	encoderConfig.EncodeTime = zapcore.RFC3339NanoTimeEncoder
	encoderConfig.EncodeLevel = zapcore.LowercaseLevelEncoder
	logger := logging.CapLevels(ctrlzap.New(ctrlzap.UseFlagOptions(&ctrlzap.Options{
		Development: false,
		Level:       zapcore.Level(0),
		Encoder:     zapcore.NewJSONEncoder(encoderConfig),
	})))
	logging.SetBase(logger)
	return logger.WithName(component)
}

// initFail reports the failure of a one-shot command: one JSON error line,
// the masked reason in the termination message the agent condition reads,
// then exit status 1 so the init container or hook fails.
func initFail(logger logr.Logger, msg string, err error) {
	logging.Log(logger, logging.LevelError, msg, err,
		logging.Object("Command", "", msg), logging.Action("gave-up"))
	writeTerminationMessage(logging.ErrorValue(err))
	os.Exit(1)
}

// writeTerminationMessage writes the reason into the container termination
// message so kubectl describe and the agent condition show why the container
// failed. Best effort: the path only exists inside a container, and a failed
// write must not hide the error line the command already printed.
func writeTerminationMessage(reason string) {
	_ = os.WriteFile(terminationMessageFile, []byte(strings.ReplaceAll(reason, "\n", "; ")), 0o644)
}
