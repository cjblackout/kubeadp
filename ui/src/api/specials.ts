import type { OpenAPISchemaNode } from '../components/pod/schemaValidator';
import {
  API_BASE,
  fetchCheckedResponse,
  request,
  requestText,
} from './transport';
import { normalizeAuthStart } from './types/agents';
import type { SpecPatch, ContextContentResponse, StorageClassInfo, AccessSpec, FilterParams } from './types/common';
import type { Job, JobFileEntry, TodoItem, JobListResponse } from './types/jobs';
import type {
  Agent,
  AgentQuota,
  AgentPodsResponse,
  AuthCredentialsRequest,
  AuthCredentialsResponse,
  AuthDeleteResponse,
  AuthMethodsResponse,
  AuthStartRequest,
  AuthStartResponse,
  AuthStatusResponse,
  CapabilitiesResponse,
  GCRequest,
  GCResult,
  ModelEntry,
  QuotaResponse,
  WorkerJob,
} from './types/agents';
import type { AgentSession, ShareTokenResponse, UpdateShareRequest } from './types/sessions';
import type { Team } from './types/teams';
import type { ProjectRepoBranchesResponse } from './types/projects';
import type { AccessDiscoveryResponse, AccessRolesResponse } from './types/access';
import type { ListRolesResponse, RoleItem, RoleRequest, RoleWriteResponse, SetRoleAvailableRequest } from './types/roles';
import type { ConfigResponse } from './types/config';
import type { ServerInfo, NamespaceList } from './types/config';
import type { SystemLogsResponse, LogEntry } from './types/system';
import type {
  A2ADirectoryResponse,
  A2ACanMessageQuery,
  A2ACanMessageResponse,
  A2APolicyItem,
  A2APolicyListResponse,
  A2APolicyCreateRequest,
  A2APolicyUpdateRequest,
  A2AAuditQueryResponse,
} from './types/a2a';
// Non-generic endpoints that cannot be expressed by the resource factory.

export const specials = {
  // Info
  getInfo: () => request<ServerInfo>('/info'),
  getNamespaces: () => request<NamespaceList>('/namespaces'),

  // System control-plane logs
  getSystemLogSources: () => request<SystemLogsResponse>('/system/logs'),
  fetchSystemLogText: (
    pod: string,
    params?: { container?: string; tail?: number; previous?: boolean; sinceSeconds?: number },
  ) => {
    const sp = new URLSearchParams();
    if (params?.container) sp.set('container', params.container);
    if (params?.tail !== undefined) sp.set('tail', String(params.tail));
    if (params?.previous) sp.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) sp.set('sinceSeconds', String(params.sinceSeconds));
    const qs = sp.toString();
    return requestText(`/system/logs/${encodeURIComponent(pod)}${qs ? `?${qs}` : ''}`);
  },
  getSystemLogStreamUrl: (
    pod: string,
    params?: { container?: string; tail?: number; previous?: boolean; sinceSeconds?: number },
  ): string => {
    const sp = new URLSearchParams();
    if (params?.container) sp.set('container', params.container);
    if (params?.tail !== undefined) sp.set('tail', String(params.tail));
    if (params?.previous) sp.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) sp.set('sinceSeconds', String(params.sinceSeconds));
    sp.set('follow', 'true');
    const qs = sp.toString();
    return `${API_BASE}/system/logs/${encodeURIComponent(pod)}${qs ? `?${qs}` : ''}`;
  },

  stopJob: (namespace: string, name: string) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}/stop`, {
      method: 'POST',
    }),

  /** Changes the display name of a job; the object name is immutable. */
  patchJobDisplayName: (namespace: string, name: string, displayName: string, generation?: number) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}`, {
      method: 'PATCH',
      body: JSON.stringify({ generation, spec: { displayName } }),
    }),

  /** Asks the server for the object name a session or job would derive from a
   * display name and agent, without creating anything. The naming rule lives
   * only on the server; the console never duplicates it. */
  previewObjectName: (namespace: string, resource: 'agentsessions' | 'jobs', displayName: string, agentName: string) =>
    request<{ name: string }>(`/namespaces/${namespace}/${resource}/name-preview`, {
      method: 'POST',
      body: JSON.stringify({ displayName, agentName }),
    }),

  // Job Actions
  retryJob: (namespace: string, name: string, prompt?: string, compact?: boolean, model?: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/retry`, {
      method: 'POST',
      body: JSON.stringify({ prompt, compact, model }),
    }),

  killJob: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/kill`, {
      method: 'POST',
    }),

  commitJob: (namespace: string, name: string, message: string, only?: string[], exclude?: string[]) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/commit`, {
      method: 'POST',
      body: JSON.stringify({ message, only, exclude }),
    }),

  discardJob: (namespace: string, name: string, files: string[]) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/discard`, {
      method: 'POST',
      body: JSON.stringify({ files }),
    }),

  cleanJob: (namespace: string, name: string, force?: boolean, purgeLog?: boolean) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/clean`, {
      method: 'POST',
      body: JSON.stringify({ force, purge_log: purgeLog }),
    }),

  reviewJob: (namespace: string, name: string, reviewerModel?: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/review`, {
      method: 'POST',
      body: JSON.stringify({ reviewer_model: reviewerModel }),
    }),

  messageJob: (namespace: string, name: string, text: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/message`, {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),

  interruptJob: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/interrupt`, {
      method: 'POST',
    }),

  pauseJob: (namespace: string, name: string, paused: boolean) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/pause`, {
      method: 'POST',
      body: JSON.stringify({ paused }),
    }),

  compactJob: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/compact`, {
      method: 'POST',
    }),

  forkJob: (namespace: string, name: string, prompt?: string, model?: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/fork`, {
      method: 'POST',
      body: JSON.stringify({ prompt, model }),
    }),

  resumeJob: (namespace: string, name: string, prompt?: string) =>
    request<{ status: string; actionId?: string }>(`/namespaces/${namespace}/jobs/${name}/resume`, {
      method: 'POST',
      body: JSON.stringify({ prompt }),
    }),

  unrevertJob: (namespace: string, name: string) =>
    request<{ status: string; actionId?: string }>(`/namespaces/${namespace}/jobs/${name}/unrevert`, {
      method: 'POST',
    }),

  revertJob: (namespace: string, name: string, commit: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/jobs/${name}/revert`, {
      method: 'POST',
      body: JSON.stringify({ commit }),
    }),

  getJobDiff: (namespace: string, name: string, stat?: boolean) =>
    requestText(`/namespaces/${namespace}/jobs/${name}/diff${stat ? '?stat=true' : ''}`),

  getRunFiles: (kind: 'jobs' | 'agentsessions', namespace: string, name: string, path?: string, depth?: number) => {
    const p = new URLSearchParams();
    if (path) p.set('path', path);
    if (depth) p.set('depth', depth.toString());
    const q = p.toString();
    return request<JobFileEntry[]>(`/namespaces/${namespace}/${kind}/${name}/files${q ? `?${q}` : ''}`);
  },

  getRunFile: async (kind: 'jobs' | 'agentsessions', namespace: string, name: string, path: string, lines?: string, maxBytes?: number): Promise<string> => {
    const p = new URLSearchParams({ path });
    if (lines) p.set('lines', lines);
    if (maxBytes) p.set('max_bytes', maxBytes.toString());
    return requestText(`/namespaces/${namespace}/${kind}/${name}/cat?${p.toString()}`);
  },

  /**
   * A portion of the job log as plain text. `offset` and `limit` are in bytes;
   * `next_offset` is where the next portion starts and `has_more` (when present)
   * says whether more follows.
   */
  getJobLog: (namespace: string, name: string, offset?: number, limit?: number) => {
    const p = new URLSearchParams();
    if (offset !== undefined) p.set('offset', offset.toString());
    if (limit !== undefined) p.set('limit', limit.toString());
    const q = p.toString();
    return request<{ log: string; next_offset: number; has_more?: boolean }>(`/namespaces/${namespace}/jobs/${name}/job-log${q ? `?${q}` : ''}`);
  },

  /**
   * The engine session as typed entries, from an offset on. `limit` caps the
   * read in bytes; `next_offset` is where the next portion starts.
   */
  getJobTranscript: (namespace: string, name: string, offset = 0, limit?: number) => {
    const p = new URLSearchParams({ 'format': 'json', offset: offset.toString() });
    if (limit !== undefined) p.set('limit', limit.toString());
    return request<{ entries: LogEntry[] | null; next_offset: number; has_more?: boolean }>(
      `/namespaces/${namespace}/jobs/${name}/job-log?${p.toString()}`,
    );
  },

  /** The final response of the engine in full. */
  getJobReport: (namespace: string, name: string) =>
    request<{ report: string }>(`/namespaces/${namespace}/jobs/${name}/report`),

  getJobTodo: (namespace: string, name: string) =>
    request<TodoItem[]>(`/namespaces/${namespace}/jobs/${name}/todo`),

  getJobPermissions: (namespace: string, name: string) =>
    request<string[]>(`/namespaces/${namespace}/jobs/${name}/permissions`),

  getJobExportUrl: (namespace: string, name: string, message?: string) => {
    const p = new URLSearchParams();
    if (message) p.set('message', message);
    const q = p.toString();
    return `${API_BASE}/namespaces/${namespace}/jobs/${name}/export${q ? `?${q}` : ''}`;
  },

  getJobEventsUrl: (namespace: string, name: string) =>
    `${API_BASE}/namespaces/${namespace}/jobs/${name}/events`,

  // Log streaming - returns an EventSource for SSE
  getJobLogsUrl: (namespace: string, name: string, container?: string) => {
    const params = new URLSearchParams();
    if (container) params.set('container', container);
    const queryString = params.toString();
    return `${API_BASE}/namespaces/${namespace}/jobs/${name}/logs${queryString ? `?${queryString}` : ''}`;
  },

  // CronJob actions and history
  triggerCronJob: (namespace: string, name: string) =>
    request<{ message: string }>(`/namespaces/${namespace}/cronjobs/${name}/trigger`, { method: 'POST' }),

  getCronJobHistory: (namespace: string, name: string, params?: FilterParams) => {
    const searchParams = new URLSearchParams();
    if (params?.limit) searchParams.set('limit', params.limit.toString());
    if (params?.offset !== undefined) searchParams.set('offset', params.offset.toString());
    if (params?.sortOrder) searchParams.set('sortOrder', params.sortOrder);
    const queryString = searchParams.toString();
    return request<JobListResponse>(`/namespaces/${namespace}/cronjobs/${name}/history${queryString ? `?${queryString}` : ''}`);
  },

  // Agent Quota (provider enforcement snapshot)
  getAgentQuota: (namespace: string, name: string) =>
    request<AgentQuota>(`/namespaces/${namespace}/agents/${name}/quota`),

  refreshAgentQuota: async (namespace: string, name: string): Promise<AgentQuota> => {
    const response = await fetchCheckedResponse(`/namespaces/${namespace}/agents/${name}/quota/refresh`, {
      method: 'POST',
    });
    return response.json();
  },

  overrideJobQuota: (namespace: string, name: string) =>
    request<{ overridden: boolean }>(`/namespaces/${namespace}/jobs/${name}/quota-override`, { method: 'POST' }),

  // Whether the current user may start a quota-held job anyway (the right the
  // quota-override action requires).
  getQuotaOverrideRight: (namespace: string, name: string) =>
    request<{ allowed: boolean }>(`/namespaces/${namespace}/jobs/${name}/quota-override/right`),

  // Session Share
  getSessionShare: (namespace: string, name: string) =>
    request<ShareTokenResponse>(`/namespaces/${namespace}/agentsessions/${name}/share`),

  updateSessionShare: (namespace: string, name: string, data: UpdateShareRequest) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/share`, {
      method: 'POST',
      body: JSON.stringify(data),
    }),

  deleteSessionShare: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/share`, {
      method: 'DELETE',
    }),

  // Agent Session actions
  startAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/start`, { method: 'POST' }),

  stopAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/stop`, { method: 'POST' }),

  restartAgentSession: (namespace: string, name: string) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/restart`, { method: 'POST' }),

  getAgentSessionLog: (namespace: string, name: string, tail?: number) => {
    const p = new URLSearchParams();
    if (tail) p.set('tail', tail.toString());
    const q = p.toString();
    return requestText(`/namespaces/${namespace}/agentsessions/${name}/log${q ? `?${q}` : ''}`);
  },

  messageAgentSession: (namespace: string, name: string, text: string) =>
    request<any>(`/namespaces/${namespace}/agentsessions/${name}/message`, {
      method: 'POST',
      body: JSON.stringify({ text }),
    }),

  getTeam: (namespace: string, group: string) =>
    request<Team>(`/namespaces/${namespace}/teams/${encodeURIComponent(group)}`),

  moveTeamMember: (namespace: string, group: string, agent: string, targetTeam: string) =>
    request<unknown>(`/namespaces/${namespace}/teams/${group}/members/${agent}/move`, {
      method: 'POST',
      body: JSON.stringify({ targetTeam }),
    }),

  getFeatures: (namespace?: string, kind?: string, name?: string) => {
    const params = new URLSearchParams();
    if (namespace) params.set('namespace', namespace);
    if (kind) params.set('kind', kind);
    if (name) params.set('name', name);
    return request<{ features: Record<string, { enabled: boolean; reason?: string; configFlow?: string }> }>(
      `/features?${params.toString()}`,
    );
  },

  // Agent Worker API
  getAgentWorkerInfo: (namespace: string, name: string) =>
    request<any>(`/namespaces/${namespace}/agents/${name}/worker/info`),

  getAgentWorkerCapabilities: (namespace: string, name: string) =>
    request<CapabilitiesResponse>(`/namespaces/${namespace}/agents/${name}/worker/capabilities`),

  getAgentWorkerModels: (namespace: string, name: string) =>
    request<ModelEntry[]>(`/namespaces/${namespace}/agents/${name}/worker/models`),

  getAgentWorkerQuota: (namespace: string, name: string, fresh?: boolean) =>
    request<QuotaResponse>(`/namespaces/${namespace}/agents/${name}/worker/quota${fresh ? '?fresh=true' : ''}`),

  getProjectContextContent: (namespace: string, name: string, context: string) =>
    request<ContextContentResponse>(`/namespaces/${namespace}/projects/${name}/contexts/${encodeURIComponent(context)}`),

  getAgentWorkerJobs: (namespace: string, name: string, filter?: { project?: string; engine?: string; status?: string }) => {
    const p = new URLSearchParams();
    if (filter?.project) p.set('project', filter.project);
    if (filter?.engine) p.set('engine', filter.engine);
    if (filter?.status) p.set('status', filter.status);
    const q = p.toString();
    return request<WorkerJob[]>(`/namespaces/${namespace}/agents/${name}/worker/jobs${q ? `?${q}` : ''}`);
  },

  updateAgentNow: (namespace: string, name: string) =>
    request<Agent>(`/namespaces/${namespace}/agents/${name}/update-now`, { method: 'POST' }),

  getAgentWorkerAuthStatus: (namespace: string, name: string) =>
    request<AuthStatusResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/status`),

  getAgentWorkerAuthMethods: (namespace: string, name: string) =>
    request<AuthMethodsResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/methods`),

  setAgentWorkerAuthCredentials: (namespace: string, name: string, req: AuthCredentialsRequest) =>
    request<AuthCredentialsResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/credentials`, {
      method: 'PUT',
      body: JSON.stringify(req),
    }),

  deleteAgentWorkerAuthCredentials: (namespace: string, name: string, provider: string) =>
    request<AuthDeleteResponse>(
      `/namespaces/${namespace}/agents/${name}/worker/auth/credentials/${encodeURIComponent(provider)}`,
      { method: 'DELETE' }
    ),

  startAgentWorkerAuth: (namespace: string, name: string, req?: AuthStartRequest) =>
    request<AuthStartResponse>(`/namespaces/${namespace}/agents/${name}/worker/auth/start`, {
      method: 'POST',
      body: JSON.stringify(req || {}),
    }).then((res) => normalizeAuthStart(res)),

  submitAgentWorkerAuthCode: (namespace: string, name: string, code: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/auth/code`, {
      method: 'POST',
      body: JSON.stringify({ code }),
    }),

  cancelAgentWorkerAuth: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/auth/cancel`, { method: 'POST' }),

  runAgentWorkerGC: (namespace: string, name: string, req?: GCRequest) =>
    request<GCResult>(`/namespaces/${namespace}/agents/${name}/worker/gc`, {
      method: 'POST',
      body: JSON.stringify(req || {}),
    }),

  initAgentWorker: (namespace: string, name: string, req?: any) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/init`, {
      method: 'POST',
      body: JSON.stringify(req || {}),
    }),

  repairAgentWorkerJobs: (namespace: string, name: string) =>
    request<{ status: string }>(`/namespaces/${namespace}/agents/${name}/worker/jobs/repair`, { method: 'POST' }),

  listProjectRepoBranches: (namespace: string, name: string, repo: string) =>
    request<ProjectRepoBranchesResponse>(
      `/namespaces/${namespace}/projects/${name}/repos/${encodeURIComponent(repo)}/branches`,
    ),

  getAgentPods: (namespace: string, name: string) =>
    request<AgentPodsResponse>(`/namespaces/${namespace}/agents/${name}/pods`),

  fetchAgentPodLogText: (
    namespace: string,
    name: string,
    pod: string,
    params?: { container?: string; tail?: number; previous?: boolean; sinceSeconds?: number },
  ) => {
    const p = new URLSearchParams();
    if (params?.container) p.set('container', params.container);
    if (params?.tail !== undefined) p.set('tail', String(params.tail));
    if (params?.previous) p.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) p.set('sinceSeconds', String(params.sinceSeconds));
    const q = p.toString();
    return requestText(
      `/namespaces/${namespace}/agents/${name}/pods/${encodeURIComponent(pod)}/logs${q ? `?${q}` : ''}`,
    );
  },
  getAgentPodLogsUrl: (
    namespace: string,
    name: string,
    pod: string,
    params?: { container?: string; tail?: number; follow?: boolean; previous?: boolean; sinceSeconds?: number },
  ) => {
    const p = new URLSearchParams();
    if (params?.container) p.set('container', params.container);
    if (params?.tail !== undefined) p.set('tail', String(params.tail));
    if (params?.follow !== undefined) p.set('follow', String(params.follow));
    if (params?.previous) p.set('previous', 'true');
    if (params?.sinceSeconds !== undefined) p.set('sinceSeconds', String(params.sinceSeconds));
    const q = p.toString();
    return `${API_BASE}/namespaces/${namespace}/agents/${name}/pods/${encodeURIComponent(pod)}/logs${q ? `?${q}` : ''}`;
  },

  getAccessRoles: (namespace: string, params?: { resource?: 'agents' | 'agentsessions' | 'jobs' | 'cronjobs'; name?: string }) => {
    const p = new URLSearchParams();
    if (params?.resource) p.set('resource', params.resource);
    if (params?.name) p.set('name', params.name);
    const q = p.toString();
    return request<AccessRolesResponse>(`/namespaces/${namespace}/access/roles${q ? `?${q}` : ''}`);
  },

  getAccessDiscovery: (namespace: string) =>
    request<AccessDiscoveryResponse>(`/namespaces/${namespace}/access/discovery`),

  updateSessionAccess: (namespace: string, name: string, access: AccessSpec | null, generation: number) =>
    request<AgentSession>(`/namespaces/${namespace}/agentsessions/${name}/access`, {
      method: 'PUT',
      body: JSON.stringify({ access, generation }),
    }),

  updateJobAccess: (namespace: string, name: string, access: AccessSpec | null, generation: number) =>
    request<Job>(`/namespaces/${namespace}/jobs/${name}/access`, {
      method: 'PUT',
      body: JSON.stringify({ access, generation }),
    }),

  listReferences: (
    namespace: string,
    kind:
      | 'secrets'
      | 'configmaps'
      | 'persistentvolumeclaims'
      | 'runtimeclasses'
      | 'csidrivers'
      | 'secretstores'
      | 'clustersecretstores',
  ) =>
    request<{ kind: string; items: string[] }>(`/namespaces/${namespace}/references/${kind}`),

  /** The names of the keys of a Secret or ConfigMap, never their values. */
  listReferenceKeys: (namespace: string, kind: 'secrets' | 'configmaps', name: string) =>
    request<{ items: string[] }>(`/namespaces/${namespace}/references/${kind}/${encodeURIComponent(name)}/keys`),

  listStorageClasses: (namespace: string) =>
    request<{ items: StorageClassInfo[] }>(`/namespaces/${namespace}/storageclasses`),

  getSchema: (kind: string) =>
    request<{ kind: string; version?: string; schema?: OpenAPISchemaNode }>(`/schemas/${kind}`),

  listAllRoles: (namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<ListRolesResponse>(`/roles${q}`);
  },
  listRoles: (namespace: string) => request<ListRolesResponse>(`/namespaces/${namespace}/roles`),
  createRole: (namespace: string, body: RoleRequest) =>
    request<RoleWriteResponse>(`/namespaces/${namespace}/roles`, { method: 'POST', body: JSON.stringify(body) }),
  getRole: (namespace: string, name: string) => request<RoleItem>(`/namespaces/${namespace}/roles/${name}`),
  updateRole: (namespace: string, name: string, body: RoleRequest) =>
    request<RoleWriteResponse>(`/namespaces/${namespace}/roles/${name}`, { method: 'PUT', body: JSON.stringify(body) }),
  deleteRole: (namespace: string, name: string) => request<void>(`/namespaces/${namespace}/roles/${name}`, { method: 'DELETE' }),
  setRoleAvailable: (namespace: string, name: string, available: boolean) =>
    request<SetRoleAvailableRequest>(`/namespaces/${namespace}/roles/${name}/available`, { method: 'POST', body: JSON.stringify({ available }) }),

  listClusterRoles: (namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<ListRolesResponse>(`/clusterroles${q}`);
  },
  createClusterRole: (body: RoleRequest) =>
    request<RoleWriteResponse>(`/clusterroles`, { method: 'POST', body: JSON.stringify(body) }),
  getClusterRole: (name: string, namespace?: string) => {
    const q = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<RoleItem>(`/clusterroles/${name}${q}`);
  },
  updateClusterRole: (name: string, body: RoleRequest) =>
    request<RoleWriteResponse>(`/clusterroles/${name}`, { method: 'PUT', body: JSON.stringify(body) }),
  deleteClusterRole: (name: string) => request<void>(`/clusterroles/${name}`, { method: 'DELETE' }),
  setClusterRoleAvailable: (name: string, available: boolean) =>
    request<SetRoleAvailableRequest>(`/clusterroles/${name}/available`, { method: 'POST', body: JSON.stringify({ available }) }),

  // Config (cluster-scoped singleton)
  getConfig: () => request<ConfigResponse>('/config'),

  updateConfig: (data: Record<string, unknown>) =>
    request<ConfigResponse>('/config', {
      method: 'PUT',
      body: JSON.stringify(data),
    }),

  patchConfig: (patch: SpecPatch) =>
    request<ConfigResponse>('/config', {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  getConfigYaml: () => requestText(`/config?output=yaml`),
};

export const a2aApi = {
  getDirectory: async (namespace?: string): Promise<A2ADirectoryResponse> => {
    const query = namespace ? `?namespace=${encodeURIComponent(namespace)}` : '';
    return request<A2ADirectoryResponse>(`/a2a/v1/directory${query}`);
  },
  canMessage: async (
    namespace: string,
    params: A2ACanMessageQuery
  ): Promise<A2ACanMessageResponse> => {
    const search = new URLSearchParams({ from: params.from, to: params.to });
    if (params.fromKind) search.set('fromKind', params.fromKind);
    if (params.toKind) search.set('toKind', params.toKind);
    if (params.toNamespace) search.set('toNamespace', params.toNamespace);
    if (params.action) search.set('action', params.action);
    return request<A2ACanMessageResponse>(
      `/namespaces/${encodeURIComponent(namespace)}/a2a/can-message?${search.toString()}`
    );
  },
  listPolicies: async (namespace: string): Promise<A2APolicyListResponse> => {
    return request<A2APolicyListResponse>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies`
    );
  },
  getPolicy: async (namespace: string, name: string): Promise<A2APolicyItem> => {
    return request<A2APolicyItem>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`
    );
  },
  createPolicy: async (
    namespace: string,
    req: A2APolicyCreateRequest
  ): Promise<A2APolicyItem> => {
    return request<A2APolicyItem>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies`,
      {
        method: 'POST',
        body: JSON.stringify(req),
      }
    );
  },
  updatePolicy: async (
    namespace: string,
    name: string,
    req: A2APolicyUpdateRequest
  ): Promise<A2APolicyItem> => {
    return request<A2APolicyItem>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`,
      {
        method: 'PUT',
        body: JSON.stringify(req),
      }
    );
  },
  deletePolicy: async (namespace: string, name: string): Promise<void> => {
    await request<void>(
      `/namespaces/${encodeURIComponent(namespace)}/a2apolicies/${encodeURIComponent(name)}`,
      { method: 'DELETE' }
    );
  },
  getAudit: async (namespace?: string, limit = 100): Promise<A2AAuditQueryResponse> => {
    const params = new URLSearchParams({ limit: String(limit) });
    if (namespace) params.set('namespace', namespace);
    return request<A2AAuditQueryResponse>(`/a2a/v1/audit?${params.toString()}`);
  },
};
