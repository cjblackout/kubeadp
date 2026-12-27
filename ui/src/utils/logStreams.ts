// Copyright Contributors to the kubeadp project

// Shared opening of pod log streams for the log screen (system pods and agent
// pods). Both the Logs page and the agent Logs tab go through here, so the
// retry, dedup and line-extraction behaviour is implemented once.

import { AuthEventSource } from '../auth';
import api, { ApiError, type AgentPodInfo } from '../api/client';
import type { LogSourceOption } from './logTypes';

const MAX_RETRY = 5;

// A connection that lived this long was healthy: its end starts the retries anew.
const HEALTHY_MS = 60_000;

/**
 * Drops the part of a log that a reconnect sends again. The server replays the
 * last lines, so the replay is a suffix of the delivered lines followed by new
 * ones. The overlap is found by position, not by text: a line that repeats in
 * the log (a stack trace, a plain message) is kept.
 */
export function createReplayFilter(deliver: (raw: string) => void, tail: number) {
  const delivered: string[] = [];
  let base: string[] = [];
  let held: string[] = [];
  let starts: number[] = [];

  const emit = (raw: string) => {
    delivered.push(raw);
    if (delivered.length > tail) delivered.shift();
    deliver(raw);
  };

  return {
    reconnect() {
      base = [...delivered];
      held = [];
      starts = base.map((_, i) => i);
    },
    push(raw: string) {
      if (starts.length === 0) {
        emit(raw);
        return;
      }
      held.push(raw);
      const n = held.length;
      starts = starts.filter((p) => p + n > base.length || base[p + n - 1] === raw);
      // The longest overlap wins; without one every held line is new.
      const overlap = starts.length > 0 ? base.length - starts[0] : 0;
      if (n < overlap) return;
      const fresh = held.slice(overlap);
      starts = [];
      held = [];
      fresh.forEach(emit);
    },
  };
}

export interface LogStreamOptions {
  live: boolean;
  previous: boolean;
  container?: string;
  sinceSeconds?: number;
  /** How many of the last lines each source sends first. */
  maxLines: number;
}

export interface LogStreamDeps {
  eventSource?: new (url: string) => InstanceType<typeof AuthEventSource>;
  fetchSystemLogText?: (
    pod: string,
    params: { container?: string; tail: number; previous: boolean; sinceSeconds?: number },
  ) => Promise<string>;
  fetchAgentPodLogText?: (
    namespace: string,
    agent: string,
    pod: string,
    params: { container?: string; tail: number; previous: boolean; sinceSeconds?: number },
  ) => Promise<string>;
  getAgentPods?: (namespace: string, agent: string) => Promise<{ pods: AgentPodInfo[] | null }>;
}

/** Why the logs of an agent are missing: a refusal is not an unreachable agent. */
function unavailable(agent: string, error: unknown): string {
  return error instanceof ApiError && error.status === 403
    ? error.message
    : `Agent ${agent} is not reachable.`;
}

// The raw line of an SSE message, or null for non-line events (done, error,
// status). Payloads that are not structured JSON are raw lines as-is.
function extractLogLine(payload: string): string | null {
  if (!payload) return null;
  try {
    const parsed = JSON.parse(payload) as { type?: string; content?: string };
    if (typeof parsed === 'object' && parsed !== null) {
      if (parsed.type === 'log') return typeof parsed.content === 'string' ? parsed.content : null;
      return null;
    }
  } catch {
    // not structured
  }
  return payload;
}

export function openLogStreams(
  namespace: string,
  selSources: LogSourceOption[],
  opts: LogStreamOptions & { agents?: string[] },
  onLine: (source: LogSourceOption, raw: string) => void,
  onWarning?: (message: string, allStopped?: boolean) => void,
  deps: LogStreamDeps = {},
): () => void {
  const EventSource = deps.eventSource ?? AuthEventSource;
  const fetchSystemLogText = deps.fetchSystemLogText ?? api.fetchSystemLogText.bind(api);
  const fetchAgentPodLogText = deps.fetchAgentPodLogText ?? api.fetchAgentPodLogText.bind(api);
  const getAgentPods = deps.getAgentPods ?? api.getAgentPods.bind(api);

  const esList: InstanceType<typeof AuthEventSource>[] = [];
  const timers: ReturnType<typeof setTimeout>[] = [];
  let cancelled = false;
  let openStreams = 0;

  const deliver = (source: LogSourceOption, raw: string) => {
    if (!cancelled && raw) onLine(source, raw);
  };

  const openLive = (url: string, source: LogSourceOption) => {
    const replay = createReplayFilter((raw) => deliver(source, raw), opts.maxLines);
    openStreams++;
    const connect = (attempt: number) => {
      if (cancelled) return;
      const openedAt = Date.now();
      const es = new EventSource(url);
      esList.push(es);
      es.onmessage = (ev: { data: string }) => {
        const line = extractLogLine(ev.data);
        if (line) replay.push(line);
      };
      es.onerror = () => {
        if (cancelled) return;
        es.close();
        esList.splice(esList.indexOf(es), 1);
        const failed = Date.now() - openedAt >= HEALTHY_MS ? 0 : attempt;
        if (failed >= MAX_RETRY) {
          openStreams--;
          onWarning?.(`The live log of ${source.label} has stopped. Reload the page to continue.`, openStreams === 0);
          return;
        }
        timers.push(
          setTimeout(() => {
            replay.reconnect();
            connect(failed + 1);
          }, Math.min(1000 * 2 ** failed, 15000)),
        );
      };
    };
    connect(0);
  };

  const openSystemPod = (source: LogSourceOption, container?: string) => {
    const params = {
      container,
      tail: opts.maxLines,
      previous: opts.previous,
      sinceSeconds: opts.sinceSeconds,
    };
    if (opts.live && !opts.previous) {
      openLive(api.getSystemLogStreamUrl(source.pod as string, params), source);
    } else {
      fetchSystemLogText(source.pod as string, params)
        .then((text) => {
          if (cancelled) return;
          text
            .split('\n')
            .filter((l) => l.length > 0)
            .forEach((l) => deliver(source, l));
        })
        .catch(() => onWarning?.('Logs not available.'));
    }
  };

  const openAgent = (source: LogSourceOption) => {
    const name = source.agent as string;
    getAgentPods(namespace, name)
      .then((podResp) => {
        if (cancelled) return;
        const pod = (podResp.pods ?? [])[0];
        if (!pod) {
          onWarning?.(`Agent ${name} is not reachable.`);
          return;
        }
        const container = pod.containers?.[0];
        if (opts.live && !opts.previous) {
          openLive(
            api.getAgentPodLogsUrl(namespace, name, pod.name, {
              container,
              tail: opts.maxLines,
              follow: true,
              sinceSeconds: opts.sinceSeconds,
            }),
            source,
          );
        } else {
          fetchAgentPodLogText(namespace, name, pod.name, {
            container,
            tail: opts.maxLines,
            previous: opts.previous,
            sinceSeconds: opts.sinceSeconds,
          })
            .then((text) => {
              if (cancelled) return;
              text
                .split('\n')
                .filter((l) => l.length > 0)
                .forEach((l) => deliver(source, l));
            })
            .catch((error) => onWarning?.(unavailable(name, error)));
        }
      })
      .catch((error) => {
        if (!cancelled) onWarning?.(unavailable(name, error));
      });
  };

  for (const s of selSources) {
    if (s.pod) {
      openSystemPod(s, opts.container || undefined);
    } else if (s.id === 'agent:all') {
      for (const a of opts.agents ?? []) {
        openAgent({ ...s, id: `agent:${a}`, label: a, group: 'agents', agent: a });
      }
    } else if (s.agent) {
      openAgent(s);
    }
  }

  return () => {
    cancelled = true;
    timers.forEach((t) => clearTimeout(t));
    esList.forEach((es) => es.close());
  };
}
