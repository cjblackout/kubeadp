import { buildQuery, request, requestText, withQuery } from './transport';
import type { QueryEntry } from './transport';
import type { SpecPatch, FilterParams } from './types/common';
import type { Job, JobListResponse, ListJobsParams } from './types/jobs';
import type { Agent, AgentListResponse, AgentTemplate, AgentTemplateListResponse } from './types/agents';
import type { AgentSession, AgentSessionListResponse } from './types/sessions';
import type { CronJob, CronJobListResponse } from './types/cronjobs';
import type { Project, ProjectListResponse } from './types/projects';
import type { TeamListResponse } from './types/teams';
// Generic resource client: one declarative spec per kind builds the standard
// listAll/list/get/getYaml/create/patch/update/delete/suspend/resume methods.

/** Declares a query param: name on the params object, optional wire key, and
 *  whether to include defined-but-falsy values (e.g. offset 0). */
export interface QueryParamSpec {
  name: string;
  key?: string;
  includeWhenDefined?: boolean;
}

export interface ResourceSpec<Name extends string = string> {
  /** The plural API path segment, e.g. 'jobs'. */
  path: string;
  /** The method-name suffix, e.g. 'Job' -> listJobs, getJob, ... */
  name: Name;
  /** Cluster-scoped list available at `/${path}`. */
  listAll?: boolean;
  allParams?: readonly QueryParamSpec[];
  /** Namespace-scoped list available at `/namespaces/${ns}/${path}`. */
  list?: boolean;
  listParams?: readonly QueryParamSpec[];
  get?: boolean;
  getYaml?: boolean;
  /** create(namespace, body) -> POST body. */
  create?: boolean;
  /** create(namespace, name, spec) -> POST { metadata: {name}, spec }. */
  createNamed?: boolean;
  patch?: boolean;
  update?: boolean;
  del?: boolean;
  suspend?: boolean;
  resume?: boolean;
}

/** True when the runtime spec has flag K set to the literal `true`. */
type Flag<S, K extends PropertyKey> = [K extends keyof S ? S[K] : undefined] extends [true] ? true : false;

/** The functions a built resource exposes, typed precisely from the spec flags. */
export type Resource<Obj, Name extends string, ListP, ListR, S extends ResourceSpec<Name>> = (
  Flag<S, 'listAll'> extends true
    ? { [K in `listAll${Name}`]: (params?: ListP) => Promise<ListR> }
    : {}
) & (
  Flag<S, 'list'> extends true
    ? { [K in `list${Name}`]: (namespace: string, params?: ListP) => Promise<ListR> }
    : {}
) & (
  Flag<S, 'get'> extends true
    ? { [K in `get${Name}`]: (namespace: string, name: string) => Promise<Obj> }
    : {}
) & (
  Flag<S, 'getYaml'> extends true
    ? { [K in `get${Name}Yaml`]: (namespace: string, name: string) => Promise<string> }
    : {}
) & (
  Flag<S, 'create'> extends true
    ? (Flag<S, 'createNamed'> extends true
        ? { [K in `create${Name}`]: (namespace: string, name: string, spec: unknown) => Promise<Obj> }
        : { [K in `create${Name}`]: (namespace: string, body: unknown) => Promise<Obj> })
    : {}
) & (
  Flag<S, 'patch'> extends true
    ? { [K in `patch${Name}`]: (namespace: string, name: string, patch: SpecPatch) => Promise<Obj> }
    : {}
) & (
  Flag<S, 'update'> extends true
    ? { [K in `update${Name}`]: (namespace: string, name: string, data: unknown) => Promise<Obj> }
    : {}
) & (
  Flag<S, 'del'> extends true
    ? { [K in `delete${Name}`]: (namespace: string, name: string) => Promise<void> }
    : {}
) & (
  Flag<S, 'suspend'> extends true
    ? { [K in `suspend${Name}`]: (namespace: string, name: string) => Promise<Obj> }
    : {}
) & (
  Flag<S, 'resume'> extends true
    ? { [K in `resume${Name}`]: (namespace: string, name: string) => Promise<Obj> }
    : {}
);

function queryFor(qp: readonly QueryParamSpec[] | undefined, params: Record<string, unknown> | undefined): string {
  return buildQuery(
    (qp ?? []).map((p): QueryEntry => ({
      key: p.key ?? p.name,
      value: params?.[p.name],
      includeWhenDefined: p.includeWhenDefined,
    })),
  );
}

export function buildResource<
  Obj,
  Name extends string,
  ListP = FilterParams,
  ListR = unknown,
  S extends ResourceSpec<Name> = ResourceSpec<Name>,
>(
  spec: S,
): Resource<Obj, Name, ListP, ListR, S> {
  const path = spec.path;
  const suffix = spec.name;
  const r: Record<string, Function> = {};

  if (spec.listAll) {
    r[`listAll${suffix}`] = (params?: ListP) =>
      request<ListR>(withQuery(`/${path}`, queryFor(spec.allParams ?? spec.listParams, params as Record<string, unknown>)));
  }
  if (spec.list) {
    r[`list${suffix}`] = (namespace: string, params?: ListP) =>
      request<ListR>(withQuery(`/namespaces/${namespace}/${path}`, queryFor(spec.listParams, params as Record<string, unknown>)));
  }
  if (spec.get) {
    r[`get${suffix}`] = (namespace: string, name: string) =>
      request<Obj>(`/namespaces/${namespace}/${path}/${name}`);
  }
  if (spec.getYaml) {
    r[`get${suffix}Yaml`] = (namespace: string, name: string) =>
      requestText(`/namespaces/${namespace}/${path}/${name}?output=yaml`);
  }
  if (spec.create) {
    if (spec.createNamed) {
      r[`create${suffix}`] = (namespace: string, name: string, specInput: unknown) =>
        request<Obj>(`/namespaces/${namespace}/${path}`, {
          method: 'POST',
          body: JSON.stringify({ metadata: { name }, spec: specInput }),
        });
    } else {
      r[`create${suffix}`] = (namespace: string, body: unknown) =>
        request<Obj>(`/namespaces/${namespace}/${path}`, {
          method: 'POST',
          body: JSON.stringify(body),
        });
    }
  }
  if (spec.patch) {
    r[`patch${suffix}`] = (namespace: string, name: string, patch: SpecPatch) =>
      request<Obj>(`/namespaces/${namespace}/${path}/${name}`, {
        method: 'PATCH',
        body: JSON.stringify(patch),
      });
  }
  if (spec.update) {
    r[`update${suffix}`] = (namespace: string, name: string, data: unknown) =>
      request<Obj>(`/namespaces/${namespace}/${path}/${name}`, {
        method: 'PUT',
        body: JSON.stringify(data),
      });
  }
  if (spec.del) {
    r[`delete${suffix}`] = (namespace: string, name: string) =>
      request<void>(`/namespaces/${namespace}/${path}/${name}`, { method: 'DELETE' });
  }
  if (spec.suspend) {
    r[`suspend${suffix}`] = (namespace: string, name: string) =>
      request<Obj>(`/namespaces/${namespace}/${path}/${name}/suspend`, { method: 'POST' });
  }
  if (spec.resume) {
    r[`resume${suffix}`] = (namespace: string, name: string) =>
      request<Obj>(`/namespaces/${namespace}/${path}/${name}/resume`, { method: 'POST' });
  }
  return r as unknown as Resource<Obj, Name, ListP, ListR, S>;
}

// Query builders per kind, in the exact wire order of the original hand-written code.
const jobParams: QueryParamSpec[] = [
  { name: 'name' },
  { name: 'labelSelector' },
  { name: 'state' },
  { name: 'limit' },
  { name: 'offset', includeWhenDefined: true },
  { name: 'sortBy' },
  { name: 'sortOrder' },
];

const agentParams: QueryParamSpec[] = [
  { name: 'name' },
  { name: 'labelSelector' },
  { name: 'limit' },
  { name: 'offset', includeWhenDefined: true },
  { name: 'sortOrder' },
];

const sessionParams: QueryParamSpec[] = [
  { name: 'name' },
  { name: 'limit' },
  { name: 'offset', includeWhenDefined: true },
  { name: 'sortOrder' },
];

const cronParams: QueryParamSpec[] = [
  { name: 'name' },
  { name: 'labelSelector' },
  { name: 'limit' },
  { name: 'offset', includeWhenDefined: true },
  { name: 'sortOrder' },
];

const teamParams: QueryParamSpec[] = [
  { name: 'name' },
  { name: 'limit' },
  { name: 'offset', includeWhenDefined: true },
];

/**
 * The generic per-kind resource methods. Each kind is a short declarative spec;
 * the factory collapses the duplicated list query-builders and thin CRUD one-liners.
 */
export const resources = {
  ...buildResource<Job, 'Job', ListJobsParams, JobListResponse>({
    path: 'jobs',
    name: 'Job',
    listAll: true,
    allParams: jobParams,
    list: true,
    listParams: jobParams,
    get: true,
    getYaml: true,
    create: true,
    del: true,
  } as const),
  ...buildResource<Agent, 'Agent', FilterParams, AgentListResponse>({
    path: 'agents',
    name: 'Agent',
    listAll: true,
    allParams: agentParams,
    list: true,
    listParams: agentParams,
    get: true,
    getYaml: true,
    create: true,
    createNamed: true,
    patch: true,
    del: true,
    suspend: true,
    resume: true,
  } as const),
  ...buildResource<AgentSession, 'AgentSession', FilterParams, AgentSessionListResponse>({
    path: 'agentsessions',
    name: 'AgentSession',
    listAll: true,
    allParams: sessionParams,
    list: true,
    listParams: sessionParams,
    get: true,
    create: true,
    patch: true,
    del: true,
  } as const),
  ...buildResource<AgentTemplate, 'AgentTemplate', FilterParams, AgentTemplateListResponse>({
    path: 'agenttemplates',
    name: 'AgentTemplate',
    listAll: true,
    allParams: cronParams,
    list: true,
    listParams: cronParams,
    get: true,
    getYaml: true,
    create: true,
    createNamed: true,
    patch: true,
    del: true,
  } as const),
  ...buildResource<CronJob, 'CronJob', FilterParams, CronJobListResponse>({
    path: 'cronjobs',
    name: 'CronJob',
    listAll: true,
    allParams: cronParams,
    list: true,
    listParams: cronParams,
    get: true,
    getYaml: true,
    create: true,
    patch: true,
    update: true,
    del: true,
    suspend: true,
    resume: true,
  } as const),
  ...buildResource<Project, 'Project', FilterParams, ProjectListResponse>({
    path: 'projects',
    name: 'Project',
    list: true,
    listParams: [],
    get: true,
    create: true,
    patch: true,
    update: true,
    del: true,
  } as const),
  ...buildResource<unknown, 'Team', FilterParams, TeamListResponse>({
    path: 'teams',
    name: 'Team',
    list: true,
    listParams: teamParams,
    create: true,
    update: true,
    del: true,
  } as const),
};
