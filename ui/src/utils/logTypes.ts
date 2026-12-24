// Shared log types for the log screen. A LogLine is one entry of a control-plane
// or agent pod log, rendered as a single line of the terminal screen. Shared by
// the system Logs page and the agent Logs tab.

export interface LogLine {
  /** Stable identity for the line. */
  id: string;
  /** Raw timestamp (RFC 3339) when the line carried one. */
  time?: string;
  /** Normalised level: debug, info, warn or error. */
  level: string;
  /** Component (or logger/controller) that wrote the line. */
  component?: string;
  /** Object the line is about, as namespace/name when present. */
  object?: string;
  /** The message. */
  text: string;
  /** The remaining structured fields, shown as key=value in a weaker colour. */
  fields?: Record<string, unknown>;
  // Agent sources (agent log entries shown on the Logs page).
  /** Agent name; the Source column shows the agent when it is set. */
  agent?: string;
  /** Job the line belongs to, linked from the object. */
  job?: { namespace: string; name: string; displayName?: string };
  /** Session the line belongs to, linked from the object. */
  session?: { namespace: string; name: string; displayName?: string; agentRef?: string };
}

/** The Source column: the agent (when several sources are shown) and the component. */
export function lineSource(line: LogLine): string {
  return [line.agent, line.component].filter(Boolean).join(' ');
}

// A selectable source of the log screen: a control-plane pod or an agent.
export interface LogSourceOption {
  /** Stable id: "pod:<pod>" for control plane, "agent:<name>" or "agent:all". */
  id: string;
  /** Display label, e.g. the component with the pod, or the agent name. */
  label: string;
  /** Filter group the option belongs to. */
  group: 'control' | 'agents';
  /** Control-plane pod name (for "pod:" sources). */
  pod?: string;
  /** Agent name (for "agent:" sources other than "all"). */
  agent?: string;
  /** All control-plane pods of the source (for "agent:" it is the agent pods). */
  containers?: string[];
  /** Restart count of the pod, for the previous-container offer. */
  restarts?: number;
}
