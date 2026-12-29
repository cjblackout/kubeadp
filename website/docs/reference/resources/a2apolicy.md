# A2APolicy

A2APolicy is the Schema for the a2apolicies API.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `pol`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: deny-staging-to-prod
  namespace: staging
spec:
  rules:
    - name: block-staging-to-prod
      effect: Deny
      from:
        team: staging
      to:
        team: production
      actions: [send, reply, read-task, list, interrupt]
```

See also: [Messaging policies](../../operator-guide/messaging-policies.md)

## Spec


A2APolicySpec defines the desired state of an A2APolicy.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `rules` | array of [spec.rules](#specrules) | yes | — | — | Rules is the ordered list of policy rules. They are evaluated in order against every request; Deny always wins over Allow. |

## spec.rules[]

A2APolicyRule is a single authorization rule: a decision (Allow/Deny) for an action from a sender selector to a target selector, optionally gated by a CEL condition.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `actions` | array of `string` | no | — | — | Actions is the set of actions this rule governs. When empty the rule governs every action. |
| `effect` | `string` | yes | — | `Allow`, `Deny` | Effect is the decision the rule renders when it matches: Allow or Deny. |
| `from` | [spec.rules.from](#specrulesfrom) | no | — | — | From selects the sender principals the rule applies to. When unset the rule matches any sender. |
| `name` | `string` | yes | — | min length 1 | Name identifies the rule (used in audit and deny messages). |
| `to` | [spec.rules.to](#specrulesto) | no | — | — | To selects the target principals the rule applies to. When unset the rule matches any target. |
| `ttl` | `string` | no | — | — | TTL bounds how long the rule is active. After the TTL has elapsed the rule is ignored by the compiler. |
| `when` | `string` | no | — | — | When is a CEL expression evaluated against the verified claims and the request (request.hop, request.size, request.time, request.state) and the sender/target principals (sender.team, sender.role, sender.principalKind, sender.namespace, sender.name, target.team, target.name, target.role). The rule matches only when the expression evaluates to true. It is evaluated sequentially with the sender filter and the target filter: all three must match. An absent When matches always. |

## spec.rules.from

From selects the sender principals the rule applies to. When unset the rule matches any sender.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `agent` | `string` | no | — | — | Agent matches the principal's hosting Agent by name. |
| `labels` | map[string]`string` | no | — | — | Labels matches the hosting Agent's labels. |
| `principalKind` | `string` | no | — | `agent`, `session`, `job` | PrincipalKind matches the principal kind: agent, session or job. |
| `role` | `string` | no | — | — | Role matches a job or session principal by its kind and an agent principal by what it hosts: jobs or sessions. The older names worker and orchestrator are still accepted. |
| `spiffe` | `string` | no | — | — | Spiffe matches the principal's SPIFFE ID (glob) when the cluster maps ServiceAccounts to SPIFFE identities. |
| `team` | `string` | no | — | — | Team matches principals whose hosting Agent belongs to this Team (the Agent's spec.teamRef). |

## spec.rules.to

To selects the target principals the rule applies to. When unset the rule matches any target.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `agent` | `string` | no | — | — | Agent matches the principal's hosting Agent by name. |
| `labels` | map[string]`string` | no | — | — | Labels matches the hosting Agent's labels. |
| `principalKind` | `string` | no | — | `agent`, `session`, `job` | PrincipalKind matches the principal kind: agent, session or job. |
| `role` | `string` | no | — | — | Role matches a job or session principal by its kind and an agent principal by what it hosts: jobs or sessions. The older names worker and orchestrator are still accepted. |
| `spiffe` | `string` | no | — | — | Spiffe matches the principal's SPIFFE ID (glob) when the cluster maps ServiceAccounts to SPIFFE identities. |
| `team` | `string` | no | — | — | Team matches principals whose hosting Agent belongs to this Team (the Agent's spec.teamRef). |

## Status


A2APolicyCRStatus defines the observed state of an A2APolicy.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `bundleRevision` | `integer` | no | — | — | BundleRevision is the revision of the operator's policy bundle that this policy's rules were compiled into (the last compile that included this object). It lets an operator/daemon correlate a policy object with the distributed bundle. |
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions represent the latest available observations of the policy's state. Standard condition: Ready (true when every rule is valid and enforceable; false with a reason and message when a rule has an invalid CEL expression or selector). |
| `error` | `string` | no | — | — | Error is a human-readable summary of the first problem that made the policy not Ready. Empty when the policy is Ready. |
| `observedGeneration` | `integer` | no | — | — | ObservedGeneration is the most recent generation observed by the operator. |

## status.conditions[]

Condition contains details for one aspect of the current state of this API Resource.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `lastTransitionTime` | `string` | yes | — | — | LastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. |
| `message` | `string` | yes | — | max length 32768 | Message is a human readable message indicating details about the transition. This may be an empty string. |
| `observedGeneration` | `integer` | no | — | min 0 | ObservedGeneration represents the.metadata.generation that the condition was set based upon. For instance, if.metadata.generation is currently 12, but the.status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. |
| `reason` | `string` | yes | — | min length 1; max length 1024 | Reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. |
| `status` | `string` | yes | — | `True`, `False`, `Unknown` | Status of the condition, one of True, False, Unknown. |
| `type` | `string` | yes | — | max length 316 | Type of condition in CamelCase or in foo.example.com/CamelCase. |

