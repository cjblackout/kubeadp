// Copyright Contributors to the kubeadp project

package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"

	"github.com/cjblackout/kubeadp/internal/logging"
)

// Environment variable names for url-fetch
const (
	envURLSource   = "URL_SOURCE"
	envURLTarget   = "URL_TARGET"
	envURLHeaders  = "URL_HEADERS"
	envURLTimeout  = "URL_TIMEOUT"
	envURLInsecure = "URL_INSECURE"
	envURLMode     = "URL_MODE"
	// Auth credentials from Secret (mounted as env vars)
	envURLToken    = "URL_AUTH_TOKEN"    //nolint:gosec // This is an env var name, not a credential
	envURLUsername = "URL_AUTH_USERNAME" //nolint:gosec // This is an env var name, not a credential
	envURLPassword = "URL_AUTH_PASSWORD" //nolint:gosec // This is an env var name, not a credential
)

// Default values for url-fetch
const (
	defaultURLTimeout = 30 // seconds
)

func init() {
	rootCmd.AddCommand(urlFetchCmd)
}

var urlFetchCmd = &cobra.Command{
	Use:   "url-fetch",
	Short: "Fetch content from a URL and write to a file",
	Long: `url-fetch fetches content from a remote HTTP/HTTPS URL and writes it to a target file.

This command is used as an init container to fetch the URL contexts of an Agent.

Environment variables:
  URL_SOURCE        The URL to fetch content from (required)
  URL_TARGET        Target file path to write content to (required)
  URL_HEADERS       JSON object of HTTP headers to include, e.g., {"X-Custom": "value"}
  URL_TIMEOUT       Request timeout in seconds (default: 30)
  URL_INSECURE      Set to "true" to skip TLS certificate verification
  URL_MODE          Octal mode of the file, e.g., 644
  URL_AUTH_TOKEN    Bearer token for Authorization header (from Secret)
  URL_AUTH_USERNAME Username for HTTP Basic auth (from Secret)
  URL_AUTH_PASSWORD Password for HTTP Basic auth (from Secret)

Authentication priority:
  1. If URL_AUTH_TOKEN is set, uses Bearer token authentication
  2. If URL_AUTH_USERNAME and URL_AUTH_PASSWORD are set, uses HTTP Basic auth
  3. If URL_HEADERS contains Authorization, uses that header
  4. Otherwise, no authentication

Example:
  URL_SOURCE='https://api.example.com/openapi.yaml' \
  URL_TARGET='/workspace/specs/openapi.yaml' \
  URL_TIMEOUT='60' \
  /kubeadp url-fetch`,
	RunE: func(cmd *cobra.Command, args []string) error {
		logger := initLogger("url-fetch")
		if err := runURLFetch(cmd, args, logger); err != nil {
			initFail(logger, "fetch the URL content", err)
		}
		return nil
	},
}

func runURLFetch(cmd *cobra.Command, args []string, logger logr.Logger) error {
	// Get configuration from environment variables
	source := os.Getenv(envURLSource)
	target := os.Getenv(envURLTarget)
	headersJSON := os.Getenv(envURLHeaders)
	timeoutStr := os.Getenv(envURLTimeout)
	insecureStr := os.Getenv(envURLInsecure)

	// Auth credentials (from mounted Secret)
	authToken := os.Getenv(envURLToken)
	authUsername := os.Getenv(envURLUsername)
	authPassword := os.Getenv(envURLPassword)

	// Validate required fields
	if source == "" {
		return fmt.Errorf("URL_SOURCE environment variable is required")
	}
	if target == "" {
		return fmt.Errorf("URL_TARGET environment variable is required")
	}

	logging.Log(logger, logging.LevelInfo, "fetch the URL content", nil,
		logging.Str("source", source), logging.Str("target", target))

	// Parse timeout
	timeout := defaultURLTimeout
	if timeoutStr != "" {
		parsed, err := strconv.Atoi(timeoutStr)
		if err != nil {
			return fmt.Errorf("invalid URL_TIMEOUT value: %w", err)
		}
		timeout = parsed
	}
	logging.Log(logger, logging.LevelInfo, "use the request timeout", nil, logging.Int("timeoutSeconds", timeout))

	// Parse insecure flag
	insecure := insecureStr == "true" || insecureStr == "1"
	if insecure {
		logging.Log(logger, logging.LevelWarn, "skip the TLS certificate verification", nil,
			logging.Object("URL", "", source),
			logging.Action("degraded"), logging.Hint("URL_INSECURE is set; the connection is not verified against certificate authorities"))
	}

	// Parse headers
	headers := make(map[string]string)
	if headersJSON != "" {
		if err := json.Unmarshal([]byte(headersJSON), &headers); err != nil {
			return fmt.Errorf("failed to parse URL_HEADERS: %w", err)
		}
		logging.Log(logger, logging.LevelInfo, "use the custom request headers", nil, logging.Int("headers", len(headers)))
	}

	// Create HTTP client with TLS configuration
	transport := &http.Transport{}
	if insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // User explicitly requested insecure mode
	} else if caPath := os.Getenv("CUSTOM_CA_CERT_PATH"); caPath != "" {
		// Load custom CA certificate for TLS verification
		rootCAs, err := x509.SystemCertPool()
		if err != nil {
			rootCAs = x509.NewCertPool()
		}
		caCert, err := os.ReadFile(caPath) //nolint:gosec // path is from trusted env var set by controller
		if err != nil {
			return fmt.Errorf("reading custom CA certificate: %w", err)
		}
		if !rootCAs.AppendCertsFromPEM(caCert) {
			return fmt.Errorf("failed to parse custom CA certificate from %s", caPath)
		}
		logging.Log(logger, logging.LevelInfo, "use the custom CA certificate", nil, logging.Str("path", caPath))
		transport.TLSClientConfig = &tls.Config{RootCAs: rootCAs} //nolint:gosec // Only RootCAs is set, no insecure options
	}
	client := &http.Client{
		Timeout:   time.Duration(timeout) * time.Second,
		Transport: transport,
	}

	// Create request
	req, err := http.NewRequest("GET", source, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Add custom headers
	for key, value := range headers {
		req.Header.Set(key, value)
	}

	// Add authentication (priority: token > basic auth > headers)
	switch {
	case authToken != "":
		req.Header.Set("Authorization", "Bearer "+authToken)
		logging.Log(logger, logging.LevelInfo, "authenticate the request", nil, logging.Str("auth", "bearer"))
	case authUsername != "" && authPassword != "":
		req.SetBasicAuth(authUsername, authPassword)
		logging.Log(logger, logging.LevelInfo, "authenticate the request", nil, logging.Str("auth", "basic"))
	case headers["Authorization"] != "":
		logging.Log(logger, logging.LevelInfo, "authenticate the request", nil, logging.Str("auth", "custom header"))
	default:
		logging.Log(logger, logging.LevelInfo, "authenticate the request", nil, logging.Str("auth", "none"))
	}

	// Execute request
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Check response status
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	logging.Log(logger, logging.LevelInfo, "received the response", nil, logging.Str("status", resp.Status))

	// Create target directory if needed
	targetDir := filepath.Dir(target)
	if targetDir != "" && targetDir != "." {
		if err := os.MkdirAll(targetDir, 0755); err != nil { //nolint:gosec // Needs group/others access for random UID environments
			return fmt.Errorf("failed to create target directory: %w", err)
		}
	}

	// Write content to target file
	file, err := os.Create(target) //nolint:gosec // target is a controlled path from Job spec
	if err != nil {
		return fmt.Errorf("failed to create target file: %w", err)
	}
	defer func() { _ = file.Close() }()

	written, err := io.Copy(file, resp.Body)
	if err != nil {
		return fmt.Errorf("failed to write content: %w", err)
	}

	if raw := os.Getenv(envURLMode); raw != "" {
		mode, err := strconv.ParseUint(raw, 8, 32)
		if err != nil {
			return fmt.Errorf("invalid URL_MODE value: %w", err)
		}
		if err := os.Chmod(target, os.FileMode(mode)); err != nil {
			return fmt.Errorf("failed to set the file mode: %w", err)
		}
	}

	logging.Log(logger, logging.LevelInfo, "the URL content is written", nil,
		logging.Int("bytes", int(written)), logging.Str("target", target))
	return nil
}
