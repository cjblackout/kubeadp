// Copyright Contributors to the kubeadp project

package main

import (
	"os"
)

// Common environment variable names shared across subcommands
const (
	envWorkspaceDir = "WORKSPACE_DIR"
)

// Environment variable names for context-init
const (
	envConfigMapPath = "CONFIGMAP_PATH"
	envFileMappings  = "FILE_MAPPINGS"
	envDirMappings   = "DIR_MAPPINGS"
)

// getEnvOrDefault returns the value of the environment variable specified by key,
// or defaultValue if the environment variable is not set or empty.
func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
