// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server"
	"github.com/cjblackout/kubeadp/internal/server/handlers"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
)

func init() {
	rootCmd.AddCommand(serverCmd)
}

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Start the kubeadp UI server",
	Long: `Start the kubeadp UI server that provides REST API and web interface.

The server exposes:
  - REST API for Job and Agent management
  - Embedded web UI for browser-based access
  - Health and readiness endpoints

Example:
  kubeadp server --address=:2746`,
	RunE: runServer,
}

// Server flags
var (
	serverAddress        string
	serverBaseURL        string
	serverAuthEnabled    bool
	serverAuthAllowAnon  bool
	serverCORSAllowedOri []string
	serverAPIRateLimit   int
	serverTrustedProxies []string
	serverTLSCert        string
	serverTLSKey         string

	oidcIssuer          string
	oidcDiscoveryURL    string
	oidcClientID        string
	oidcRedirectURL     string
	oidcScopes          []string
	oidcUsernameClaim   string
	oidcGroupsClaim     string
	oidcUsernamePrefix  string
	oidcGroupsPrefix    string
	oidcAllowedGroups   []string
	oidcCAFile          string
	oidcExtraAudiences  []string
	oidcRequiredClaims  []string
	oidcRequiredGroups  []string
	oidcAllowUnverified bool
	oidcAuthParams      []string
	oidcSessionLife     time.Duration
	oidcPostLogout      string
)

func init() {
	serverCmd.Flags().StringVar(&serverAddress, "address", ":2746",
		"The address the server binds to (e.g., :2746 or 0.0.0.0:2746)")
	serverCmd.Flags().StringVar(&serverBaseURL, "base-url", "",
		"Base URL for the UI (e.g., /kubeadp). Empty means root path.")
	serverCmd.Flags().BoolVar(&serverAuthEnabled, "auth-enabled", false,
		"Enable token-based authentication for API requests")
	serverCmd.Flags().BoolVar(&serverAuthAllowAnon, "auth-allow-anonymous", true,
		"Allow anonymous requests when auth is enabled (for development)")
	serverCmd.Flags().StringSliceVar(&serverCORSAllowedOri, "cors-allowed-origins", nil,
		"Comma-separated list of allowed CORS origins (e.g., 'http://localhost:3000,https://dashboard.example.com')")
	serverCmd.Flags().StringSliceVar(&serverTrustedProxies, "trusted-proxy-cidrs", nil, "CIDRs (or IPs) of reverse proxies whose X-Forwarded-For is trusted for the client IP (share-link allowedIPs, rate limits); empty ignores forwarded headers")
	serverCmd.Flags().IntVar(&serverAPIRateLimit, "api-rate-limit", 0,
		"Maximum number of concurrent API requests (0 = unlimited)")

	serverCmd.Flags().StringVar(&oidcIssuer, "oidc-issuer", "",
		"OIDC issuer URL (for example Authelia). Enables login with OIDC; requires --auth-enabled. The ID tokens are verified by the server itself and the user is impersonated with prefixed names. The client secret (optional) and the cookie secret (required, >= 32 bytes) come from the environment: KUBEADP_OIDC_CLIENT_SECRET, KUBEADP_OIDC_COOKIE_SECRET")
	serverCmd.Flags().StringVar(&oidcDiscoveryURL, "oidc-discovery-url", "", "Optional URL the discovery document is fetched from when the server reaches the provider on another address than the public issuer (for example http://keycloak.default.svc:8080/realms/x); the document's issuer must still equal --oidc-issuer")
	serverCmd.Flags().StringVar(&oidcClientID, "oidc-client-id", "", "OIDC client id (the audience of accepted tokens)")
	serverCmd.Flags().StringVar(&oidcRedirectURL, "oidc-redirect-url", "", "Public URL of the callback, for example https://dashboard.example.com/auth/callback")
	serverCmd.Flags().StringSliceVar(&oidcScopes, "oidc-scopes", []string{"profile", "email", "groups", "offline_access"}, "OIDC scopes requested at login (openid is always added)")
	serverCmd.Flags().StringVar(&oidcUsernameClaim, "oidc-username-claim", "preferred_username", "Claim used as the user name (falls back to sub)")
	serverCmd.Flags().StringVar(&oidcGroupsClaim, "oidc-groups-claim", "groups", "Claim holding the groups")
	serverCmd.Flags().StringVar(&oidcUsernamePrefix, "oidc-username-prefix", "oidc:", "Prefix of every impersonated user name (must not be empty or start with system: or kube)")
	serverCmd.Flags().StringVar(&oidcGroupsPrefix, "oidc-groups-prefix", "oidc:", "Prefix of every impersonated group (must not be empty or start with system: or kube)")
	serverCmd.Flags().StringSliceVar(&oidcAllowedGroups, "oidc-allowed-groups", nil, "Only these groups (raw names) are taken from the token; empty takes all")
	serverCmd.Flags().StringSliceVar(&oidcExtraAudiences, "oidc-extra-audiences", nil, "Accept tokens issued to these other clients of the provider as well (for example a CLI plugin)")
	serverCmd.Flags().StringSliceVar(&oidcRequiredClaims, "oidc-required-claim", nil, "claim=value that must match (dotted path; a list claim must contain the value); repeatable")
	serverCmd.Flags().StringSliceVar(&oidcRequiredGroups, "oidc-required-groups", nil, "A login fails unless the user has one of these groups (raw names)")
	serverCmd.Flags().BoolVar(&oidcAllowUnverified, "oidc-allow-unverified-email", false, "Allow an email username claim whose email_verified is not true")
	serverCmd.Flags().StringSliceVar(&oidcAuthParams, "oidc-auth-param", nil, "key=value added to the authorization request (prompt=login, acr_values=...); repeatable")
	serverCmd.Flags().DurationVar(&oidcSessionLife, "oidc-session-lifetime", 12*time.Hour, "Absolute lifetime of a login; refreshing does not extend it")
	serverCmd.Flags().StringVar(&oidcPostLogout, "oidc-post-logout-redirect-url", "", "Where the provider sends the browser after logout (default: the dashboard root)")
	serverCmd.Flags().StringVar(&oidcCAFile, "oidc-ca-file", "", "PEM bundle trusted for the issuer's TLS certificate")

	serverCmd.Flags().StringVar(&serverTLSCert, "tls-cert", "", "Path to a PEM server certificate. When set (together with --tls-key) the server serves HTTPS on the same port and reloads the certificate when the files change. The certificate must cover the in-cluster service DNS name. Leave empty to keep plain HTTP.")
	serverCmd.Flags().StringVar(&serverTLSKey, "tls-key", "", "Path to the PEM private key paired with --tls-cert")
	serverCmd.Flags().StringVar(&logLevel, "log-level", "info",
		"Minimum severity the server emits: debug, info, warn or error.")
}

func runServer(cmd *cobra.Command, args []string) error {
	if err := resolveLogLevel(); err != nil {
		return err
	}
	// One JSON logger for everything: cap the logr verbosity at debug so no
	// line is printed with an unnamed level, install it as the root logger,
	// and route the klog output of the libraries through the same logger.
	jsonLogger := logging.CapLevels(zap.New(zap.UseFlagOptions(structuredLogOptions())))
	ctrl.SetLogger(jsonLogger)
	logging.SetBase(jsonLogger)
	logging.BridgeKlog(jsonLogger)
	log := ctrl.Log.WithName("server")

	// Pass version from ldflags to server handlers
	handlers.Version = Version

	log.Info("Starting kubeadp server", "address", serverAddress)

	// Create server options
	serverOpts := server.Options{
		Address:                  serverAddress,
		BaseURL:                  serverBaseURL,
		AuthEnabled:              serverAuthEnabled,
		AuthAllowAnonymous:       serverAuthAllowAnon,
		CORSAllowedOrigins:       serverCORSAllowedOri,
		APIRateLimit:             serverAPIRateLimit,
		TrustedProxyCIDRs:        serverTrustedProxies,
		AccessGrantAny:           os.Getenv("KUBEADP_ACCESS_GRANT_ANY") == "true",
		AccessGrantRoles:         splitComma(os.Getenv("KUBEADP_ACCESS_GRANTABLE_ROLES")),
		ControllerServiceAccount: os.Getenv("KUBEADP_CONTROLLER_SERVICE_ACCOUNT"),
		TLSCertPath:              serverTLSCert,
		TLSKeyPath:               serverTLSKey,
	}

	if (serverTLSCert == "") != (serverTLSKey == "") {
		return fmt.Errorf("--tls-cert and --tls-key must be set together")
	}

	if oidcIssuer != "" {
		if !serverAuthEnabled {
			return fmt.Errorf("--oidc-issuer requires --auth-enabled")
		}
		provider, err := oidc.New(oidc.Config{
			Issuer:                oidcIssuer,
			DiscoveryURL:          oidcDiscoveryURL,
			ClientID:              oidcClientID,
			ClientSecret:          os.Getenv("KUBEADP_OIDC_CLIENT_SECRET"),
			RedirectURL:           oidcRedirectURL,
			Scopes:                oidcScopes,
			UsernameClaim:         oidcUsernameClaim,
			GroupsClaim:           oidcGroupsClaim,
			UsernamePrefix:        oidcUsernamePrefix,
			GroupsPrefix:          oidcGroupsPrefix,
			AllowedGroups:         oidcAllowedGroups,
			CookieSecrets:         cookieSecrets(os.Getenv("KUBEADP_OIDC_COOKIE_SECRET")),
			ExtraAudiences:        oidcExtraAudiences,
			RequiredClaims:        kvMap(oidcRequiredClaims),
			RequiredGroups:        oidcRequiredGroups,
			AllowUnverifiedEmail:  oidcAllowUnverified,
			AuthParams:            kvMap(oidcAuthParams),
			SessionLifetime:       oidcSessionLife,
			PostLogoutRedirectURL: oidcPostLogout,
			CAFile:                oidcCAFile,
		})
		if err != nil {
			return err
		}
		serverOpts.OIDC = provider
		log.Info("OIDC login enabled", "issuer", oidcIssuer, "clientId", oidcClientID)
	}

	if mode := server.AuthMode(serverOpts); mode == "disabled" || mode == "anonymous" {
		log.Info("WARNING: login is disabled: every client that can reach this server acts with the server's permissions", "authMode", mode)
	}

	// Create the server
	srv, err := server.New(serverOpts)
	if err != nil {
		logging.Log(log, logging.LevelError, "run the server", err, logging.Object("Command", "", "server"), logging.Action("gave-up"))
		return err
	}

	// Set up signal handling for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigChan
		log.Info("Received signal, shutting down", "signal", sig)
		cancel()
	}()

	// Run the server
	if err := srv.Run(ctx); err != nil {
		logging.Log(log, logging.LevelError, "serve requests", err, logging.Object("Command", "", "server"), logging.Action("gave-up"))
		return err
	}

	return nil
}

// cookieSecrets splits KUBEADP_OIDC_COOKIE_SECRET (newest first, comma separated) for rotation.
func cookieSecrets(v string) [][]byte {
	var out [][]byte
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, []byte(p))
		}
	}
	return out
}

func kvMap(pairs []string) map[string]string {
	m := map[string]string{}
	for _, p := range pairs {
		if k, v, ok := strings.Cut(p, "="); ok && k != "" {
			m[k] = v
		}
	}
	return m
}
