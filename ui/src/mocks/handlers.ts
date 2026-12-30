// MSW request handlers for API mocking (tests + browser dev mode)

import { http, HttpResponse } from 'msw';
import {
  mockNamespaces,
  mockJobs,
  mockAgents,
  mockAgentTemplates,
  mockAgentSessions,
  mockCronJobs,
  mockCronJobHistory,
  mockConfig,
  mockSystemLogSources,
  mockSystemLogLines,
  mockAgentQuota,
  mockProjects,
  mockProjectBranches,
  mockAccessRoles,
  mockAccessDiscovery,
  mockA2ADirectory,
  mockA2APolicies,
  mockA2AAuditRows,
  mockRoleItems,
  paginateList,
} from './data';
import type { Job, Agent, AgentTemplate, CronJob, Team, AgentSession } from '../api/client';

const API_BASE = '/api/v1';

// Tracks the last agent-quota refresh to enforce the 5s rate limit in the mock.
let lastAgentQuotaRefresh = 0;

function filterByName<T extends { name: string; displayName?: string }>(items: T[], name?: string | null): T[] {
  if (!name) return items;
  return items.filter(
    (item) => item.name.includes(name) || (item.displayName != null && item.displayName.includes(name)),
  );
}

function filterByNamespace<T extends { namespace: string }>(items: T[], namespace?: string): T[] {
  if (!namespace) return items;
  return items.filter((item) => item.namespace === namespace);
}

// previewName mirrors the server's display-name → object-name derivation in the
// mock layer only, so the console create forms can show a live preview while
// running against mocked data. The real naming rule lives on the server.
function previewName(displayName: string, agentName: string): string {
  const label = displayName
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-+|-+$/g, '');
  if (!label) return '';
  const candidate = `${label}-${agentName}`;
  if (candidate.length <= 63) return candidate;
  return candidate.slice(0, 54) + '-' + candidate.length.toString(16).padStart(8, '0');
}

function filterByLabels<T extends { labels?: Record<string, string> }>(items: T[], selector?: string | null): T[] {
  if (!selector) return items;
  const parts = selector.split(',').map((s) => s.trim());
  return items.filter((item) => {
    return parts.every((part) => {
      if (part.startsWith('!')) {
        const key = part.slice(1);
        return !item.labels?.[key];
      }
      if (part.includes('=')) {
        const [key, value] = part.split('=');
        return item.labels?.[key] === value;
      }
      // Key existence check
      return item.labels?.[part] !== undefined;
    });
  });
}

function parseListParams(url: URL) {
  // Mirror the server: limit is clamped to at most 100 and defaults to 20.
  const limit = parseInt(url.searchParams.get('limit') || '20', 10);
  return {
    name: url.searchParams.get('name'),
    labelSelector: url.searchParams.get('labelSelector'),
    limit: Number.isFinite(limit) ? Math.min(limit, 100) : 20,
    offset: parseInt(url.searchParams.get('offset') || '0', 10),
    sortOrder: url.searchParams.get('sortOrder') || 'desc',
    state: url.searchParams.get('state'),
  };
}

function sortByCreatedAt<T extends { createdAt: string }>(items: T[], order: string): T[] {
  return [...items].sort((a, b) => {
    const diff = new Date(a.createdAt).getTime() - new Date(b.createdAt).getTime();
    return order === 'asc' ? diff : -diff;
  });
}

function buildJobListResponse(jobs: Job[], url: URL) {
  const params = parseListParams(url);
  let filtered = filterByName(jobs, params.name);
  filtered = filterByLabels(filtered, params.labelSelector);
  if (params.state) {
    // The server matches a comma-separated list of states case-insensitively.
    const wanted = params.state.split(',').map((p) => p.trim().toLowerCase());
    filtered = filtered.filter((t) => wanted.includes((t.phase || '').toLowerCase()));
  }
  filtered = sortByCreatedAt(filtered, params.sortOrder);
  const { items, pagination } = paginateList(filtered, params.limit, params.offset);
  return { jobs: items, total: filtered.length, pagination };
}

function buildAgentListResponse(agents: Agent[], url: URL) {
  const params = parseListParams(url);
  let filtered = filterByName(agents, params.name);
  filtered = filterByLabels(filtered, params.labelSelector);
  filtered = sortByCreatedAt(filtered, params.sortOrder);
  const { items, pagination } = paginateList(filtered, params.limit, params.offset);
  return { agents: items, total: filtered.length, pagination };
}

function buildCronJobListResponse(cronJobs: CronJob[], url: URL) {
  const params = parseListParams(url);
  let filtered = filterByName(cronJobs, params.name);
  filtered = filterByLabels(filtered, params.labelSelector);
  filtered = sortByCreatedAt(filtered, params.sortOrder);
  const { items, pagination } = paginateList(filtered, params.limit, params.offset);
  return { cronJobs: items, total: filtered.length, pagination };
}

function buildTemplateListResponse(templates: AgentTemplate[], url: URL) {
  const params = parseListParams(url);
  let filtered = filterByName(templates, params.name);
  filtered = filterByLabels(filtered, params.labelSelector);
  filtered = sortByCreatedAt(filtered, params.sortOrder);
  const { items, pagination } = paginateList(filtered, params.limit, params.offset);
  return { templates: items, total: filtered.length, pagination };
}

// computeTeams derives the team view for a namespace from the mock Agents,
// AgentSessions and Jobs, mirroring the server's internal/teams computation.
function computeTeams(namespace: string): Team[] {
  const agents = filterByNamespace(mockAgents, namespace);
  const groups = new Map<string, Agent[]>();
  for (const a of agents) {
    const teamName = a.teamRef?.name;
    if (!teamName) continue;
    const list = groups.get(teamName) || [];
    list.push(a);
    groups.set(teamName, list);
  }

  const sessions = filterByNamespace(mockAgentSessions, namespace);
  const jobs = filterByNamespace(mockJobs, namespace);

  const teams: Team[] = [];
  for (const [group, members] of groups) {
    const memberNames = new Set(members.map((m) => m.name));
    const memberSessions = sessions.filter((s) => memberNames.has(s.agentName));
    const sessionNames = new Set(memberSessions.map((s) => s.name));

    const isSessionJob = (j: Job) => {
      const os = j.labels?.['kubeadp.io/origin-session'];
      return !!os && sessionNames.has(os);
    };

    const memberJobs = jobs.filter((j) => j.agentRef && memberNames.has(j.agentRef.name));
    const running = memberJobs.filter((j) => j.phase === 'Running').length;
    const queued = memberJobs.filter((j) => j.phase === 'Pending' || j.phase === 'Queued').length;

    const membersView = members
      .map((m) => {
        const mJobs = memberJobs.filter((j) => j.agentRef?.name === m.name);
        const active = mJobs.filter((j) => j.phase === 'Running' || j.phase === 'Pending' || j.phase === 'Queued').length;
        const mSessions = memberSessions
          .filter((s) => s.agentName === m.name)
          .map((s) => ({
            name: s.name,
            phase: s.phase,
            engine: s.engine,
            restarts: s.restartCount ?? 0,
            jobs: memberJobs
              .filter((j) => isSessionJob(j) && j.labels?.['kubeadp.io/origin-session'] === s.name)
              .map((j) => ({ name: j.name, state: j.phase })),
          }));
        return {
          name: m.name,
          hosts: (m.hosts && m.hosts.length > 0 ? m.hosts : ['jobs', 'sessions']) as ('jobs' | 'sessions')[],
          ready: !!m.serverStatus?.ready,
          suspended: !!m.serverStatus?.suspended,
          activeJobs: active,
          sessions: mSessions.length ? mSessions : undefined,
        };
      })
      .sort((a, b) => a.name.localeCompare(b.name));

    const suspendedCount = membersView.filter((m) => m.suspended).length;
    // A suspended member is off on purpose: it does not count for readiness.
    const teamReady = membersView.filter((m) => !m.suspended).every((m) => m.ready);
    let valid = membersView.length > 0;
    let status: 'Healthy' | 'Incomplete' | 'Unavailable' = 'Healthy';
    let reason = 'AllMembersReady';
    let message = 'All team members are ready';
    if (!valid) {
      status = 'Incomplete';
      reason = 'NoAgents';
      message = 'No agents reference this team';
    } else if (suspendedCount === membersView.length) {
      status = 'Unavailable';
      valid = false;
      reason = 'AllMembersSuspended';
      message = 'All team members are suspended';
    } else if (!teamReady) {
      status = 'Unavailable';
      valid = false;
      reason = 'SomeMembersNotReady';
      message = 'One or more team members are not ready';
    }
    teams.push({
      group,
      valid,
      status,
      reason: message,
      members: membersView,
      jobs: { running, queued },
      conditions: [
        {
          type: 'TeamValid',
          status: valid ? 'True' : 'False',
          reason,
          message,
        },
      ],
    });
  }
  return teams.sort((a, b) => a.group.localeCompare(b.group));
}

function buildAgentSessionListResponse(sessions: AgentSession[], url: URL) {
  const params = parseListParams(url);
  let filtered = filterByName(sessions, params.name);
  const phase = url.searchParams.get('phase');
  if (phase) {
    filtered = filtered.filter((s) => s.phase === phase);
  }
  filtered = sortByCreatedAt(filtered, params.sortOrder);
  const { items, pagination } = paginateList(filtered, params.limit, params.offset);
  return { sessions: items, total: filtered.length, pagination };
}

/** The stored spec of a mock agent or template: its spec fields under their own names. */
function storedSpec({ hosts, engine, profile, workspaceDir, teamRef, projects, worker, podSpec }: Partial<Agent>) {
  return { hosts, engine, profile, workspaceDir, teamRef, projects, worker, podSpec };
}

export const handlers = [
  // === Server info ===
  http.get(`${API_BASE}/info`, () => {
    return HttpResponse.json({ version: '0.0.15-mock', auth: { mode: 'token' } });
  }),

  // === Namespaces ===
  http.get(`${API_BASE}/namespaces`, () => {
    return HttpResponse.json(mockNamespaces);
  }),

  // === Config ===
  http.put(`${API_BASE}/config`, () => {
    return HttpResponse.json(mockConfig);
  }),

  http.get(`${API_BASE}/config`, ({ request }) => {
    const url = new URL(request.url);
    if (url.searchParams.get('output') === 'yaml') {
      return new HttpResponse(
        `apiVersion: kubeadp.io/v1alpha1\nkind: KubeadpConfig\nmetadata:\n  name: cluster\nspec:\n  cleanup:\n    ttlSecondsAfterFinished: 86400\n    maxRetainedJobs: 100`,
        { headers: { 'Content-Type': 'text/plain' } },
      );
    }
    return HttpResponse.json(mockConfig);
  }),

  // === System control-plane logs ===
  http.get(`${API_BASE}/system/logs`, () => {
    return HttpResponse.json(mockSystemLogSources);
  }),

  http.get(`${API_BASE}/system/logs/:pod`, ({ request }) => {
    const url = new URL(request.url);
    const follow = url.searchParams.get('follow') === 'true';
    if (follow) {
      const encoder = new TextEncoder();
      const stream = new ReadableStream({
        start(controller) {
          let i = 0;
          let timer: ReturnType<typeof setTimeout>;
          const tick = () => {
            if (i < mockSystemLogLines.length) {
              controller.enqueue(
                encoder.encode(`data: ${JSON.stringify({ type: 'log', content: mockSystemLogLines[i] })}\n\n`),
              );
              i++;
              timer = setTimeout(tick, 25);
            } else {
              controller.enqueue(encoder.encode(`data: ${JSON.stringify({ type: 'done' })}\n\n`));
              controller.close();
            }
          };
          timer = setTimeout(tick, 25);
        },
      });
      return new HttpResponse(stream, {
        headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' },
      });
    }
    return new HttpResponse(mockSystemLogLines.join('\n'), {
      headers: { 'Content-Type': 'text/plain' },
    });
  }),

  // === Jobs ===
  http.get(`${API_BASE}/jobs`, ({ request }) => {
    const url = new URL(request.url);
    return HttpResponse.json(buildJobListResponse(mockJobs, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/jobs`, ({ params, request }) => {
    const url = new URL(request.url);
    const filtered = filterByNamespace(mockJobs, params.namespace as string);
    return HttpResponse.json(buildJobListResponse(filtered, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/jobs/:name`, ({ params, request }) => {
    const { namespace, name } = params;
    const url = new URL(request.url);
    const job = mockJobs.find((t) => t.namespace === namespace && t.name === name);
    if (!job) {
      return HttpResponse.json({ error: 'job not found' }, { status: 404 });
    }
    if (url.searchParams.get('output') === 'yaml') {
      return new HttpResponse(
        `apiVersion: kubeadp.io/v1alpha1\nkind: Job\nmetadata:\n  name: ${name}\n  namespace: ${namespace}\nspec:\n  agentRef:\n    name: ${job.agentRef?.name || 'unknown'}\n  description: "${job.description || ''}"`,
        { headers: { 'Content-Type': 'text/plain' } },
      );
    }
    return HttpResponse.json(job);
  }),

  http.post(`${API_BASE}/namespaces/:namespace/jobs`, async ({ params, request }) => {
    const { namespace } = params;
    const body = await request.json() as Record<string, unknown>;
    const newJob: Job = {
      name: (body.name as string) || `job-${Date.now()}`,
      namespace: namespace as string,
      phase: 'Pending',
      description: body.description as string,
      agentRef: body.agentRef as { name: string },
      createdAt: new Date().toISOString(),
    };
    return HttpResponse.json(newJob, { status: 201 });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/jobs/name-preview`, async ({ request }) => {
    const body = await request.json() as { displayName?: string; agentName?: string };
    return HttpResponse.json({ name: previewName(body.displayName || '', body.agentName || '') });
  }),

  http.patch(`${API_BASE}/namespaces/:namespace/jobs/:name`, async ({ params, request }) => {
    const { namespace, name } = params;
    const body = await request.json() as { spec?: { displayName?: string } };
    const job = mockJobs.find((t) => t.namespace === namespace && t.name === name);
    if (!job) {
      return HttpResponse.json({ error: 'job not found' }, { status: 404 });
    }
    job.displayName = body.spec?.displayName;
    job.generation = (job.generation ?? 0) + 1;
    return HttpResponse.json(job);
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/jobs/:name`, ({ params }) => {
    const { namespace, name } = params;
    const job = mockJobs.find((t) => t.namespace === namespace && t.name === name);
    if (!job) {
      return HttpResponse.json({ error: 'job not found' }, { status: 404 });
    }
    return new HttpResponse(null, { status: 204 });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/jobs/:name/stop`, ({ params }) => {
    const { namespace, name } = params;
    const job = mockJobs.find((t) => t.namespace === namespace && t.name === name);
    if (!job) {
      return HttpResponse.json({ error: 'job not found' }, { status: 404 });
    }
    return HttpResponse.json({ ...job, phase: 'Completed' });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/jobs/:name/quota-override`, ({ params }) => {
    const { namespace, name } = params;
    const job = mockJobs.find((t) => t.namespace === namespace && t.name === name);
    if (!job) {
      return HttpResponse.json({ error: 'job not found' }, { status: 404 });
    }
    return HttpResponse.json({ overridden: true });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/jobs/:name/quota-override/right`, () => {
    return HttpResponse.json({ allowed: true });
  }),

  // Job logs - SSE stream
  http.get(`${API_BASE}/namespaces/:namespace/jobs/:name/logs`, ({ params }) => {
    const { name } = params;
    const encoder = new TextEncoder();
    const stream = new ReadableStream({
      start(controller) {
        const lines = [
          `data: ${JSON.stringify({ type: 'status', phase: 'Running' })}\n\n`,
          `data: ${JSON.stringify({ type: 'log', content: `[${name}] Starting job execution...` })}\n\n`,
          `data: ${JSON.stringify({ type: 'log', content: `[${name}] Cloning repository...` })}\n\n`,
          `data: ${JSON.stringify({ type: 'log', content: `[${name}] Running opencode agent...` })}\n\n`,
          `data: ${JSON.stringify({ type: 'log', content: `[${name}] Analyzing codebase structure...` })}\n\n`,
          `data: ${JSON.stringify({ type: 'log', content: `[${name}] Generating solution...` })}\n\n`,
        ];
        let i = 0;
        const interval = setInterval(() => {
          if (i < lines.length) {
            controller.enqueue(encoder.encode(lines[i]));
            i++;
          } else {
            // Send periodic heartbeat logs
            controller.enqueue(
              encoder.encode(`data: ${JSON.stringify({ type: 'log', content: `[${name}] Working... (${i - lines.length + 1}s)` })}\n\n`),
            );
            i++;
          }
        }, 1000);
        // Clean up after 60s
        setTimeout(() => {
          clearInterval(interval);
          controller.enqueue(
            encoder.encode(`data: ${JSON.stringify({ type: 'complete', message: 'Job completed' })}\n\n`),
          );
          controller.close();
        }, 60000);
      },
    });
    return new HttpResponse(stream, {
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' },
    });
  }),

  // === Agents ===
  http.get(`${API_BASE}/agents`, ({ request }) => {
    const url = new URL(request.url);
    return HttpResponse.json(buildAgentListResponse(mockAgents, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agents`, ({ params, request }) => {
    const url = new URL(request.url);
    const filtered = filterByNamespace(mockAgents, params.namespace as string);
    return HttpResponse.json(buildAgentListResponse(filtered, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agents/:name`, ({ params, request }) => {
    const { namespace, name } = params;
    const url = new URL(request.url);
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    if (url.searchParams.get('output') === 'yaml') {
      return new HttpResponse(
        `apiVersion: kubeadp.io/v1alpha1\nkind: Agent\nmetadata:\n  name: ${name}\n  namespace: ${namespace}\nspec:\n  workspaceDir: ${agent.workspaceDir || '/workspace'}`,
        { headers: { 'Content-Type': 'text/plain' } },
      );
    }
    return HttpResponse.json({ ...agent, spec: storedSpec(agent) });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agents`, async ({ params, request }) => {
    const { namespace } = params;
    const body = await request.json() as Record<string, unknown>;
    const { metadata, spec } = body as { metadata: { name: string }; spec: Record<string, unknown> };
    const agentName = metadata.name;
    const newAgent: Agent = {
      name: agentName,
      namespace: namespace as string,
      profile: spec.profile as string,
      workspaceDir: (spec.workspaceDir as string) || '/workspace',
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: new Date().toISOString(),
      serverStatus: {
        deploymentName: `${agentName}-server`,
        serviceName: agentName,
        url: `http://${agentName}.${namespace}.svc.cluster.local:4096`,
        ready: false,
        port: 4096,
        suspended: false,
      },
    };
    return HttpResponse.json(newAgent, { status: 201 });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/agents/:name`, ({ params }) => {
    const { namespace, name } = params;
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    return new HttpResponse(null, { status: 204 });
  }),

  http.patch(`${API_BASE}/namespaces/:namespace/agents/:name`, async ({ params, request }) => {
    const { namespace, name } = params;
    const found = mockAgents.find((x) => x.namespace === namespace && x.name === name);
    if (!found) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    const { spec } = await request.json() as { spec: Record<string, unknown> };
    return HttpResponse.json({ ...found, ...spec });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/agents/:name`, async ({ params, request }) => {
    const { namespace, name } = params;
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    const body = await request.text();
    return new HttpResponse(body, { headers: { 'Content-Type': 'text/plain' } });
  }),

  // Agent quota snapshot (GET is the initial, cached read; the panel never polls)
  http.get(`${API_BASE}/namespaces/:namespace/agents/:name/quota`, ({ params }) => {
    const { namespace, name } = params;
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    return HttpResponse.json(mockAgentQuota);
  }),

  // Explicit refresh: POST then replace. Rate-limited to one per 5s (429 + Retry-After).
  http.post(`${API_BASE}/namespaces/:namespace/agents/:name/quota/refresh`, ({ params }) => {
    const { namespace, name } = params;
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    const now = Date.now();
    if (now - lastAgentQuotaRefresh < 5000) {
      return new HttpResponse(JSON.stringify({ error: 'quota refresh rate limited' }), {
        status: 429,
        headers: { 'Content-Type': 'application/json', 'Retry-After': '5' },
      });
    }
    lastAgentQuotaRefresh = now;
    return HttpResponse.json(mockAgentQuota);
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agentsessions/:name/share`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'session not found' }, { status: 404 });
    }
    return HttpResponse.json({
      enabled: session.share?.enabled || false,
      readOnly: session.share?.readOnly ?? true,
      url: session.share?.url || '',
      active: session.share?.active || false,
    });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agentsessions/:name/share`, async ({ params, request }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'session not found' }, { status: 404 });
    }
    const body = await request.json() as Record<string, unknown>;
    return HttpResponse.json({
      enabled: body.enabled ?? true,
      readOnly: body.readOnly ?? true,
      url: `http://localhost:2746/s/mock-token-${name}`,
      active: true,
    });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/agentsessions/:name/share`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'session not found' }, { status: 404 });
    }
    return HttpResponse.json({ enabled: false, readOnly: true, url: '', active: false });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agents/:name/suspend`, ({ params }) => {
    const { namespace, name } = params;
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    return HttpResponse.json({
      ...agent,
      serverStatus: { ...agent.serverStatus, suspended: true, ready: false },
    });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agents/:name/resume`, ({ params }) => {
    const { namespace, name } = params;
    const agent = mockAgents.find((a) => a.namespace === namespace && a.name === name);
    if (!agent) {
      return HttpResponse.json({ error: 'agent not found' }, { status: 404 });
    }
    return HttpResponse.json({
      ...agent,
      serverStatus: { ...agent.serverStatus, suspended: false, ready: true },
    });
  }),

  // === Teams (computed from agents, sessions and jobs) ===
  http.get(`${API_BASE}/namespaces/:namespace/teams`, ({ params }) => {
    const ns = params.namespace as string;
    const teams = computeTeams(ns);
    return HttpResponse.json({ teams, total: teams.length });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/teams/:group`, ({ params }) => {
    const ns = params.namespace as string;
    const group = params.group as string;
    const team = computeTeams(ns).find((t) => t.group === group);
    if (!team) {
      return HttpResponse.json({ error: 'Team not found' }, { status: 404 });
    }
    return HttpResponse.json(team);
  }),

  http.post(`${API_BASE}/namespaces/:namespace/teams`, async ({ params, request }) => {
    const body = (await request.json()) as Record<string, unknown> & { name?: string };
    if (!body.name) {
      return HttpResponse.json({ error: 'name is required' }, { status: 400 });
    }
    const { name, ...spec } = body;
    const created = {
      metadata: {
        name,
        namespace: params.namespace,
      },
      spec,
    };
    return HttpResponse.json(created, { status: 201 });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/teams/:group`, async ({ params, request }) => {
    const spec = (await request.json()) as Record<string, unknown>;
    return HttpResponse.json({
      metadata: {
        name: params.group,
        namespace: params.namespace,
      },
      spec,
    });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/teams/:group`, () => {
    return new HttpResponse(null, { status: 204 });
  }),

  // === Agent Sessions ===
  http.get(`${API_BASE}/agentsessions`, ({ request }) => {
    const url = new URL(request.url);
    return HttpResponse.json(buildAgentSessionListResponse(mockAgentSessions, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agentsessions`, ({ params, request }) => {
    const url = new URL(request.url);
    const filtered = filterByNamespace(mockAgentSessions, params.namespace as string);
    return HttpResponse.json(buildAgentSessionListResponse(filtered, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agentsessions/:name`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'agentsession not found' }, { status: 404 });
    }
    return HttpResponse.json(session);
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agentsessions`, async ({ params, request }) => {
    const { namespace } = params;
    const body = await request.json() as Record<string, unknown>;
    const newSession: AgentSession = {
      name: (body.name as string) || `sess-${Date.now()}`,
      namespace: namespace as string,
      agentName: (body.agentName as string) || 'orchestrator-agent',
      phase: 'Pending',
      paused: false,
      controlled: false,
      createdAt: new Date().toISOString(),
    };
    return HttpResponse.json(newSession, { status: 201 });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/agentsessions/:name`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'agentsession not found' }, { status: 404 });
    }
    return new HttpResponse(null, { status: 204 });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agentsessions/:name/start`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'agentsession not found' }, { status: 404 });
    }
    return HttpResponse.json({ ...session, phase: 'Running', paused: false, pid: 4242 });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agentsessions/:name/stop`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'agentsession not found' }, { status: 404 });
    }
    return HttpResponse.json({ ...session, phase: 'Stopped', paused: true });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agentsessions/:name/restart`, ({ params }) => {
    const { namespace, name } = params;
    const session = mockAgentSessions.find((s) => s.namespace === namespace && s.name === name);
    if (!session) {
      return HttpResponse.json({ error: 'agentsession not found' }, { status: 404 });
    }
    return HttpResponse.json({ ...session, phase: 'Running', restartCount: (session.restartCount ?? 0) + 1 });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agentsessions/:name/log`, ({ params }) => {
    const { name } = params;
    const events = [
      { time: '2026-12-30T09:00:00Z', level: 'info', component: 'session', event: 'started', session: name, message: `Session ${name} started`, engine: 'opencode' },
      { time: '2026-12-30T09:00:02Z', level: 'info', component: 'session', event: 'signed_in', session: name, message: 'sign-in restored' },
      { time: '2026-12-30T09:00:05Z', level: 'info', component: 'session', event: 'turn_started', session: name, message: `Turn 1 started on ${name}`, model: 'deepseek-v4' },
      { time: '2026-12-30T09:05:00Z', level: 'info', component: 'session', event: 'turn_finished', session: name, message: `Turn 1 finished on ${name}`, duration_ms: 295000 },
    ];
    const log = `${events.map((e) => JSON.stringify(e)).join('\n')}\n`;
    return new HttpResponse(log, { headers: { 'Content-Type': 'text/plain' } });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agentsessions/:name/message`, async ({ params, request }) => {
    const { name } = params;
    const body = await request.json() as Record<string, unknown>;
    return HttpResponse.json({ message: `delivered to ${name}: ${body.text ?? ''}` });
  }),

  // === CronJobs ===
  http.post(`${API_BASE}/namespaces/:namespace/agentsessions/name-preview`, async ({ request }) => {
    const body = await request.json() as { displayName?: string; agentName?: string };
    return HttpResponse.json({ name: previewName(body.displayName || '', body.agentName || '') });
  }),

  http.get(`${API_BASE}/cronjobs`, ({ request }) => {
    const url = new URL(request.url);
    return HttpResponse.json(buildCronJobListResponse(mockCronJobs, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/cronjobs`, ({ params, request }) => {
    const url = new URL(request.url);
    const filtered = filterByNamespace(mockCronJobs, params.namespace as string);
    return HttpResponse.json(buildCronJobListResponse(filtered, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/cronjobs/:name`, ({ params, request }) => {
    const { namespace, name } = params;
    const url = new URL(request.url);
    const cronJob = mockCronJobs.find((ct) => ct.namespace === namespace && ct.name === name);
    if (!cronJob) {
      return HttpResponse.json({ error: 'CronJob not found' }, { status: 404 });
    }
    if (url.searchParams.get('output') === 'yaml') {
      return new HttpResponse(
        `apiVersion: kubeadp.io/v1alpha1\nkind: CronJob\nmetadata:\n  name: ${name}\n  namespace: ${namespace}\nspec:\n  schedule: "${cronJob.schedule}"\n  concurrencyPolicy: ${cronJob.concurrencyPolicy}\n  maxRetainedJobs: ${cronJob.maxRetainedJobs || 10}\n  jobTemplate:\n    spec:\n      agentRef:\n        name: ${cronJob.jobTemplate.agentRef?.name || 'unknown'}\n      description: "${cronJob.jobTemplate.description || ''}"`,
        { headers: { 'Content-Type': 'text/plain' } },
      );
    }
    return HttpResponse.json(cronJob);
  }),

  http.post(`${API_BASE}/namespaces/:namespace/cronjobs`, async ({ params, request }) => {
    const { namespace } = params;
    const body = await request.json() as Record<string, unknown>;
    const newCronJob: CronJob = {
      name: (body.name as string) || `cronjob-${Date.now()}`,
      namespace: namespace as string,
      schedule: body.schedule as string,
      timeZone: body.timeZone as string,
      concurrencyPolicy: (body.concurrencyPolicy as string) || 'Forbid',
      suspend: false,
      maxRetainedJobs: (body.maxRetainedJobs as number) || 10,
      active: 0,
      totalExecutions: 0,
      nextScheduleTime: new Date(Date.now() + 3600000).toISOString(),
      jobTemplate: {
        description: body.description as string,
        agentRef: body.agentRef as { name: string },
      },
      createdAt: new Date().toISOString(),
      conditions: [
        { type: 'Ready', status: 'True', reason: 'Scheduled', message: 'Waiting for next schedule' },
      ],
    };
    return HttpResponse.json(newCronJob, { status: 201 });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/cronjobs/:name`, async ({ params, request }) => {
    const { namespace, name } = params;
    const cronJob = mockCronJobs.find((ct) => ct.namespace === namespace && ct.name === name);
    if (!cronJob) {
      return HttpResponse.json({ error: 'CronJob not found' }, { status: 404 });
    }
    const body = await request.json() as Record<string, unknown>;
    return HttpResponse.json({ ...cronJob, ...body });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/cronjobs/:name`, ({ params }) => {
    const { namespace, name } = params;
    const cronJob = mockCronJobs.find((ct) => ct.namespace === namespace && ct.name === name);
    if (!cronJob) {
      return HttpResponse.json({ error: 'CronJob not found' }, { status: 404 });
    }
    return new HttpResponse(null, { status: 204 });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/cronjobs/:name/suspend`, ({ params }) => {
    const { namespace, name } = params;
    const cronJob = mockCronJobs.find((ct) => ct.namespace === namespace && ct.name === name);
    if (!cronJob) {
      return HttpResponse.json({ error: 'CronJob not found' }, { status: 404 });
    }
    return HttpResponse.json({
      ...cronJob,
      suspend: true,
      nextScheduleTime: null,
      conditions: [{ type: 'Ready', status: 'False', reason: 'Suspended', message: 'CronJob is suspended' }],
    });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/cronjobs/:name/resume`, ({ params }) => {
    const { namespace, name } = params;
    const cronJob = mockCronJobs.find((ct) => ct.namespace === namespace && ct.name === name);
    if (!cronJob) {
      return HttpResponse.json({ error: 'CronJob not found' }, { status: 404 });
    }
    return HttpResponse.json({
      ...cronJob,
      suspend: false,
      nextScheduleTime: new Date(Date.now() + 3600000).toISOString(),
      conditions: [{ type: 'Ready', status: 'True', reason: 'Scheduled', message: 'Job created successfully' }],
    });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/cronjobs/:name/trigger`, ({ params }) => {
    const { name } = params;
    return HttpResponse.json({ message: `CronJob "${name}" triggered` });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/cronjobs/:name/history`, ({ params, request }) => {
    const { name } = params;
    const url = new URL(request.url);
    const historyJobs = mockCronJobHistory.filter(
      (t) => t.labels?.['kubeadp.io/cronjob'] === name,
    );
    return HttpResponse.json(buildJobListResponse(historyJobs.length > 0 ? historyJobs : mockCronJobHistory, url));
  }),

  // === Agent Templates ===
  http.get(`${API_BASE}/agenttemplates`, ({ request }) => {
    const url = new URL(request.url);
    return HttpResponse.json(buildTemplateListResponse(mockAgentTemplates, url));
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agenttemplates`, ({ params, request }) => {
    const url = new URL(request.url);
    const filtered = filterByNamespace(mockAgentTemplates, params.namespace as string);
    return HttpResponse.json(buildTemplateListResponse(filtered, url));
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agenttemplates`, async ({ params, request }) => {
    const { namespace } = params;
    const body = await request.json() as Record<string, unknown>;
    const { metadata, spec } = body as { metadata: { name: string }; spec: Record<string, unknown> };
    const newTemplate: AgentTemplate = {
      name: metadata.name,
      namespace: namespace as string,
      workspaceDir: (spec.workspaceDir as string) || '/workspace',
      agentCount: 0,
      credentialsCount: 0,
      pluginsCount: 0,
      createdAt: new Date().toISOString(),
    };
    return HttpResponse.json(newTemplate, { status: 201 });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/agenttemplates/:name`, ({ params }) => {
    const { namespace, name } = params;
    const template = mockAgentTemplates.find((t) => t.namespace === namespace && t.name === name);
    if (!template) {
      return HttpResponse.json({ error: 'agent template not found' }, { status: 404 });
    }
    return new HttpResponse(null, { status: 204 });
  }),

  http.patch(`${API_BASE}/namespaces/:namespace/agenttemplates/:name`, async ({ params, request }) => {
    const { namespace, name } = params;
    const found = mockAgentTemplates.find((x) => x.namespace === namespace && x.name === name);
    if (!found) {
      return HttpResponse.json({ error: 'agent template not found' }, { status: 404 });
    }
    const { spec } = await request.json() as { spec: Record<string, unknown> };
    return HttpResponse.json({ ...found, ...spec });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/agenttemplates/:name`, async ({ params, request }) => {
    const { namespace, name } = params;
    const template = mockAgentTemplates.find((t) => t.namespace === namespace && t.name === name);
    if (!template) {
      return HttpResponse.json({ error: 'agent template not found' }, { status: 404 });
    }
    const body = await request.text();
    return new HttpResponse(body, { headers: { 'Content-Type': 'text/plain' } });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agenttemplates/:name`, ({ params, request }) => {
    const { namespace, name } = params;
    const url = new URL(request.url);
    const template = mockAgentTemplates.find((t) => t.namespace === namespace && t.name === name);
    if (!template) {
      return HttpResponse.json({ error: 'agent template not found' }, { status: 404 });
    }
    if (url.searchParams.get('output') === 'yaml') {
      return new HttpResponse(
        `apiVersion: kubeadp.io/v1alpha1\nkind: AgentTemplate\nmetadata:\n  name: ${name}\n  namespace: ${namespace}\nspec:\n  workspaceDir: ${template.workspaceDir || '/workspace'}`,
        { headers: { 'Content-Type': 'text/plain' } },
      );
    }
    return HttpResponse.json({ ...template, spec: storedSpec(template) });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/projects`, () => {
    return HttpResponse.json({ projects: mockProjects });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/projects`, async ({ params, request }) => {
    const body = (await request.json()) as Record<string, unknown> & {
      name?: string;
      displayName?: string;
      description?: string;
      repos?: Array<{ name: string; git?: { repository?: string; ref?: string } }>;
      spec?: Record<string, unknown>;
    };
    if (!body.name) {
      return HttpResponse.json({ error: 'name is required' }, { status: 400 });
    }
    const { name, spec: nestedSpec, ...rest } = body;
    const spec = { ...(nestedSpec || {}), ...rest };
    const repos = Array.isArray(body.repos)
      ? body.repos.map((r) => ({
          name: r.name,
          url: r.git?.repository || '',
          defaultBranch: r.git?.ref,
        }))
      : [];
    const created = {
      name,
      namespace: params.namespace as string,
      displayName: body.displayName,
      description: body.description,
      repos,
      agents: [],
      valid: false,
      spec,
    };
    return HttpResponse.json(created, { status: 201 });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/projects/:name`, async ({ params, request }) => {
    const spec = (await request.json()) as Record<string, unknown> & {
      displayName?: string;
      description?: string;
      repos?: Array<{ name: string; git?: { repository?: string; ref?: string } }>;
    };
    const existing = mockProjects.find((p) => p.name === params.name);
    const repos = Array.isArray(spec.repos)
      ? spec.repos.map((r) => ({
          name: r.name,
          url: r.git?.repository || '',
          defaultBranch: r.git?.ref,
        }))
      : existing?.repos || [];
    return HttpResponse.json({
      ...(existing || { name: params.name as string, agents: [], valid: true }),
      displayName: spec.displayName,
      description: spec.description,
      repos,
      spec,
    });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/projects/:name`, () => {
    return new HttpResponse(null, { status: 204 });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/projects/:name`, ({ params }) => {
    const project = mockProjects.find((p) => p.name === params.name);
    if (!project) {
      return HttpResponse.json({ error: 'project not found' }, { status: 404 });
    }
    return HttpResponse.json(project);
  }),

  http.get(`${API_BASE}/namespaces/:namespace/projects/:name/repos/:repo/branches`, ({ params }) => {
    const key = `${params.name}/${params.repo}`;
    const entry = mockProjectBranches[key] || { branches: ['main'], default: 'main' };
    return HttpResponse.json(entry);
  }),

  http.get(`${API_BASE}/namespaces/:namespace/access/roles`, () => {
    return HttpResponse.json(mockAccessRoles);
  }),

  http.get(`${API_BASE}/namespaces/:namespace/access/discovery`, () => {
    return HttpResponse.json(mockAccessDiscovery);
  }),

  http.put(`${API_BASE}/namespaces/:namespace/agentsessions/:name/access`, async ({ request, params }) => {
    const body = (await request.json()) as { access: unknown };
    return HttpResponse.json({ name: params.name, namespace: params.namespace, access: body.access });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/jobs/:name/access`, async ({ request, params }) => {
    const body = (await request.json()) as { access: unknown };
    return HttpResponse.json({ name: params.name, namespace: params.namespace, access: body.access });
  }),

  // Agent messaging
  http.get(`${API_BASE}/a2a/v1/directory`, ({ request }) => {
    const url = new URL(request.url);
    const ns = url.searchParams.get('namespace');
    const entries = ns && ns !== '__all__'
      ? mockA2ADirectory.filter((e) => e.namespace === ns)
      : mockA2ADirectory;
    return HttpResponse.json({ entries, total: entries.length });
  }),

  http.get(`${API_BASE}/a2a/v1/audit`, ({ request }) => {
    const url = new URL(request.url);
    const ns = url.searchParams.get('namespace');
    const rows = ns && ns !== '__all__'
      ? mockA2AAuditRows.filter((r) => r.namespace === ns)
      : mockA2AAuditRows;
    return HttpResponse.json({ rows, total: rows.length, truncated: false, enabled: true });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/a2a/can-message`, ({ params, request }) => {
    const url = new URL(request.url);
    const ns = String(params.namespace);
    const from = url.searchParams.get('from') || '';
    const to = url.searchParams.get('to') || '';
    const action = url.searchParams.get('action') || 'send';
    const toNamespace = url.searchParams.get('toNamespace') || ns;
    const fromEntry = mockA2ADirectory.find((e) => e.name === from && e.namespace === ns);
    const toEntry = mockA2ADirectory.find((e) => e.name === to && e.namespace === toNamespace);
    const runRef = (e: (typeof mockA2ADirectory)[number] | undefined, name: string, namespace: string) => ({
      kind: e?.kind || 'agent',
      name,
      agent: e?.agent || name,
      namespace,
    });
    const base = {
      from: runRef(fromEntry, from, ns),
      to: runRef(toEntry, to, toNamespace),
      action,
    };
    if (!fromEntry) {
      return HttpResponse.json({ ...base, allowed: false, decision: 'unknown_sender', reason: 'The sender does not exist or is not running.' });
    }
    if (!toEntry) {
      return HttpResponse.json({ ...base, allowed: false, decision: 'unknown_receiver', reason: 'The receiver does not exist or is not running.' });
    }
    // Mirror the server evaluation on the mock rules: a refusing rule wins,
    // otherwise an allowing rule, otherwise the default refusal.
    const matches = (selector: { team?: string; agent?: string; labels?: Record<string, string> } | undefined, entry: (typeof mockA2ADirectory)[number]) => {
      if (!selector) return true;
      if (selector.team && selector.team !== entry.team) return false;
      // The Agent selector names the directory entry itself.
      if (selector.agent && selector.agent !== entry.name) return false;
      // The principal's labels are the hosting Agent's labels; directory
      // entries carry no labels of their own.
      const hostName = entry.kind === 'agent' ? entry.name : entry.agent;
      const hostLabels = (mockAgents.find((a) => a.name === hostName)?.labels as Record<string, string> | undefined) || {};
      if (selector.labels) {
        return Object.entries(selector.labels).every(([k, v]) => hostLabels[k] === v);
      }
      return true;
    };
    let denyingRule = '';
    let allowingRule = '';
    for (const pol of mockA2APolicies) {
      for (const rule of pol.spec.rules) {
        if (!(rule.actions as readonly string[]).includes(action)) continue;
        if (!matches(rule.from, fromEntry) || !matches(rule.to, toEntry)) continue;
        if (rule.effect === 'Deny' && !denyingRule) denyingRule = `${pol.namespace}/${pol.name}/${rule.name}`;
        if (rule.effect === 'Allow' && !allowingRule) allowingRule = `${pol.namespace}/${pol.name}/${rule.name}`;
      }
    }
    if (denyingRule) {
      return HttpResponse.json({ ...base, allowed: false, decision: 'denied_by_rule', rule: denyingRule, reason: `Refused by rule ${denyingRule}.` });
    }
    if (allowingRule) {
      return HttpResponse.json({ ...base, allowed: true, decision: 'allowed', rule: allowingRule, reason: `Allowed by rule ${allowingRule}.` });
    }
    return HttpResponse.json({ ...base, allowed: false, decision: 'denied_by_default', reason: 'No rule allows this; everything that no rule allows is refused.' });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/a2apolicies`, ({ params }) => {
    const ns = String(params.namespace);
    const items = mockA2APolicies.map((p) => ({ ...p, namespace: ns }));
    return HttpResponse.json({ items, total: items.length });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/a2apolicies/:name`, ({ params }) => {
    const pol = mockA2APolicies.find((p) => p.name === params.name);
    if (!pol) {
      return HttpResponse.json({ error: 'policy not found' }, { status: 404 });
    }
    return HttpResponse.json({ ...pol, namespace: String(params.namespace) });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/a2apolicies`, async ({ params, request }) => {
    const body = (await request.json()) as { name: string; labels?: Record<string, string>; spec: { rules: unknown[] } };
    const created = {
      name: body.name,
      namespace: String(params.namespace),
      labels: body.labels || {},
      spec: body.spec,
      ready: true,
      generation: 1,
      observedGeneration: 1,
      bundleRevision: 13,
      createdAt: new Date().toISOString(),
    };
    return HttpResponse.json(created, { status: 201 });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/a2apolicies/:name`, async ({ params, request }) => {
    const body = (await request.json()) as { generation?: number; labels?: Record<string, string>; spec: { rules: unknown[] } };
    return HttpResponse.json({
      name: String(params.name),
      namespace: String(params.namespace),
      labels: body.labels || {},
      spec: body.spec,
      ready: true,
      generation: (body.generation ?? 1) + 1,
      observedGeneration: (body.generation ?? 1) + 1,
      bundleRevision: 13,
      createdAt: new Date().toISOString(),
    });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/a2apolicies/:name`, () => {
    return new HttpResponse(null, { status: 204 });
  }),

  // Worker Auth routes
  http.get(`${API_BASE}/namespaces/:namespace/agents/:name/worker/models`, () =>
    HttpResponse.json([
      { id: 'opencode/big-pickle', name: 'Big Pickle' },
      { id: 'anthropic/claude-sonnet-5-5', name: 'Claude Sonnet 5.5' },
      { id: 'openai/gpt-5', name: 'GPT-5' },
      { id: 'google/gemini-2.5-pro', name: 'Gemini 2.5 Pro' },
    ]),
  ),

  http.get(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/status`, () => {
    return HttpResponse.json({
      authenticated: true,
      engine: 'opencode',
      providers: [{ id: 'anthropic', authenticated: true, auth_type: 'api' }],
    });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/methods`, () => {
    return HttpResponse.json({
      engine: 'opencode',
      providers: [
        {
          id: 'anthropic',
          name: 'Anthropic',
          configured: true,
          auth_type: 'api',
          methods: [
            { id: 'api', label: 'API Key', type: 'api', fields: [{ name: 'api_key', label: 'Anthropic API Key', secret: true }] },
          ],
        },
        {
          id: 'openai',
          name: 'OpenAI',
          configured: false,
          methods: [
            { id: 'api', label: 'API Key', type: 'api', fields: [{ name: 'api_key', label: 'OpenAI API Key', secret: true }] },
            { id: 'chatgpt-headless', label: 'ChatGPT Pro/Plus', type: 'oauth_auto' },
          ],
        },
      ],
    });
  }),

  http.put(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/credentials`, async ({ request }) => {
    const body = (await request.json()) as { provider?: string; api_key?: string };
    if (!body.provider || !body.api_key) {
      return HttpResponse.json({ error: 'provider and api_key are required' }, { status: 400 });
    }
    return HttpResponse.json({ authenticated: true, engine: 'opencode', provider: body.provider });
  }),

  http.delete(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/credentials/:provider`, ({ params }) => {
    return HttpResponse.json({ deleted: true, engine: 'opencode', provider: String(params.provider) });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/start`, () => {
    return HttpResponse.json({
      authenticated: false,
      engine: 'opencode',
      oauth_url: 'https://auth.example.org/device',
      code: 'ABCD-1234',
      flow_type: 'auto',
      prompt: 'Open the URL and enter the code.',
    });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/code`, () => {
    return HttpResponse.json({ status: 'ok' });
  }),

  http.post(`${API_BASE}/namespaces/:namespace/agents/:name/worker/auth/cancel`, () => {
    return HttpResponse.json({ status: 'cancelled' });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/references/:kind`, ({ params }) => {
    const kind = String(params.kind).toLowerCase();
    const byKind: Record<string, string[]> = {
      secrets: ['github-token', 'registry-creds', 'corp-ca-secret'],
      configmaps: ['agent-config', 'ca-bundle', 'mcp-settings'],
      persistentvolumeclaims: ['shared-skills-pvc', 'datasets-pvc'],
      runtimeclasses: ['gvisor', 'kata', 'runc'],
      csidrivers: ['csi.example.com'],
      secretstores: ['team-vault'],
      clustersecretstores: ['openbao'],
    };
    return HttpResponse.json({
      kind,
      items: byKind[kind] || [],
    });
  }),

  http.get(`${API_BASE}/namespaces/:namespace/references/:kind/:name/keys`, ({ params }) =>
    HttpResponse.json({
      kind: params.kind,
      name: params.name,
      items: params.kind === 'secrets' ? ['password', 'token', 'username'] : ['ca.crt', 'instructions.md'],
    }),
  ),

  http.get(`${API_BASE}/namespaces/:namespace/storageclasses`, () => {
    return HttpResponse.json({
      items: [
        { name: 'standard', provisioner: 'rancher.io/local-path', default: true },
        { name: 'fast-ssd', provisioner: 'csi.example.io/ssd', default: false },
      ],
    });
  }),

  http.get(`${API_BASE}/schemas/:kind`, ({ params }) => {
    const kind = String(params.kind);
    return HttpResponse.json({
      kind,
      version: 'v1alpha1',
      schema: {
        type: 'object',
        properties: {
          podSpec: {
            type: 'object',
            properties: {
              resources: {
                type: 'object',
                properties: {
                  requests: { type: 'object', additionalProperties: { type: 'string' } },
                  limits: { type: 'object', additionalProperties: { type: 'string' } },
                },
              },
              scheduling: {
                type: 'object',
                properties: {
                  affinity: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
                },
              },
              lifecycle: {
                type: 'object',
                properties: {
                  postStart: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
                  preStop: { type: 'object', 'x-kubernetes-preserve-unknown-fields': true },
                },
              },
            },
          },
        },
      },
    });
  }),

  // Roles (all namespaces the caller may see, filtered by kubeadp.io/role=true)
  http.get('/api/v1/roles', ({ request }) => {
    const url = new URL(request.url);
    const ns = url.searchParams.get('namespace');
    const labelled = mockRoleItems.filter(
      (r) => (r.object?.metadata as { labels?: Record<string, string> } | undefined)?.labels?.['kubeadp.io/role'] === 'true',
    );
    return HttpResponse.json({
      items: ns
        ? labelled.filter((r) => r.scope === 'cluster' || r.namespace === ns)
        : labelled,
    });
  }),

  // Roles (namespaced)
  http.get('/api/v1/namespaces/:namespace/roles', ({ params }) => {
    const ns = String(params.namespace ?? 'default');
    return HttpResponse.json({
      items: mockRoleItems.filter(
        (r) =>
          r.scope === 'namespace' &&
          r.namespace === ns &&
          (r.object?.metadata as { labels?: Record<string, string> } | undefined)?.labels?.['kubeadp.io/role'] === 'true',
      ),
    });
  }),
  http.post('/api/v1/namespaces/:namespace/roles', async ({ params, request }) => {
    const ns = String(params.namespace ?? 'default');
    const body = (await request.json().catch(() => ({}))) as Record<string, unknown>;
    return HttpResponse.json(
      {
        item: {
          kind: 'Role',
          name: body.name,
          namespace: ns,
          scope: 'namespace',
          system: false,
          availableForAccess: Boolean(body.availableForAccess),
          releasedHere: true,
          usedBy: [],
          usedByIncomplete: false,
          creationTimestamp: '2026-12-25T00:00:00Z',
          resourceVersion: '999',
          rules: (body.rules as unknown[]) ?? [],
          object: {
            apiVersion: 'rbac.authorization.k8s.io/v1',
            kind: 'Role',
            metadata: {
              name: body.name,
              namespace: ns,
              labels: { 'kubeadp.io/role': 'true' },
            },
            rules: (body.rules as unknown[]) ?? [],
          },
        },
      },
      { status: 201 },
    );
  }),
  http.get('/api/v1/namespaces/:namespace/roles/:name', ({ params }) => {
    const ns = String(params.namespace ?? 'default');
    const name = String(params.name ?? '');
    const item = mockRoleItems.find(
      (r) =>
        r.scope === 'namespace' &&
        r.namespace === ns &&
        r.name === name &&
        (r.object?.metadata as { labels?: Record<string, string> } | undefined)?.labels?.['kubeadp.io/role'] === 'true',
    );
    return item ? HttpResponse.json(item) : HttpResponse.json({ error: 'not found' }, { status: 404 });
  }),
  http.put('/api/v1/namespaces/:namespace/roles/:name', async ({ params, request }) => {
    const ns = String(params.namespace ?? 'default');
    const name = String(params.name ?? '');
    const body = (await request.json().catch(() => ({}))) as Record<string, unknown>;
    return HttpResponse.json({
      item: {
        kind: 'Role',
        name,
        namespace: ns,
        scope: 'namespace',
        system: false,
        availableForAccess: Boolean(body.availableForAccess),
        releasedHere: true,
        usedBy: [],
        usedByIncomplete: false,
        creationTimestamp: '2026-12-01T10:00:00Z',
        resourceVersion: '998',
        rules: (body.rules as unknown[]) ?? [],
      },
    });
  }),
  http.delete('/api/v1/namespaces/:namespace/roles/:name', () => HttpResponse.json(null, { status: 204 })),
  http.post('/api/v1/namespaces/:namespace/roles/:name/available', async ({ request }) => {
    const body = (await request.json().catch(() => ({}))) as Record<string, unknown>;
    return HttpResponse.json({ available: Boolean(body.available) });
  }),

  // Cluster roles
  http.get('/api/v1/clusterroles', () =>
    HttpResponse.json({
      items: mockRoleItems.filter(
        (r) =>
          r.scope === 'cluster' &&
          (r.object?.metadata as { labels?: Record<string, string> } | undefined)?.labels?.['kubeadp.io/role'] === 'true',
      ),
    }),
  ),
  http.post('/api/v1/clusterroles', async ({ request }) => {
    const body = (await request.json().catch(() => ({}))) as Record<string, unknown>;
    return HttpResponse.json(
      {
        item: {
          kind: 'ClusterRole',
          name: body.name,
          scope: 'cluster',
          system: false,
          availableForAccess: Boolean(body.availableForAccess),
          releasedHere: true,
          usedBy: [],
          usedByIncomplete: false,
          creationTimestamp: '2026-12-25T00:00:00Z',
          resourceVersion: '997',
          rules: (body.rules as unknown[]) ?? [],
          object: {
            apiVersion: 'rbac.authorization.k8s.io/v1',
            kind: 'ClusterRole',
            metadata: {
              name: body.name,
              labels: { 'kubeadp.io/role': 'true' },
            },
            rules: (body.rules as unknown[]) ?? [],
          },
        },
      },
      { status: 201 },
    );
  }),
  http.get('/api/v1/clusterroles/:name', ({ params }) => {
    const name = String(params.name ?? '');
    const item = mockRoleItems.find(
      (r) =>
        r.scope === 'cluster' &&
        r.name === name &&
        (r.object?.metadata as { labels?: Record<string, string> } | undefined)?.labels?.['kubeadp.io/role'] === 'true',
    );
    return item ? HttpResponse.json(item) : HttpResponse.json({ error: 'not found' }, { status: 404 });
  }),
  http.put('/api/v1/clusterroles/:name', async ({ params, request }) => {
    const name = String(params.name ?? '');
    const body = (await request.json().catch(() => ({}))) as Record<string, unknown>;
    return HttpResponse.json({
      item: {
        kind: 'ClusterRole',
        name,
        scope: 'cluster',
        system: false,
        availableForAccess: Boolean(body.availableForAccess),
        releasedHere: true,
        usedBy: [],
        usedByIncomplete: false,
        creationTimestamp: '2026-11-20T08:00:00Z',
        resourceVersion: '996',
        rules: (body.rules as unknown[]) ?? [],
      },
    });
  }),
  http.delete('/api/v1/clusterroles/:name', () => HttpResponse.json(null, { status: 204 })),
  http.post('/api/v1/clusterroles/:name/available', async ({ request }) => {
    const body = (await request.json().catch(() => ({}))) as Record<string, unknown>;
    return HttpResponse.json({ available: Boolean(body.available) });
  }),
];
