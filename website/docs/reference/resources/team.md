# Team

Team is the Schema for the teams API.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `tm`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
  namespace: demo
spec:
  displayName: Platform
```

See also: [Projects and teams](../../operator-guide/projects-and-teams.md)

## Spec


TeamSpec defines the desired state of a Team.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2a` | [spec.a2a](#speca2a) | no | — | — | A2A configures agent-to-agent communication within the Team. |
| `description` | `string` | no | — | — | Description explains the purpose of the Team. |
| `displayName` | `string` | no | — | — | DisplayName is a human-readable name for the Team. |

## spec.a2a

A2A configures agent-to-agent communication within the Team.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled controls whether A2A communication is enabled within the Team. Defaults to true. |

## Status


TeamCRStatus defines the observed state of a Team.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions represent the latest available observations of the Team's state. Standard conditions: Ready, MembersReady, A2AReady. |
| `jobAgents` | `integer` | no | — | — | JobAgents is the count of Agents in this Team that host jobs. |
| `members` | array of [status.members](#statusmembers) | no | — | — | Members lists the Agents currently belonging to this Team. |
| `observedGeneration` | `integer` | no | — | — | ObservedGeneration is the most recent generation observed by the controller. |
| `sessionAgents` | `integer` | no | — | — | SessionAgents is the count of Agents in this Team that host sessions. |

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

## status.members[]

TeamMemberStatus describes the observed state of a single Agent in the Team.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `activeJobs` | `integer` | no | — | — | ActiveJobs is the number of active jobs on this Agent. |
| `agent` | `string` | yes | — | — | Agent is the name of the Agent resource. |
| `hosts` | array of `string` | no | — | — | Hosts lists the workload kinds hosted by this Agent (jobs, sessions, or both). |
| `ready` | `boolean` | yes | — | — | Ready indicates whether the Agent is ready. |
| `sessions` | `integer` | no | — | — | Sessions is the number of active sessions on this Agent. |
| `suspended` | `boolean` | no | — | — | Suspended indicates whether the Agent is suspended. |

