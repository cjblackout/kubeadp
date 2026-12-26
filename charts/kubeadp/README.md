# kubeadp Helm Chart

This Helm chart deploys kubeadp, a Kubernetes-native system for executing AI-powered jobs.

## Prerequisites

- Kubernetes 1.25+
- Helm 3.8+
- AI provider API key (e.g., Anthropic, Google AI, OpenAI) for OpenCode (optional — a free model is available by default)

## Installing the Chart

### Quick Start

```bash
# Create namespace
kubectl create namespace kubeadp-system

# Install from OCI registry
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system

# Or install from local chart (for development)
helm install kubeadp ./charts/kubeadp \
  --namespace kubeadp-system
```

### Production Installation

```bash
# Create a values file with your configuration
cat > my-values.yaml <<EOF
controller:
  image:
    repository: ghcr.io/cjblackout/kubeadp
    tag: 2026.12.2

  resources:
    limits:
      cpu: 1000m
      memory: 1Gi
    requests:
      cpu: 200m
      memory: 256Mi

server:
  enabled: true
  ingress:
    enabled: true
    className: nginx
    hosts:
      - host: kubeadp.example.com
        paths:
          - path: /
            pathType: Prefix
EOF

# Install the chart
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --values my-values.yaml
```

#### Using Gateway API (HTTPRoute)

If your cluster uses the [Gateway API](https://gateway-api.sigs.k8s.io/) instead of Ingress:

```yaml
server:
  enabled: true
  route:
    main:
      enabled: true
      parentRefs:
        - name: my-gateway
          namespace: gateway-system
      hostnames:
        - kubeadp.example.com
```

> **Note:** The agent proxy uses SSE (Server-Sent Events) for streaming. Depending on your
> gateway controller, you may need to disable response buffering and increase timeouts.
> For example, with Envoy Gateway, add a [BackendTrafficPolicy](https://gateway.envoyproxy.io/docs/api/extension_types/#backendtrafficpolicy)
> to configure timeouts.

## Configuration

The following table lists the configurable parameters of the kubeadp chart and their default values.

### Controller Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `controller.enabled` | Deploy the controller (set `false` for a server-only release next to the controller of another release) | `true` |
| `controller.image.repository` | Controller image repository | `ghcr.io/cjblackout/kubeadp` |
| `controller.image.tag` | Controller image tag | `""` (uses chart appVersion) |
| `controller.image.pullPolicy` | Image pull policy | `IfNotPresent` |
| `controller.replicas` | Number of controller replicas | `1` |
| `controller.leaderElection.leaseDuration` | How long another replica waits before it takes over an unrenewed lease | `60s` |
| `controller.leaderElection.renewDeadline` | How long the leader keeps trying to renew its lease; a shorter outage of the Kubernetes API is survived | `45s` |
| `controller.leaderElection.retryPeriod` | Time between two attempts to take or renew the lease | `5s` |
| `controller.quotaHeldRefreshInterval` | How often the provider quota is read again for held Jobs, per provider account | `10m` |
| `controller.resources.limits.cpu` | CPU limit | `500m` |
| `controller.resources.limits.memory` | Memory limit | `512Mi` |
| `controller.resources.requests.cpu` | CPU request | `100m` |
| `controller.resources.requests.memory` | Memory request | `128Mi` |

### Server Configuration (UI + API)

| Parameter | Description | Default |
|-----------|-------------|---------|
| `server.enabled` | Enable the UI server | `true` |
| `server.containerPort` | Port the server listens on inside the pod | `2746` |
| `server.service.type` | Service type | `ClusterIP` |
| `server.service.port` | Service port (targets the container port) | `2746` |
| `server.service.name` | Service name | `""` (`<release>-server`) |
| `server.service.annotations` | Service annotations, for example `service.cilium.io/global: "true"` | `{}` |
| `server.trustedProxyCIDRs` | CIDRs/IPs of the reverse proxies whose `X-Forwarded-For` is trusted for the client IP (share-link `allowedIPs`, rate limits); empty ignores forwarded headers | `[]` |
| `server.tls.secretName` | Secret of type `kubernetes.io/tls` (`tls.crt`, `tls.key`); when set the server terminates TLS on the same port (min TLS 1.2, live reload on rotation) and agents reach it over HTTPS; the certificate must cover both `<release>-server.<namespace>.svc` and `<release>-server.<namespace>.svc.cluster.local`; empty keeps plain HTTP | `""` |
| `server.tls.caSecretName` | Name of the Secret holding the CA certificate to mount into agent pods; empty reads it from `caKey` of `secretName`; without a CA Secret agents fall back to system roots; a changed CA rolls the agent pods so they pick it up | `""` |
| `server.tls.caKey` | Key of the CA certificate within the CA Secret / TLS Secret | `ca.crt` |
| `server.auth.enabled` | Enable dashboard and API login (set to `false` to turn login off; only disable behind your own access control such as a VPN or auth proxy) | `true` |
| `server.auth.allowAnonymous` | Allow unauthenticated requests (development only) | `false` |
| `server.ingress.enabled` | Enable Ingress | `false` |
| `server.ingress.className` | Ingress class name | `""` |
| `server.route.main.enabled` | Enable Gateway API HTTPRoute | `false` |
| `server.route.main.parentRefs` | Gateway references for HTTPRoute | `[]` |
| `server.route.main.hostnames` | Hostnames for HTTPRoute matching | `[]` |
| `server.route.main.httpsRedirect` | Enable HTTPS redirect (HTTP 301) | `false` |
| `server.portForward.enabled` | Create port-forward RBAC | `false` |

### Login with an external OIDC provider (`server.auth.oidc`)

The server can sign users in with an OIDC provider that the Kubernetes API server does not know (Keycloak, Authelia, Entra ID, Okta, ...). It verifies the provider's ID tokens itself and impersonates the user with prefixed names; Kubernetes RBAC then decides what they may do. ServiceAccount tokens keep working. See [Security](../../website/docs/security.md#login-with-an-external-oidc-provider-authelia) for the Keycloak/Authelia setup and RBAC.

| Parameter | Description | Default |
|-----------|-------------|---------|
| `server.auth.oidc.enabled` | Enable OIDC login | `false` |
| `server.auth.oidc.issuer` | Issuer URL exactly as in the tokens' `iss` claim (required) | `""` |
| `server.auth.oidc.discoveryUrl` | Where discovery is fetched when the server reaches the provider on another address than the public issuer (for example an in-cluster Service) | `""` |
| `server.auth.oidc.clientId` | OIDC client id, the audience of accepted tokens (required) | `""` |
| `server.auth.oidc.redirectUrl` | Public callback URL, `https://<host>/auth/callback` (required) | `""` |
| `server.auth.oidc.scopes` | Scopes requested at login (`offline_access` is dropped automatically for a user the provider refuses it for) | `[profile, email, groups, offline_access]` |
| `server.auth.oidc.usernameClaim` / `groupsClaim` | Claims for the user name and groups (dotted paths allowed, for example `realm_access.roles`) | `preferred_username` / `groups` |
| `server.auth.oidc.usernamePrefix` / `groupsPrefix` | Mandatory prefix of every impersonated user and group (must not be empty or start with `system:` or `kube`) | `oidc:` |
| `server.auth.oidc.allowedGroups` | Only these groups (raw names) are taken from the token | `[]` (all) |
| `server.auth.oidc.requiredGroups` | A login fails (403) unless the user has one of these groups | `[]` |
| `server.auth.oidc.requiredClaims` | `claim: value` pairs that must match | `{}` |
| `server.auth.oidc.extraAudiences` | Accept tokens issued to these other clients of the provider | `[]` |
| `server.auth.oidc.allowUnverifiedEmail` | Allow an email username claim whose `email_verified` is not true | `false` |
| `server.auth.oidc.authParams` | Extra authorization request parameters (`prompt`, `acr_values`, ...) | `{}` |
| `server.auth.oidc.sessionLifetime` | Absolute lifetime of a login | `12h` |
| `server.auth.oidc.postLogoutRedirectUrl` | Where the provider sends the browser after logout | `""` (dashboard root) |
| `server.auth.oidc.secretName` | Secret holding `cookie-secret` (required, at least 32 random bytes; comma separated keys, newest first, allow rotation) and the optional `client-secret` | `""` |
| `server.auth.oidc.cookieSecretKey` / `clientSecretKey` | Keys inside that Secret | `cookie-secret` / `client-secret` |
| `server.auth.oidc.caSecretName` | Secret with `ca.crt` for a private issuer CA | `""` |

### RBAC examples (`rbac`)

| Parameter | Description | Default |
|-----------|-------------|---------|
| `rbac.examples.enabled` | Create the example ClusterRoles (`viewer`, `operator`, `admin`) that grant the per-capability permissions of the REST API; bind them to your users or groups | `false` |

### Agent Configuration

Cluster-wide default images for Agent pods are configured in the Helm chart. An explicit `Agent.spec.kubeadpImage` still overrides this default for API compatibility. When both `digest` and `tag` are set, `digest` wins.

| Parameter | Description | Default |
|-----------|-------------|---------|
| `agent.image.repository` | Default `kubeadp-agent` server image repository | `ghcr.io/cjblackout/kubeadp-agent` |
| `agent.image.digest` | Default `kubeadp-agent` image digest (wins over `tag`) | `sha256:c90d228e44287c5bd9cc4775acb7b95d036597eefaeef5cfd8700be7cc6d3fcb` |
| `agent.image.tag` | Default `kubeadp-agent` image tag (used only when `digest` is empty) | `""` |
| `agent.image.pullPolicy` | Agent image pull policy | `IfNotPresent` |

### System Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `kubeadpConfig.create` | Create default KubeadpConfig | `true` |
| `kubeadpConfig.systemImage.image` | System image for init containers | `""` (uses controller image) |
| `kubeadpConfig.systemImage.imagePullPolicy` | System image pull policy | `IfNotPresent` |
| `kubeadpConfig.agentDefaults` | Values of every Agent that neither the Agent nor its template sets (`workspaceDir`, `podSpec`, `caBundle`, `imagePullSecrets`) | `{}` |
| `kubeadpConfig.jobDefaults` | Values of every Job that neither the Job nor its Agent sets | `{}` |
| `kubeadpConfig.proxy` | Proxy of every pod (`httpProxy`, `httpsProxy`, `noProxy`) | `{}` |
| `kubeadpConfig.cleanup` | Removal of finished Jobs (`ttlSecondsAfterFinished`, `maxRetainedJobs`) | `{}` |
| `kubeadpConfig.a2a` | Audit of messages between agents, sessions and jobs (`audit.enabled`), without message content | `{}` |
| `kubeadpConfig.workerDefaults.stallPolicy.*` | Cluster-wide defaults for the stalled-job policy (`enabled`, `threshold`, `maxRetries`, `backoff`, `backoffMax`). Jobs whose own `spec.stallPolicy` or Agent/Template `worker.stallPolicy` does not set a field inherit these. Precedence: job > agent/template > these defaults > built-in defaults (`enabled=true`, `threshold=20m`, `maxRetries=2`, `backoff=1m`, `backoffMax=10m`). | unset |

### Cleanup Configuration

Job cleanup is configured via the `KubeadpConfig` resource (not Helm values):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 604800  # 7 days
    maxRetainedJobs: 100            # Per namespace
```

## Usage Examples

### Creating a Team, a Project and an Agent

An Agent belongs to a Team and to at least one Project; both must exist before the Agent. The Project's repository is what a Job runs on.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
  namespace: kubeadp-system
spec:
  displayName: Platform
```

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: kubeadp-system
spec:
  displayName: Web App
  repos:
    - name: web-app
      git:
        repository: https://github.com/example/web-app.git
        ref: main
```

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: default
  namespace: kubeadp-system
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  workspaceDir: /workspace
  credentials:
    - name: anthropic-key
      secretRef:
        name: ai-credentials
        key: ANTHROPIC_API_KEY
      env: ANTHROPIC_API_KEY
```

### Creating a Job

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: update-deps
  namespace: kubeadp-system
spec:
  agentRef:
    name: default
  project: web-app
  model: opencode/big-pickle
  description: |
    Update go.mod to Go 1.25 and run go mod tidy.
    Ensure all tests pass after the upgrade.
  contexts:
    # Additional context from a ConfigMap (without a mountPath it is added to the job's prompt)
    - type: ConfigMap
      name: workflow-guide
      configMap:
        name: workflow-guides
        key: pr-workflow.md
```

### Batch Operations with Helm

For running the same job across multiple targets, use Helm templating. A values file names the targets:

```yaml
# values.yaml
jobs:
  - name: update-service-a
    repo: service-a
  - name: update-service-b
    repo: service-b
```

A `templates/jobs.yaml` in your chart renders one Job per entry:

```text
# templates/jobs.yaml
{{- range .Values.jobs }}
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: {{ .name }}
spec:
  agentRef:
    name: default
  project: web-app
  model: opencode/big-pickle
  description: "Update dependencies for {{ .repo }}"
{{- end }}
```

```bash
# Generate and apply multiple jobs
helm template my-jobs ./chart | kubectl apply -f -
```

### Monitoring Progress

```bash
# Watch Job status
kubectl get jobs.kubeadp.io -n kubeadp-system -w

# View detailed status with events
kubectl describe job.kubeadp.io update-deps -n kubeadp-system

# View job logs via CLI
kubeadp-cli job logs update-deps -n kubeadp-system

# View job logs via kubectl (the job runs on the agent's server pod)
kubectl logs -n kubeadp-system -l kubeadp.io/agent=default -c kubeadp-agent

# Access the UI (port 2746)
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
# Then open http://localhost:2746
```

## Uninstalling the Chart

```bash
helm uninstall kubeadp --namespace kubeadp-system
```

To also delete the namespace:

```bash
kubectl delete namespace kubeadp-system
```

## Security Considerations

1. **Secrets Management**: Never commit secrets to Git. Use:
   - Kubernetes Secrets
   - External Secrets Operator
   - Sealed Secrets
   - HashiCorp Vault

2. **RBAC**: The chart creates minimal RBAC permissions:
   - Controller: Manages CRDs, Deployments, Services, Pods, ConfigMaps, Secrets
   - Server: Read access to CRDs and Pods for UI/API

3. **Network Policies**: Consider adding NetworkPolicies to restrict traffic

4. **Pod Security**: Controller runs with non-root user and dropped capabilities

## Troubleshooting

### Controller not starting

```bash
# Check controller logs
kubectl logs -n kubeadp-system deployment/kubeadp-controller

# Check RBAC permissions
kubectl auth can-i create jobs.kubeadp.io --as=system:serviceaccount:kubeadp-system:kubeadp-controller -n kubeadp-system
```

### Jobs failing

```bash
# List failed Jobs
kubectl get jobs.kubeadp.io -n kubeadp-system --field-selector status.phase=Failed

# Check Job conditions for error details
kubectl get job.kubeadp.io <job-name> -n kubeadp-system -o jsonpath='{.status.conditions}' | jq .

# View the log of a Job
kubeadp-cli job logs <job-name> -n kubeadp-system

# Describe Job for events
kubectl describe job.kubeadp.io <job-name> -n kubeadp-system
```

A Job failed with reason `JobStalled` was retried automatically and aborted after
`stallPolicy.maxRetries` stalled attempts. Raise `threshold`/`maxRetries` on the Job or
the Agent, or set `stallPolicy.enabled: false` (or `kubeadpConfig.workerDefaults.stallPolicy.enabled: false`)
to only flag stalls. Check `status.stall` for the attempt history.

### Agent not ready

```bash
# Check Agent status
kubeadp-cli get agents -n kubeadp-system

# Check Deployment
kubectl get deployment -n kubeadp-system -l kubeadp.io/agent

# View Deployment events
kubectl describe deployment <agent-deployment> -n kubeadp-system
```

## Contributing

See the main project [README](../../README.md) for contribution guidelines.

## License

Copyright Contributors to the kubeadp project. Licensed under the MIT License.

## Lifecycle Hooks & Upgrading to 2026.12.2

| Parameter | Description | Default |
|---|---|---|
| `hooks.preflight.enabled` | Enable pre-install/pre-upgrade `kubeadp preflight` hook | `true` |
| `hooks.preflight.activeDeadlineSeconds` | Timeout for preflight hook Job | `120` |
| `hooks.preflight.backoffLimit` | Retry limit for preflight hook Job | `1` |
| `hooks.preDelete.enabled` | Enable pre-delete `kubeadp pre-delete` hook | `true` |
| `hooks.preDelete.activeDeadlineSeconds` | Timeout for pre-delete hook Job | `120` |
| `hooks.preDelete.backoffLimit` | Retry limit for pre-delete hook Job | `1` |

See `website/docs/operations/upgrading-2026.12.2.md` for the full 2026.12.2 upgrade, rollback, and uninstall procedure.

### Upgrading with `--reuse-values`

`helm upgrade --reuse-values` is supported for `agent.image.*`, `controller.image.*`, and `server.image.*` even when upgrading from an older chart release that predates those keys. Any missing map or field falls back to the chart defaults (repository `ghcr.io/cjblackout/kubeadp-agent` / `ghcr.io/cjblackout/kubeadp`, `pullPolicy: IfNotPresent`, and the chart `appVersion` tag when neither `digest` nor `tag` is set; `digest` wins over `tag` when both are present), so `--default-agent-image` is always rendered on the controller Deployment.

## Task Tracker Bridge (`tracker.*`)

The bridge runs as a single replica (`strategy: Recreate`) using the controller image (`controller.image`). ConfigMap changes roll the pod automatically via a `checksum/config` annotation. A changed Secret (webhook secret or API token) requires a Deployment restart (`kubectl rollout restart deployment/<release>-tracker`).

| Parameter | Description | Default |
|---|---|---|
| `tracker.enabled` | Enable the `tracker-bridge` Deployment, Service, ConfigMap, ServiceAccount, and namespaced Roles | `false` |
| `tracker.containerPort` | HTTP listen port for incoming webhooks | `8090` |
| `tracker.httpTimeout` | Timeout for tracker API calls and webhook processing | `15s` |
| `tracker.secretName` | Secret holding the webhook secret and per-agent API tokens (required when enabled) | `""` |
| `tracker.webhookSecretKey` | Key in `tracker.secretName` for the webhook HMAC secret | `webhook-secret` |
| `tracker.service.type` | Service type | `ClusterIP` |
| `tracker.service.port` | Service port | `8090` |
| `tracker.config.tracker.type` | Tracker backend (`vikunja`) | `vikunja` |
| `tracker.config.tracker.url` | Base URL of the tracker (required when enabled) | `""` |
| `tracker.config.allowedAuthors` | Usernames allowed to trigger Jobs and comments | `[]` |
| `tracker.config.agents` | List of `{user, namespace, agent, project, model, tokenKey}` mappings | `[]` |
| `tracker.config.labels.inProgress` | Label applied when a Job is `Running` | `in-progress` |
| `tracker.config.labels.review` | Label applied when a Job is `Completed` | `review` |
| `tracker.config.labels.failed` | Label applied when a Job is `Failed` or `Stalled` | `failed` |
