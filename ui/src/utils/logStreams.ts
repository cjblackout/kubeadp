// Copyright Contributors to the kubeadp project

// Shared opening of pod log streams for the log screen (system pods and agent
// pods). Both the Logs page and the agent Logs tab go through here, so the
// retry, dedup and line-extraction behaviour is implemented once.

import { AuthEventSource } from '../auth';
import api, { type AgentPodInfo } from '../api/client';
import type { LogSourceOption } from './logTypes';

// How many lines the server returns for the initial window and one-shot reads.
const TAIL_LINES = 500;
const MAX_RETRY = 5;

// A reconnect replays the tail of the log; keep the last raw lines per source
// so a line that was already delivered is not shown twice.
const DEDUP_WINDOW = 500;

export interface LogStreamOptions {
  live: boolean;
  previous: boolean;
  container?: string;
  sinceSeconds?: number;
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
  onWarning?: (message: string) => void,
  deps: LogStreamDeps = {},
): () => void {
  const EventSource = deps.eventSource ?? AuthEventSource;
  const fetchSystemLogText = deps.fetchSystemLogText ?? api.fetchSystemLogText.bind(api);
  const fetchAgentPodLogText = deps.fetchAgentPodLogText ?? api.fetchAgentPodLogText.bind(api);
  const getAgentPods = deps.getAgentPods ?? api.getAgentPods.bind(api);

  const esList: InstanceType<typeof AuthEventSource>[] = [];
  const timers: ReturnType<typeof setTimeout>[] = [];
  let cancelled = false;

  const seen = new Map<string, { set: Set<string>; list: string[] }>();
  const deliver = (source: LogSourceOption, raw: string) => {
    if (cancelled || !raw) return;
    let entry = seen.get(source.id);
    if (!entry) {
      entry = { set: new Set(), list: [] };
      seen.set(source.id, entry);
    }
    if (entry.set.has(raw)) return;
    entry.set.add(raw);
    entry.list.push(raw);
    while (entry.list.length > DEDUP_WINDOW) {
      entry.set.delete(entry.list.shift() as string);
    }
    onLine(source, raw);
  };

  const openLive = (url: string, source: LogSourceOption, attempt = 0) => {
    if (cancelled) return;
    const es = new EventSource(url);
    esList.push(es);
    es.onmessage = (ev: { data: string }) => {
      const line = extractLogLine(ev.data);
      if (line) deliver(source, line);
    };
    es.onerror = () => {
      if (cancelled) return;
      es.close();
      if (attempt < MAX_RETRY) {
        const t = setTimeout(() => openLive(url, source, attempt + 1), Math.min(1000 * 2 ** attempt, 15000));
        timers.push(t);
      }
    };
  };

  const openSystemPod = (source: LogSourceOption, container?: string) => {
    const params = {
      container,
      tail: TAIL_LINES,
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
              tail: TAIL_LINES,
              follow: true,
              sinceSeconds: opts.sinceSeconds,
            }),
            source,
          );
        } else {
          fetchAgentPodLogText(namespace, name, pod.name, {
            container,
            tail: TAIL_LINES,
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
            .catch(() => onWarning?.(`Agent ${name} is not reachable.`));
        }
      })
      .catch(() => {
        if (!cancelled) onWarning?.(`Agent ${name} is not reachable.`);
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
