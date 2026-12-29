---
title: Messaging
description: See which Agents, Sessions, and Jobs can message each other and inspect the messaging audit log.
---

Agent-to-agent messaging (A2A) lets runs discover peers, exchange messages, and start Jobs across Agents within the rules declared by your Teams and `A2APolicy` resources. Open **Messaging** under **Agents** in the sidebar to see who is reachable and why a message succeeded or was blocked. If no policy allows a pair to talk, the server refuses the message and logs the denial in the audit log.

## Tabs on the Messaging page

Use these three tabs to inspect rules, active participants, and delivery history.

| Tab | What you see |
| --- | --- |
| **Rules** | Declared allow/deny rules showing **Name**, **Effect**, **Source**, **Destination**, **Actions**, **Condition**, **Origin**, and **Status**. |
| **Principals** | Agents, Sessions, and Jobs registered in the mesh with their **Type**, **Agent**, **Team**, **Hosts**, **Engine**, **Service Account**, and **State**. |
| **Audit Log** | Recent delivery decisions with **Time**, **Source**, **Destination**, **Result**, **Reason**, **Rule**, **Channel**, **Size**, and **Message ID**. |

Each tab provides filter dropdowns above the table (effect, action, origin, namespace, principal type, state, or result). To create a rule directly, click the red + button on the **Rules** tab if your role allows it.

## Example: sending a message in practice

1. **What you write in the prompt:** Ask the running Job or Session, for example:
   > List the reachable agents and send a message to `reviewer` asking it to check the API contract in `docs/openapi.yaml`.
2. **What you see in the Transcript:** The Agent calls its A2A messaging tool (`list` to discover `reviewer`, then `send` with the target address and message text). The tool returns a delivery confirmation—or an error code such as `policy_denied` or `unknown_target`.
3. **What you see in the Audit Log:** A new row appears under **Messaging → Audit Log** with the **Time**, **Source** (your Job or Session), **Destination** (`reviewer`), **Result** (`allowed` or `denied`), **Reason**, matching **Rule**, **Channel**, **Size**, and **Message ID**.

## How messaging works for a run

A run sends messages through its own Agent's local delivery socket, never peer-to-peer to another pod. The kubeadp server verifies the caller, evaluates `A2APolicy` rules, records the decision in the **Audit Log**, and forwards allowed messages to the target Agent. To change who may message whom, see [Messaging policies](../operator-guide/messaging-policies.md).

## Related pages

- [Messaging policies](../operator-guide/messaging-policies.md) — create and troubleshoot `A2APolicy` rules.
- [Projects and teams](../operator-guide/projects-and-teams.md) — group Agents and inspect declared Team policies.
- [Security model](../concepts/security-model.md) — token types and trust boundaries.
