import { OptionalModelPicker } from './ModelPicker';
import PullSecretsEditor from './PullSecretsEditor';
import { useState, type Dispatch, type SetStateAction } from 'react';
import type { AgentSpecInput, AgentTemplateSpecInput, OrchestratorConfig } from '../api/client';
import { jsonObjectError, list, text } from '../forms/spec';
import { countLeaves, namedRef, pruned, specFields, type SpecFields } from '../forms/specFields';
import { errorClass, inputClass, invalidClass, monoInputClass } from '../lib/formStyles';
import CredentialsEditor, { credentialRows, credentialSpecs, type CredentialRow } from './CredentialsEditor';
import FormField from './FormField';
import { countSet, type FormSectionConfig } from './FormShell';
import type { OpenAPISchemaNode } from './pod/schemaValidator';
import ItemEditorTable from './ItemEditorTable';
import ListEditor from './ListEditor';
import PluginsEditor, { pluginRows, pluginSpecs, type PluginRow } from './PluginsEditor';
import Select from './Select';
import { StorageSection } from './StorageSection';
import { PodSpecEditor, clonePodSpec, invalidYamlError, type InvalidYaml } from './pod';

export const WORK_GROUP = 'Jobs and Sessions';
export const TOOLS_GROUP = 'Credentials and Tools';
export const POD_GROUP = 'Pod';

type AnySpec = AgentSpecInput & AgentTemplateSpecInput;

interface PortRow {
  name: string;
  port: string;
  protocol: string;
}

/** The form state of what an agent and its template have in common. */
export interface AgentSettings {
  /** Fields that are edited in place, under their path in the spec. */
  spec: AnySpec;
  credentials: CredentialRow[];
  plugins: PluginRow[];
  pullSecrets: string[];
  a2aLabels: string[];
  config: string;
  invalidYaml: InvalidYaml;
}

export function agentSettings(stored: AnySpec): AgentSettings {
  const sessions = stored.sessions ?? stored.orchestrator;
  return {
    spec: { ...stored, sessions, orchestrator: undefined, podSpec: clonePodSpec(stored.podSpec) },
    credentials: credentialRows(stored.credentials),
    plugins: pluginRows(stored.plugins),
    pullSecrets: (stored.imagePullSecrets ?? []).map((s) => s.name),
    a2aLabels: Object.entries(sessions?.a2a?.labels ?? {}).map(([k, v]) => `${k}=${v}`),
    config: stored.config ? JSON.stringify(stored.config, null, 2) : '',
    invalidYaml: {},
  };
}

const labelMap = (entries: string[]) =>
  Object.fromEntries(
    entries
      .filter((entry) => entry.indexOf('=') > 0)
      .map((entry) => [entry.slice(0, entry.indexOf('=')).trim(), entry.slice(entry.indexOf('=') + 1).trim()]),
  );

/** One of ConfigMap or Secret, and only with a name. */
const eitherRef = <R extends { name?: string }>(ref?: { configMapRef?: R; secretRef?: R }) =>
  pruned({ configMapRef: namedRef(ref?.configMapRef), secretRef: namedRef(ref?.secretRef) });

export function agentSettingsToSpec(settings: AgentSettings, hosts: { jobs: boolean; sessions: boolean }): AnySpec {
  const { spec } = settings;
  const { hindsight, ...worker } = spec.worker ?? {};
  const preview = spec.sessions?.preview;
  return {
    ...spec,
    workspaceDir: text(spec.workspaceDir ?? ''),
    kubeadpImage: text(spec.kubeadpImage ?? ''),
    worker: hosts.jobs
      ? pruned({ ...worker, hindsight: { ...hindsight, apiKeySecretRef: namedRef(hindsight?.apiKeySecretRef) } })
      : undefined,
    sessions: hosts.sessions
      ? pruned<OrchestratorConfig>({
          ...spec.sessions,
          preview: preview?.portStart && preview?.portEnd ? preview : undefined,
          a2a: { ...spec.sessions?.a2a, labels: labelMap(settings.a2aLabels) },
          instructions: { ...spec.sessions?.instructions, global: namedRef(spec.sessions?.instructions?.global) },
        })
      : undefined,
    quota: pruned(spec.quota),
    compaction: pruned(spec.compaction),
    proxy: pruned(spec.proxy),
    updatePolicy: pruned(spec.updatePolicy),
    caBundle: eitherRef(spec.caBundle),
    configRef: eitherRef(spec.configRef),
    config: settings.config.trim() && !jsonObjectError(settings.config, '') ? JSON.parse(settings.config) : undefined,
    extraPorts: list(spec.extraPorts ?? []),
    imagePullSecrets: list(settings.pullSecrets.map((name) => ({ name }))),
    credentials: credentialSpecs(settings.credentials),
    plugins: pluginSpecs(settings.plugins),
  };
}

export function agentSettingsErrors({ spec, config, invalidYaml }: AgentSettings): Record<string, string> {
  const errors: Record<string, string> = {};
  const dir = spec.workspaceDir?.trim();
  if (dir && !dir.startsWith('/')) errors.workspaceDir = 'An absolute path is required.';
  if (!spec.quota?.maxJobStarts !== !spec.quota?.windowSeconds) {
    errors.quota = 'Job Start Limit and Time Window must be set together.';
  }
  const { portStart, portEnd } = spec.sessions?.preview ?? {};
  if (!portStart !== !portEnd) errors.preview = 'First and last port must be set together.';
  else if (portStart && portEnd && portStart > portEnd) errors.preview = 'The last port must not be lower than the first.';
  const configError = jsonObjectError(config, 'Configuration');
  if (configError) errors.config = configError;
  const pod = invalidYamlError(invalidYaml);
  if (pod) errors.podSpec = pod;
  return errors;
}

/** Control and label of the fields that can be wrong. */
export const AGENT_SETTINGS_FIELDS: Record<string, [string, string]> = {
  preview: ['sessions-preview-portStart', 'Preview Ports'],
  quota: ['quota-maxJobStarts', 'Job Start Limit'],
  config: ['agent-config-json', 'Configuration'],
  workspaceDir: ['workspaceDir', 'Workspace Directory'],
  podSpec: ['section-resources-pod', 'Pod'],
};

const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

/** Time limits and retries of jobs; `at` is the place of the worker settings in the spec. */
export function workerJobFields(f: SpecFields, at: string) {
  return {
    usual: (
      <>
        {f.effort({ path: `${at}.defaultEffort`, label: 'Effort', hint: 'Default for jobs without an effort.' })}
        {f.duration({ path: `${at}.maxRuntime`, label: 'Maximum Runtime', hint: 'Maximum runtime of a job. Default: unlimited.' })}
        {f.number({ path: `${at}.gcMaxAgeDays`, label: 'Job Retention', hint: 'Days until the worktree and logs are removed.', placeholder: 14, min: 0 })}
      </>
    ),
    rare: (
      <div className={grid}>
        {f.onOff({ path: `${at}.stallPolicy.enabled`, label: 'Automatic Retry of Stalled Jobs', hint: 'Retries jobs without progress up to the configured limit.', default: 'On' })}
        {f.number({ path: `${at}.stallPolicy.maxRetries`, label: 'Retries', hint: 'Maximum number of retries before the job fails.', placeholder: 2, min: 0 })}
        {f.duration({ path: `${at}.stallPolicy.threshold`, label: 'Stall Timeout', hint: 'Time without progress until a retry.', default: '20m' })}
        {f.duration({ path: `${at}.stallMinutes`, label: 'Stall Warning', hint: 'Displays a warning only. The job continues.', base: 'minutes', default: 20 })}
        {f.duration({ path: `${at}.stallPolicy.backoff`, label: 'Retry Backoff', hint: 'Doubles with each retry.', default: '1m' })}
        {f.duration({ path: `${at}.stallPolicy.backoffMax`, label: 'Maximum Backoff', hint: 'Upper limit of the retry backoff.', default: '10m' })}
        {f.duration({ path: `${at}.launchTimeoutSecs`, label: 'Launch Timeout', hint: 'Maximum time for the engine to start.', base: 'seconds', default: 20 })}
        {f.duration({ path: `${at}.shutdownGraceSecs`, label: 'Termination Grace Period', hint: 'Time to exit before the engine is killed.', base: 'seconds', default: 25 })}
      </div>
    ),
    count: f.count(at) - f.count(`${at}.hindsight`, `${at}.a2a`, `${at}.proxy`, `${at}.sandbox`),
  };
}

export function workerMemoryFields(f: SpecFields, at: string) {
  const m = `${at}.hindsight`;
  return {
    render: () => (
      <div className="space-y-4">
        <div className={grid}>
          {f.onOff({ path: `${m}.enabled`, label: 'Memory' })}
          {f.code({ path: `${m}.url`, label: 'Service URL', placeholder: 'http://hindsight-api.example.svc:8888' })}
          {f.onOff({ path: `${m}.autoRecall`, label: 'Automatic Recall' })}
          {f.onOff({ path: `${m}.autoRetain`, label: 'Automatic Retention' })}
          {f.onOff({ path: `${m}.turnSync`, label: 'Save After Each Turn', hint: 'Retains the memory of jobs that do not finish.', default: 'Off' })}
          {f.code({ path: `${m}.tag`, label: 'Tag', hint: 'Assigned to saved entries and used as recall filter.' })}
          {f.code({ path: `${m}.profile`, label: 'Profile', hint: 'Profile of the Hindsight CLI.' })}
        </div>
        {f.keyRef({ path: `${m}.apiKeySecretRef`, label: 'API Key', kind: 'secret', keyPlaceholder: 'api-key', optionalLabel: 'Optional Reference' })}
      </div>
    ),
    count: f.count(m),
  };
}

export function workerMessagingFields(f: SpecFields, at: string) {
  const a = `${at}.a2a`;
  return {
    usual: (
      <>
        {f.onOff({ path: `${a}.enabled`, label: 'Job Messaging', hint: 'Permissions are defined under Messaging.', default: 'On' })}
        {f.onOff({ path: `${a}.mcpEnabled`, label: 'Outgoing Job Messages', hint: 'Provides tools to list agents, send and reply.', default: 'On' })}
        {f.onOff({ path: `${a}.echo`, label: 'Show in Transcript', default: 'On' })}
      </>
    ),
    rare: (
      <>
        {f.onOff({ path: `${a}.liveStdin`, label: 'Live Input', hint: 'Delivers messages between turns without a restart.', default: 'On' })}
        {f.duration({ path: `${a}.liveIdleSecs`, label: 'Live Input Timeout', hint: 'Time after the last turn. 0: unlimited.', base: 'seconds', default: 120 })}
        {f.duration({ path: `${a}.ackSecs`, label: 'Escalation Delay', hint: 'Time until an unread message is escalated.', base: 'seconds', default: 45 })}
        {f.duration({ path: `${a}.forceSecs`, label: 'Forced Interruption', hint: 'Time until a turn is interrupted for a message. 0: never.', base: 'seconds', default: 0 })}
        {f.duration({ path: `${a}.interruptMinSecs`, label: 'Interruption Interval', hint: 'Minimum time between interruptions per job.', base: 'seconds', default: 20 })}
        {f.duration({ path: `${a}.inboxTtlSecs`, label: 'Unread Message Retention', base: 'seconds', default: 3600 })}
      </>
    ),
    count: f.count(a),
  };
}

export function compactionFields(f: SpecFields, at: string, agent?: { namespace: string; name: string }) {
  return {
    render: () => (
      <div className="space-y-4">
        <div className={grid}>
          {f.onOff({ path: `${at}.auto`, label: 'Automatic Compaction', hint: 'Summarizes the conversation before the context limit is reached.', default: 'On' })}
          {f.number({ path: `${at}.thresholdTokens`, label: 'Compaction Threshold', hint: 'Tokens, minimum 1000. Default: the context limit of the model.', min: 1000, placeholder: '150000' })}
          {f.number({ path: `${at}.keepTokens`, label: 'Retained Tokens', hint: 'Most recent tokens excluded from compaction.', min: 0 })}
          {f.onOff({ path: `${at}.beforeRetry`, label: 'Compact Before Retry', hint: 'Retries start after a successful compaction.', default: 'On' })}
          <FormField id="compaction-model" label="Model" hint="Generates the summary. Default: the model of the conversation.">
            <OptionalModelPicker
              id="compaction-model"
              namespace={agent?.namespace ?? ''}
              agent={agent?.name}
              value={String(f.get(`${at}.model`) ?? '')}
              onChange={(model) => f.set(`${at}.model`, model)}
            />
          </FormField>
        </div>
        {f.area({ path: `${at}.instructions`, label: 'Instructions', hint: 'Instructions for the summary.', placeholder: 'Retain decisions, open questions and changed files.' })}
      </div>
    ),
    count: f.count(at),
  };
}

export function proxyFields(f: SpecFields, at: string) {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
      {f.code({ path: `${at}.httpProxy`, label: 'HTTP Proxy', placeholder: 'http://proxy.example.org:8080' })}
      {f.code({ path: `${at}.httpsProxy`, label: 'HTTPS Proxy', placeholder: 'http://proxy.example.org:8080' })}
      {f.code({ path: `${at}.noProxy`, label: 'No Proxy', placeholder: 'localhost,.svc,10.0.0.0/8' })}
    </div>
  );
}

export function workerProxyFields(f: SpecFields, at: string) {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
      {f.secretOrValue({ path: `${at}.proxy.http`, label: 'Job HTTP Proxy', placeholder: 'http://proxy:3128' })}
      {f.secretOrValue({ path: `${at}.proxy.https`, label: 'Job HTTPS Proxy', placeholder: 'http://proxy:3128' })}
      {f.secretOrValue({ path: `${at}.proxy.noProxy`, label: 'Job No Proxy', placeholder: 'localhost,.svc' })}
    </div>
  );
}

const ENFORCEMENT: Record<string, { label: string; hint: string }> = {
  '': { label: 'Default', hint: 'Hold, when a limit is configured.' },
  Off: { label: 'Off', hint: 'Quota is not evaluated.' },
  Audit: { label: 'Audit', hint: 'Jobs start. Violations are recorded.' },
  Warn: { label: 'Hold', hint: 'Jobs are held until quota is available or overridden.' },
  Strict: { label: 'Reject', hint: 'Jobs are rejected.' },
};

function PortsEditor({ value, onChange }: { value: AnySpec['extraPorts']; onChange: (next: AnySpec['extraPorts']) => void }) {
  return (
    <ItemEditorTable<PortRow>
      items={(value ?? []).map((p) => ({ name: p.name, port: String(p.port), protocol: p.protocol || 'TCP' }))}
      onChange={(rows) => onChange(rows.map((r) => ({ name: r.name.trim(), port: Number(r.port), protocol: r.protocol })))}
      columns={[
        { key: 'name', header: 'Name', render: (r) => <span className="font-mono">{r.name}</span> },
        { key: 'port', header: 'Port', render: (r) => <span className="font-mono">{r.port}</span> },
        { key: 'protocol', header: 'Protocol', render: (r) => r.protocol },
      ]}
      createDraft={() => ({ name: '', port: '', protocol: 'TCP' })}
      validateDraft={(d) => [
        ...(d.name.trim() ? [] : ['Name is required.']),
        ...(Number(d.port) > 0 && Number(d.port) < 65536 ? [] : ['Port must be between 1 and 65535.']),
      ]}
      addLabel="Add Port"
      itemLabel="port"
      renderEditor={(draft, setDraft) => (
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <FormField id="extraport-name" label="Name" required>
            <input
              id="extraport-name"
              type="text"
              value={draft.name}
              onChange={(e) => setDraft({ ...draft, name: e.target.value })}
              placeholder="http"
              className={monoInputClass}
            />
          </FormField>
          <FormField id="extraport-port" label="Port" required>
            <input
              id="extraport-port"
              type="number"
              min={1}
              max={65535}
              value={draft.port}
              onChange={(e) => setDraft({ ...draft, port: e.target.value })}
              placeholder="3000"
              className={inputClass}
            />
          </FormField>
          <FormField id="extraport-protocol" label="Protocol">
            <Select
              id="extraport-protocol"
              value={draft.protocol}
              onChange={(protocol) => setDraft({ ...draft, protocol })}
              options={['TCP', 'UDP'].map((v) => ({ value: v, label: v }))}
            />
          </FormField>
        </div>
      )}
    />
  );
}

/** The engine configuration comes from a ConfigMap or Secret, or is written here. */
function EngineConfigFields({ f, config, onConfigChange, error }: { f: SpecFields; config: string; onConfigChange: (v: string) => void; error?: string }) {
  const [inline, setInline] = useState(config !== '' || countLeaves(f.get('configRef')) === 0);
  return (
    <div className="space-y-4">
      <div className={grid}>
        <FormField id="config-source" label="Source">
          <Select
            id="config-source"
            value={inline ? 'inline' : 'reference'}
            onChange={(v) => {
              setInline(v === 'inline');
              if (v === 'inline') f.set('configRef', undefined);
              else onConfigChange('');
            }}
            options={[
              { value: 'inline', label: 'Inline' },
              { value: 'reference', label: 'ConfigMap or Secret' },
            ]}
          />
        </FormField>
      </div>
      {inline ? (
        <FormField id="agent-config-json" label="Configuration" error={error} hint="JSON in the format of the engine. Must not contain secrets.">
          <textarea
            id="agent-config-json"
            rows={6}
            value={config}
            onChange={(e) => onConfigChange(e.target.value)}
            placeholder='{"theme": "system"}'
            className={error ? `${monoInputClass} ${invalidClass}` : monoInputClass}
          />
        </FormField>
      ) : (
        f.keyRef({ path: 'configRef', label: 'Source', kind: 'either', keyPlaceholder: 'opencode.json' })
      )}
    </div>
  );
}

interface AgentSettingSectionsOptions {
  settings: AgentSettings;
  onChange: Dispatch<SetStateAction<AgentSettings>>;
  /** The spec of the template of an agent. */
  template?: AgentTemplateSpecInput;
  namespace: string;
  schemaKind: 'Agent' | 'AgentTemplate';
  hosts: { jobs: boolean; sessions: boolean };
  engine: string;
  errors: Record<string, string>;
  /** The spec schema of the kind, for schema-derived field details. */
  schema?: OpenAPISchemaNode;
  /** Name of an existing agent, to offer its models. */
  agentName?: string;
  /** The volumes exist: size and class are fixed. */
  volumesExist?: boolean;
}

/** The optional sections of an agent and of an agent template. */
export function agentSettingSections({
  settings,
  onChange,
  template,
  namespace,
  schemaKind,
  hosts,
  engine,
  errors,
  schema,
  agentName,
  volumesExist = false,
}: AgentSettingSectionsOptions): Record<
  'jobs' | 'sessions' | 'quota' | 'compaction' | 'memory' | 'messaging' | 'credentials' | 'plugins' | 'engineConfig' | 'image' | 'storage' | 'resources' | 'network',
  FormSectionConfig
> & { fields: SpecFields } {
  const set = (part: Partial<AgentSettings>) => onChange((now) => ({ ...now, ...part }));
  const { spec } = settings;
  const f = specFields({ spec, onChange: (next) => set({ spec: next }), inherited: template, namespace, schema });
  const what = schemaKind === 'Agent' ? 'this agent' : 'agents of this template';
  const jobFields = workerJobFields(f, 'worker');
  const memory = workerMemoryFields(f, 'worker');
  const messaging = workerMessagingFields(f, 'worker');
  const compaction = compactionFields(f, 'compaction', agentName ? { namespace, name: agentName } : undefined);
  const enforcement = String(f.get('quota.provider.enforcement') ?? '');
  const podRest = spec.podSpec && { ...spec.podSpec, resources: undefined };
  const windowFields = (window: 'fiveHour' | 'weekly', label: string, minimum: number) => (
    <>
      {f.number({ path: `quota.provider.windows.${window}.minRemainingPercent`, label: `${label}: Minimum Remaining`, hint: 'Minimum remaining quota in percent.', placeholder: minimum, min: 0, max: 100 })}
      {f.number({ path: `quota.provider.windows.${window}.reservePercent`, label: `${label}: Reserve`, hint: 'Percentage reserved for other uses of the account.', placeholder: 0, min: 0, max: 100 })}
    </>
  );

  return {
    fields: f,
    jobs: {
      id: 'section-jobs',
      group: WORK_GROUP,
      hidden: !hosts.jobs,
      title: 'Jobs',
      description: `Parallel jobs, limits and retries on ${what}.`,
      setCount: jobFields.count + f.count('maxConcurrentJobs'),
      render: () => (
        <div className={grid}>
          {f.number({ path: 'maxConcurrentJobs', label: 'Maximum Concurrent Jobs', hint: 'Additional jobs are queued. Default: unlimited.', min: 1 })}
          {jobFields.usual}
        </div>
      ),
      advanced: {
        setCount: f.count('worker.stallPolicy', 'worker.stallMinutes', 'worker.launchTimeoutSecs', 'worker.shutdownGraceSecs'),
        render: () => jobFields.rare,
      },
    },
    sessions: {
      id: 'section-sessions',
      group: WORK_GROUP,
      hidden: !hosts.sessions,
      title: 'Sessions',
      description: `Sandbox, preview ports and health of the sessions on ${what}.`,
      hasError: !!errors.preview,
      setCount: f.count('sessions.preview', 'sessions.supervisor'),
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            {f.onOff({ path: 'sessions.supervisor.defaultSandbox', label: 'Run in Sandbox', hint: 'Default for sessions without this setting.', default: 'On' })}
            {(engine === 'claude-code' || f.count('sessions.supervisor.claudeSessionArgs') > 0) &&
              f.code({ path: 'sessions.supervisor.claudeSessionArgs', label: 'Command-Line Arguments', hint: 'Arguments for every Claude Code session.', placeholder: '--verbose' })}
            {f.number({ path: 'sessions.preview.portStart', label: 'First Preview Port', hint: 'Port range for web applications served by sessions.', placeholder: 18060, min: 1024, max: 65535, error: errors.preview })}
            {f.number({ path: 'sessions.preview.portEnd', label: 'Last Preview Port', placeholder: 18079, min: 1024, max: 65535 })}
          </div>
        </div>
      ),
      advanced: {
        setCount: f.count('sessions.supervisor.heartbeatIntervalSecs', 'sessions.supervisor.staleHeartbeatSecs', 'sessions.supervisor.shutdownGraceSecs'),
        render: () => (
          <div className={grid}>
            {f.duration({ path: 'sessions.supervisor.heartbeatIntervalSecs', label: 'Heartbeat Interval', base: 'seconds', default: 2 })}
            {f.duration({ path: 'sessions.supervisor.staleHeartbeatSecs', label: 'Heartbeat Timeout', hint: 'Time without a heartbeat until a session is unhealthy.', base: 'seconds', default: 15 })}
            {f.duration({ path: 'sessions.supervisor.shutdownGraceSecs', label: 'Termination Grace Period', hint: 'Time to exit before the sessions are killed.', base: 'seconds', default: 5 })}
          </div>
        ),
      },
    },
    quota: {
      id: 'section-quota',
      group: WORK_GROUP,
      title: 'Quota',
      description: 'Limits and enforcement for the engine account.',
      hasError: !!errors.quota,
      setCount: f.count('quota'),
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            {f.select({
              path: 'quota.provider.enforcement',
              label: 'Enforcement',
              hint: ENFORCEMENT[enforcement]?.hint,
              options: Object.entries(ENFORCEMENT).map(([value, { label }]) => ({ value, label })),
            })}
          </div>
          {enforcement !== 'Off' && (
            <>
              <div className={grid}>
                {windowFields('fiveHour', 'Five Hours', 10)}
                {windowFields('weekly', 'Week', 5)}
              </div>
              {f.check({ path: 'quota.provider.windows.weekly.pacing', label: 'Weekly Pacing', hint: 'Limits daily usage to one seventh of the weekly quota.' })}
            </>
          )}
        </div>
      ),
      advanced: {
        setCount: f.count('quota.maxJobStarts', 'quota.windowSeconds', 'quota.provider.accountKey', 'quota.provider.staleAfter', 'quota.provider.minRefreshInterval', 'quota.provider.budgets'),
        hasError: !!errors.quota,
        render: () => (
          <div className={grid}>
            {f.number({ path: 'quota.maxJobStarts', label: 'Job Start Limit', hint: 'Additional jobs are queued.', min: 1, placeholder: 10, error: errors.quota })}
            {f.duration({ path: 'quota.windowSeconds', label: 'Time Window', hint: '1 minute to 24 hours.', base: 'seconds' })}
            {f.code({ path: 'quota.provider.accountKey', label: 'Account', hint: 'Default: the signed-in account of the agent.' })}
            {f.duration({ path: 'quota.provider.staleAfter', label: 'Maximum Data Age', default: '6h' })}
            {f.duration({ path: 'quota.provider.minRefreshInterval', label: 'Minimum Refresh Interval', hint: 'Minimum time between two reads.', default: '60s' })}
            <div className="hidden sm:block" />
            {f.number({ path: 'quota.provider.budgets.fiveHour.tokens', label: 'Five-Hour Budget', hint: 'Tokens.', min: 0 })}
            {f.code({ path: 'quota.provider.budgets.fiveHour.costUSD', label: 'Five-Hour Cost', hint: 'US dollars.', placeholder: '10.00' })}
            {f.number({ path: 'quota.provider.budgets.weekly.tokens', label: 'Weekly Budget', hint: 'Tokens.', min: 0 })}
            {f.code({ path: 'quota.provider.budgets.weekly.costUSD', label: 'Weekly Cost', hint: 'US dollars.', placeholder: '50.00' })}
          </div>
        ),
      },
    },
    compaction: {
      id: 'section-compaction',
      group: WORK_GROUP,
      title: 'Compaction',
      description: 'Summarization of long conversations.',
      setCount: compaction.count,
      render: compaction.render,
    },
    memory: {
      id: 'section-memory',
      group: WORK_GROUP,
      hidden: !hosts.jobs,
      title: 'Memory',
      description: 'Defaults for projects without memory settings.',
      setCount: memory.count,
      render: memory.render,
    },
    messaging: {
      id: 'section-messaging',
      group: WORK_GROUP,
      title: 'Messaging',
      description: 'Exchange and delivery of messages between agents.',
      setCount: (hosts.jobs ? messaging.count : 0) + (hosts.sessions ? f.count('sessions.a2a.enabled', 'sessions.a2a.port') + countSet(settings.a2aLabels) : 0),
      render: () => (
        <div className={grid}>
          {hosts.jobs && messaging.usual}
          {hosts.sessions && f.onOff({ path: 'sessions.a2a.enabled', label: 'Session Messaging', default: 'On' })}
        </div>
      ),
      advanced: {
        setCount:
          (hosts.jobs ? f.count(...['liveStdin', 'liveIdleSecs', 'ackSecs', 'forceSecs', 'interruptMinSecs', 'inboxTtlSecs'].map((k) => `worker.a2a.${k}`)) : 0) +
          (hosts.sessions ? f.count('sessions.a2a.port') + countSet(settings.a2aLabels) : 0),
        render: () => (
          <div className={grid}>
            {hosts.jobs && messaging.rare}
            {hosts.sessions && f.number({ path: 'sessions.a2a.port', label: 'Port', placeholder: 8002, min: 1, max: 65535 })}
            {hosts.sessions && (
              <FormField id="sessions-a2a-labels" label="Service Labels" hint="Labels of the Service for discovery.">
                <ListEditor
                  id="sessions-a2a-labels"
                  values={settings.a2aLabels}
                  onChange={(a2aLabels) => set({ a2aLabels })}
                  placeholder="tier=primary"
                  addLabel="Add Label"
                  mono
                />
              </FormField>
            )}
          </div>
        ),
      },
    },
    credentials: {
      id: 'section-credentials',
      group: TOOLS_GROUP,
      title: 'Credentials',
      description: 'Secrets for engine authentication and tools.',
      setCount: settings.credentials.length,
      render: () => (
        <CredentialsEditor items={settings.credentials} onChange={(credentials) => set({ credentials })} namespace={namespace} />
      ),
    },
    plugins: {
      id: 'section-plugins',
      group: TOOLS_GROUP,
      hidden: engine !== 'opencode' && settings.plugins.length === 0,
      title: 'Plugins',
      description: 'OpenCode plugins from the npm registry.',
      setCount: settings.plugins.length,
      render: () => <PluginsEditor items={settings.plugins} onChange={(plugins) => set({ plugins })} />,
    },
    engineConfig: {
      id: 'section-engine-config',
      group: TOOLS_GROUP,
      title: 'Engine Configuration',
      description: 'Native configuration of the engine.',
      hasError: !!errors.config,
      setCount: countSet(settings.config, f.count('configRef') > 0),
      render: () => (
        <EngineConfigFields f={f} config={settings.config} onConfigChange={(config) => set({ config })} error={errors.config} />
      ),
    },
    image: {
      id: 'section-image',
      group: POD_GROUP,
      title: 'Image and Workspace',
      description: 'Image, workspace directory and update policy.',
      hasError: !!errors.workspaceDir,
      setCount: f.count('kubeadpImage', 'workspaceDir', 'updatePolicy') + settings.pullSecrets.length,
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            {f.code({ path: 'kubeadpImage', label: 'Image', hint: 'Default: the image of the installed release.', placeholder: 'ghcr.io/cjblackout/kubeadp-agent:2026.12' })}
            {f.code({ path: 'workspaceDir', label: 'Workspace Directory', placeholder: '/workspace', error: errors.workspaceDir })}
            {f.duration({ path: 'updatePolicy.maxWait', label: 'Update Delay', hint: 'Maximum time an update waits for running jobs. 0: immediate update.', default: '60m' })}
          </div>
          <FormField id="imagePullSecrets" label="Image Pull Secrets">
            <PullSecretsEditor
              id="imagePullSecrets"
              values={settings.pullSecrets}
              onChange={(pullSecrets) => set({ pullSecrets })}
              namespace={namespace}
            />
          </FormField>
        </div>
      ),
    },
    storage: {
      id: 'section-storage',
      group: POD_GROUP,
      title: 'Storage',
      description: 'Persistent volumes for conversations and the workspace.',
      setCount: countLeaves(spec.persistence),
      render: () => (
        <StorageSection
          namespace={namespace}
          value={spec.persistence ?? {}}
          inherited={template?.persistence}
          onChange={(persistence) => set({ spec: { ...spec, persistence } })}
          volumesExist={volumesExist}
        />
      ),
    },
    resources: {
      id: 'section-resources-pod',
      group: POD_GROUP,
      title: 'Pod and Resources',
      description: 'CPU, memory, environment variables, volumes, scheduling and security.',
      hasError: !!errors.podSpec,
      setCount: countLeaves(spec.podSpec?.resources) + countSet(...Object.values(podRest ?? {})),
      render: () => (
        <div className="space-y-4">
          {errors.podSpec && <p className={errorClass}>{errors.podSpec}</p>}
          <PodSpecEditor
            value={spec.podSpec}
            onChange={(podSpec) => onChange((now) => ({ ...now, spec: { ...now.spec, podSpec } }))}
            namespace={namespace}
            schemaKind={schemaKind}
            onInvalidYamlChange={(next) =>
              onChange((now) => ({
                ...now,
                invalidYaml: typeof next === 'function' ? next(now.invalidYaml) : next,
              }))
            }
          />
        </div>
      ),
    },
    network: {
      id: 'section-network-ports',
      group: POD_GROUP,
      title: 'Network',
      description: 'Proxy, certificates and additional ports.',
      setCount: f.count('proxy', 'worker.proxy', 'caBundle', 'port') + (spec.extraPorts?.length ?? 0),
      render: () => (
        <div className="space-y-4">
          {proxyFields(f, 'proxy')}
          {hosts.jobs && workerProxyFields(f, 'worker')}
          {f.keyRef({ path: 'caBundle', label: 'Certificate Authority', hint: 'Additional trusted certificates.', kind: 'either', keyPlaceholder: 'ca-bundle.crt' })}
          {schemaKind === 'Agent' && (
            <div className={grid}>{f.number({ path: 'port', label: 'Server Port', placeholder: 4096, min: 1, max: 65535 })}</div>
          )}
          <FormField id="extra-ports" label="Additional Ports" hint="Exposed on the pod and its Service.">
            <PortsEditor value={spec.extraPorts} onChange={(extraPorts) => set({ spec: { ...spec, extraPorts } })} />
          </FormField>
        </div>
      ),
    },
  };
}
