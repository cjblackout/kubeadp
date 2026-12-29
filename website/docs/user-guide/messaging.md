---
title: Messaging
description: See which Agents, Sessions, and Jobs can message each other and inspect the messaging audit log.
---

Agent-to-agent messaging (A2A) lets runs discover peers, exchange messages, and start Jobs across Agents within the rules declared by your Teams and `A2APolicy` resources. Open **Messaging** under **Agents** in the sidebar to see who is reachable and why a message succeeded or was blocked. If no policy allows a pair to talk, the server refuses the message and logs the denial in the audit log.

## Tabs on the Messaging page

| Tab | What you see |
| --- | --- |
| **Rules** | Declared allow/deny rules showing **Name**, **Effect**, **Source**, **Destination**, **Actions**, **Condition**, **Origin**, and **Status**. |
| **Principals** | Agents, Sessions, and Jobs registered in the mesh with their **Type**, **Agent**, **Team**, **Hosts**, **Engine**, **Service Account**, and **State**. |
| **Audit Log** | Recent delivery decisions with **Time**, **Source**, **Destination**, **Result**, **Reason**, **Rule**, **Channel**, **Size**, and **Message ID**. |

Each tab provides filter dropdowns above the table (effect, action, origin, namespace, principal type, state, or result). To create a rule directly, click the red + button (**Rule**) on the **Rules** tab (requires `create` on `a2apolicies`).

## Where it is set and who may do it

| Item | Where it is set | Who may set or edit it |
| --- | --- | --- |
| Team messaging on/off | **Team** (`spec.a2a.enabled`, default `true`) | Operators with `create`/`update` on `teams` |
| Allow/deny messaging rules | **`A2APolicy`** (`spec.rules`) | Users/operators with `create`/`update`/`delete` on `a2apolicies` |
| View rules, principals, audit log | **Messaging** page | Users with `list`/`get` on `a2apolicies` |
| Send messages between runs | Prompt in a **Job** or **Session** | Allowed only when an `A2APolicy` permits the pair and action |

## Example: sending a message in practice

1. **What you write in the prompt:** Ask the running Job or Session, for example:
   > List the reachable agents and send a message to the `reviewer` session asking it to check the API contract in `docs/openapi.yaml`.
2. **What you see in the Transcript:** The Agent calls its A2A messaging tools: `list_agents` (returns reachable `<namespace>/<agent>/<kind>/<name>` addresses), then `send_message` (with `to` set to the full address and `text`, max `7536` bytes; replies use `reply`). It returns `{"delivered":true,"delivery":"queued|injected"}`—or an error code such as `policy_denied`, `unknown_target`, or `rate_limited`.
3. **What you see in the Audit Log:** A new row appears under **Messaging → Audit Log** with the **Time**, **Source** (your Job or Session), **Destination**, **Result**, **Reason**, matching **Rule**, **Channel**, **Size**, and **Message ID**.

## How messaging works for a run

A run never connects directly to another pod. The kubeadp server verifies the caller, evaluates `A2APolicy` rules, records the decision in the **Audit Log**, and forwards allowed messages to the target Agent. To change who may message whom, see [Messaging policies](../operator-guide/messaging-policies.md).

## Related pages

- [Messaging policies](../operator-guide/messaging-policies.md) — create and troubleshoot `A2APolicy` rules.
- [Projects and teams](../operator-guide/projects-and-teams.md) — group Agents and inspect declared Team policies.
- [Security model](../concepts/security-model.md) — token types and trust boundaries.
