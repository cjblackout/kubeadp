import React, { useState } from 'react';
import {
  AgentSpecInput,
  OrchestratorConfig,
  ValueOrSecretRefInput,
  WorkerA2AInput,
  WorkerConfigInput,
  WorkerHindsightConfigInput,
  WorkerProxyConfigInput,
  WorkerRemoteControlInput,
  WorkerStallPolicyInput,
} from '../api/client';
import Select from './Select';
import Checkbox from './Checkbox';
import SecretOrValueField from './SecretOrValueField';

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

function textInput(
  id: string,
  label: string,
  help: string,
  value: string | undefined,
  onChange: (v: string) => void,
  placeholder?: string,
) {
  return (
    <div>
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <input
        id={id}
        type="text"
        value={value ?? ''}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        className={monoInputClass}
      />
      {help && <p className="mt-1 text-xs text-stone-500">{help}</p>}
    </div>
  );
}

function numberInput(
  id: string,
  label: string,
  help: string,
  value: number | undefined,
  onChange: (v: string) => void,
  min?: number,
) {
  return (
    <div>
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <input
        id={id}
        type="number"
        min={min}
        value={value != null ? String(value) : ''}
        onChange={(e) => onChange(e.target.value)}
        placeholder="Default"
        className={inputClass}
      />
      {help && <p className="mt-1 text-xs text-stone-500">{help}</p>}
    </div>
  );
}

function durationInput(
  id: string,
  label: string,
  help: string,
  value: string | undefined,
  onChange: (v: string) => void,
) {
  return textInput(id, label, help, value, onChange, 'e.g. 1m, 30s, 2h');
}

function triSelect(
  id: string,
  label: string,
  help: string,
  value: boolean | undefined,
  onChange: (v: boolean | undefined) => void,
) {
  return (
    <div>
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <Select
        id={id}
        value={value === undefined ? '' : value ? 'true' : 'false'}
        onChange={(v) =>
          onChange(v === '' ? undefined : v === 'true')
        }
        options={[
          { value: '', label: 'Default' },
          { value: 'true', label: 'On' },
          { value: 'false', label: 'Off' },
        ]}
      />
      {help && <p className="mt-1 text-xs text-stone-500">{help}</p>}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Conversion helpers: flat form values <-> stored spec shapes
// ---------------------------------------------------------------------------

export function advancedWorkerFromSpec(
  w: WorkerConfigInput | undefined,
): AdvancedWorkerValue {
  return {
    defaultEngine: w?.defaultEngine,
    jobsDirName: w?.jobsDirName,
    reposRoot: w?.reposRoot,
    launchTimeoutSecs: w?.launchTimeoutSecs,
    shutdownGraceSecs: w?.shutdownGraceSecs,
    stallPolicy: w?.stallPolicy,
    proxy: w?.proxy,
    hindsight: w?.hindsight,
    remoteControl: w?.remoteControl,
    a2a: w?.a2a,
  };
}

/** Merge the flat advanced worker fields back into a WorkerConfigInput. */
export function advancedWorkerToSpec(
  base: WorkerConfigInput | undefined,
  v: AdvancedWorkerValue,
): WorkerConfigInput {
  return {
    ...base,
    defaultEngine: v.defaultEngine,
    jobsDirName: textHelper(v.jobsDirName),
    reposRoot: textHelper(v.reposRoot),
    launchTimeoutSecs: v.launchTimeoutSecs,
    shutdownGraceSecs: v.shutdownGraceSecs,
    stallPolicy: filledObject(v.stallPolicy),
    proxy: filledObject(v.proxy),
    hindsight: filledObject(v.hindsight),
    remoteControl: filledObject(v.remoteControl),
    a2a: filledObject(v.a2a),
  };
}

function textHelper(s: string | undefined): string | undefined {
  const t = s?.trim();
  return t ? t : undefined;
}

function filledObject<T extends object>(obj: T | undefined): T | undefined {
  if (!obj) return undefined;
  return Object.values(obj).some(
    (v) =>
      v !== undefined &&
      v !== null &&
      v !== '' &&
      !(Array.isArray(v) && v.length === 0) &&
      !(typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length === 0),
  )
    ? obj
    : undefined;
}

export function advancedOrchestratorFromSpec(
  o: OrchestratorConfig | undefined,
): AdvancedOrchestratorValue {
  return {
    a2aEnabled: o?.a2a?.enabled,
    a2aPort: o?.a2a?.port,
    webTerminalEnabled: o?.webTerminal?.enabled,
    webTerminalPort: o?.webTerminal?.port,
    adoptionEnabled: o?.adoption?.enabled,
    adoptionMaxActiveJobs: o?.adoption?.maxActiveJobs,
    supervisorHeartbeatIntervalSecs: o?.supervisor?.heartbeatIntervalSecs,
    supervisorStaleHeartbeatSecs: o?.supervisor?.staleHeartbeatSecs,
    supervisorShutdownGraceSecs: o?.supervisor?.shutdownGraceSecs,
    supervisorDefaultSandbox: o?.supervisor?.defaultSandbox,
    supervisorClaudeSessionArgs: o?.supervisor?.claudeSessionArgs,
    supervisorLegacySessionPrefix: o?.supervisor?.legacySessionPrefix,
    supervisorClaudeConfigDir: o?.supervisor?.claudeConfigDir,
    instructionsGlobalName: o?.instructions?.global?.name,
    instructionsGlobalKey: o?.instructions?.global?.key,
    instructionsGlobalOptional: o?.instructions?.global?.optional,
    instructionsSessionsFrom: o?.instructions?.sessionsFrom?.name,
  };
}

export function advancedOrchestratorToSpec(
  base: OrchestratorConfig | undefined,
  v: AdvancedOrchestratorValue,
): OrchestratorConfig {
  const a2a = filledObject({
    ...base?.a2a,
    enabled: v.a2aEnabled,
    port: v.a2aPort,
  });
  const webTerminal = filledObject({
    ...base?.webTerminal,
    enabled: v.webTerminalEnabled,
    port: v.webTerminalPort,
  });
  const adoption = filledObject({
    ...base?.adoption,
    enabled: v.adoptionEnabled,
    maxActiveJobs: v.adoptionMaxActiveJobs,
  });
  const supervisor = filledObject({
    ...base?.supervisor,
    heartbeatIntervalSecs: v.supervisorHeartbeatIntervalSecs,
    staleHeartbeatSecs: v.supervisorStaleHeartbeatSecs,
    shutdownGraceSecs: v.supervisorShutdownGraceSecs,
    defaultSandbox: v.supervisorDefaultSandbox,
    claudeSessionArgs: textHelper(v.supervisorClaudeSessionArgs),
    legacySessionPrefix: textHelper(v.supervisorLegacySessionPrefix),
    claudeConfigDir: textHelper(v.supervisorClaudeConfigDir),
  });
  const global = filledObject({
    ...base?.instructions?.global,
    name: textHelper(v.instructionsGlobalName),
    key: textHelper(v.instructionsGlobalKey),
    optional: v.instructionsGlobalOptional,
  });
  const instructions = filledObject({
    ...base?.instructions,
    global,
    sessionsFrom: textHelper(v.instructionsSessionsFrom)
      ? { name: textHelper(v.instructionsSessionsFrom)! }
      : base?.instructions?.sessionsFrom
        ? { name: base.instructions.sessionsFrom.name }
        : undefined,
  });
  return {
    ...base,
    a2a,
    webTerminal,
    adoption,
    supervisor,
    instructions,
  };
}

export function quotaProviderFromSpec(provider: Record<string, unknown> | undefined): QuotaProviderValue {
  const p = (provider ?? {}) as Record<string, any>;
  return {
    enforcement: p.enforcement,
    accountKey: p.accountKey,
    onStale: p.onStale,
    staleAfter: p.staleAfter,
    minRefreshInterval: p.minRefreshInterval,
    budgetsFiveHourTokens: p.budgets?.fiveHour?.tokens,
    budgetsFiveHourCostUSD: p.budgets?.fiveHour?.costUSD,
    budgetsWeeklyTokens: p.budgets?.weekly?.tokens,
    budgetsWeeklyCostUSD: p.budgets?.weekly?.costUSD,
    windowsFiveHourMinRemainingPercent: p.windows?.fiveHour?.minRemainingPercent,
    windowsFiveHourReservePercent: p.windows?.fiveHour?.reservePercent,
    windowsWeeklyMinRemainingPercent: p.windows?.weekly?.minRemainingPercent,
    windowsWeeklyReservePercent: p.windows?.weekly?.reservePercent,
    windowsWeeklyPacing: p.windows?.weekly?.pacing,
  };
}

export function quotaProviderToSpec(v: QuotaProviderValue): Record<string, unknown> | undefined {
  const result: Record<string, any> = {};
  if (v.enforcement) result.enforcement = v.enforcement;
  if (textHelper(v.accountKey)) result.accountKey = textHelper(v.accountKey);
  if (v.onStale) result.onStale = v.onStale;
  if (textHelper(v.staleAfter)) result.staleAfter = textHelper(v.staleAfter);
  if (textHelper(v.minRefreshInterval)) result.minRefreshInterval = textHelper(v.minRefreshInterval);
  const budgets: Record<string, any> = {};
  const fiveHourBudget: Record<string, any> = {};
  if (v.budgetsFiveHourTokens != null) fiveHourBudget.tokens = v.budgetsFiveHourTokens;
  if (textHelper(v.budgetsFiveHourCostUSD)) fiveHourBudget.costUSD = textHelper(v.budgetsFiveHourCostUSD);
  if (Object.keys(fiveHourBudget).length) budgets.fiveHour = fiveHourBudget;
  const weeklyBudget: Record<string, any> = {};
  if (v.budgetsWeeklyTokens != null) weeklyBudget.tokens = v.budgetsWeeklyTokens;
  if (textHelper(v.budgetsWeeklyCostUSD)) weeklyBudget.costUSD = textHelper(v.budgetsWeeklyCostUSD);
  if (Object.keys(weeklyBudget).length) budgets.weekly = weeklyBudget;
  if (Object.keys(budgets).length) result.budgets = budgets;

  const windows: Record<string, any> = {};
  const fiveHour: Record<string, any> = {};
  if (v.windowsFiveHourMinRemainingPercent != null) fiveHour.minRemainingPercent = v.windowsFiveHourMinRemainingPercent;
  if (v.windowsFiveHourReservePercent != null) fiveHour.reservePercent = v.windowsFiveHourReservePercent;
  if (Object.keys(fiveHour).length) windows.fiveHour = fiveHour;
  const weekly: Record<string, any> = {};
  if (v.windowsWeeklyMinRemainingPercent != null) weekly.minRemainingPercent = v.windowsWeeklyMinRemainingPercent;
  if (v.windowsWeeklyReservePercent != null) weekly.reservePercent = v.windowsWeeklyReservePercent;
  if (v.windowsWeeklyPacing) weekly.pacing = true;
  if (Object.keys(weekly).length) windows.weekly = weekly;
  if (Object.keys(windows).length) result.windows = windows;

  return Object.keys(result).length ? result : undefined;
}

export function configRefFromSpec(configRef: AgentSpecInput['configRef']): {
  kind: 'configMapRef' | 'secretRef';
  name: string;
  key: string;
} {
  if (configRef?.configMapRef?.name) {
    return { kind: 'configMapRef', name: configRef.configMapRef.name, key: configRef.configMapRef.key ?? '' };
  }
  if (configRef?.secretRef?.name) {
    return { kind: 'secretRef', name: configRef.secretRef.name, key: configRef.secretRef.key ?? '' };
  }
  return { kind: 'configMapRef', name: '', key: '' };
}

export function shareFromSpec(share: AgentSpecInput['share']): {
  enabled: boolean;
  expiresAt: string;
  allowedIPs: string[];
} {
  return {
    enabled: Boolean(share?.enabled),
    expiresAt: share?.expiresAt ?? '',
    allowedIPs: share?.allowedIPs ?? [],
  };
}

// ---------------------------------------------------------------------------
// Worker advanced fields
// ---------------------------------------------------------------------------

export interface AdvancedWorkerValue {
  defaultEngine?: WorkerConfigInput['defaultEngine'];
  jobsDirName?: string;
  reposRoot?: string;
  launchTimeoutSecs?: number;
  shutdownGraceSecs?: number;
  stallPolicy?: WorkerStallPolicyInput;
  proxy?: WorkerProxyConfigInput;
  hindsight?: WorkerHindsightConfigInput;
  remoteControl?: WorkerRemoteControlInput;
  a2a?: WorkerA2AInput;
}

interface AdvancedWorkerProps {
  value: AdvancedWorkerValue;
  onChange: (next: AdvancedWorkerValue) => void;
}

export function AdvancedWorkerFields({ value, onChange }: AdvancedWorkerProps) {
  const set = (patch: Partial<AdvancedWorkerValue>) => onChange({ ...value, ...patch });
  const setStall = (patch: Partial<WorkerStallPolicyInput>) =>
    set({ stallPolicy: { ...value.stallPolicy, ...patch } });
  const setHindsight = (patch: Partial<WorkerHindsightConfigInput>) =>
    set({ hindsight: { ...value.hindsight, ...patch } });
  // The API only accepts a secret reference for the Hindsight API key, so the
  // mode (none / secret) is form state: selecting "secret" reveals the name
  // and key inputs even before a secret is stored.
  const [apiKeyMode, setApiKeyMode] = useState<'none' | 'secret'>(
    value.hindsight?.apiKeySecretRef?.name ? 'secret' : 'none',
  );
  const setApiKeyRef = (
    patch: Partial<NonNullable<WorkerHindsightConfigInput['apiKeySecretRef']>> | undefined,
  ) =>
    setHindsight({
      apiKeySecretRef: patch ? { ...value.hindsight?.apiKeySecretRef, ...patch } : undefined,
    });
  const setRemote = (patch: Partial<WorkerRemoteControlInput>) =>
    set({ remoteControl: { ...value.remoteControl, ...patch } });
  const setA2A = (patch: Partial<WorkerA2AInput>) =>
    set({ a2a: { ...value.a2a, ...patch } });

  const num = (v: string) => (v === '' ? undefined : Number(v));

  return (
    <div className="space-y-4">
      <div>
        <p className={labelClass}>Stalled Job Recovery</p>
        <div className="space-y-4 rounded-lg border border-stone-200  p-4">
          {triSelect('worker-stall-enabled', 'Stall Recovery', 'Retries jobs without progress.', value.stallPolicy?.enabled, (v) => setStall({ enabled: v }))}
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {durationInput('worker-stall-threshold', 'No-Progress Threshold', 'How long a job may stall before it is considered stuck.', value.stallPolicy?.threshold, (v) => setStall({ threshold: v }))}
            {numberInput('worker-stall-maxRetries', 'Max Retries', 'The job fails afterwards.', value.stallPolicy?.maxRetries, (v) => setStall({ maxRetries: num(v) }), 0)}
            {durationInput('worker-stall-backoff', 'Retry Wait', 'Delay before the first stalled-job retry.', value.stallPolicy?.backoff, (v) => setStall({ backoff: v }))}
            {durationInput('worker-stall-backoffMax', 'Max Retry Wait', 'Upper bound on the delay between retries.', value.stallPolicy?.backoffMax, (v) => setStall({ backoffMax: v }))}
          </div>
        </div>
      </div>

      <div>
        <p className={labelClass}>Proxy</p>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <SecretOrValueField
            id="worker-proxy-http"
            label="HTTP Proxy"
            value={value.proxy?.http}
            onChange={(http) => set({ proxy: { ...value.proxy, http } })}
            valuePlaceholder="http://proxy:3128"
          />
          <SecretOrValueField
            id="worker-proxy-https"
            label="HTTPS Proxy"
            value={value.proxy?.https}
            onChange={(https) => set({ proxy: { ...value.proxy, https } })}
            valuePlaceholder="https://proxy:3128"
          />
          <SecretOrValueField
            id="worker-proxy-noproxy"
            label="No Proxy"
            value={value.proxy?.noProxy}
            onChange={(noProxy) => set({ proxy: { ...value.proxy, noProxy } })}
            valuePlaceholder="localhost,127.0.0.1"
          />
        </div>
      </div>

      <div>
        <p className={labelClass}>Hindsight Memory</p>
        <div className="space-y-4 rounded-lg border border-stone-200  p-4">
          {triSelect('worker-hindsight-enabled', 'Hindsight', '', value.hindsight?.enabled, (v) => setHindsight({ enabled: v }))}
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {textInput('worker-hindsight-bank', 'Bank', 'Default: project name.', value.hindsight?.bank, (v) => setHindsight({ bank: v }), 'bank id')}
            {textInput('worker-hindsight-tag', 'Tag', '', value.hindsight?.tag, (v) => setHindsight({ tag: v }))}
            {textInput('worker-hindsight-url', 'Service URL', '', value.hindsight?.url, (v) => setHindsight({ url: v }), 'https://...')}
            {textInput('worker-hindsight-profile', 'Profile', 'Hindsight CLI profile.', value.hindsight?.profile, (v) => setHindsight({ profile: v }))}
            {triSelect('worker-hindsight-autoRecall', 'Auto Recall', 'Before each job.', value.hindsight?.autoRecall, (v) => setHindsight({ autoRecall: v }))}
            {triSelect('worker-hindsight-autoRetain', 'Auto Retain', 'After each job.', value.hindsight?.autoRetain, (v) => setHindsight({ autoRetain: v }))}
            {triSelect('worker-hindsight-turnSync', 'Per-Turn Sync', 'Recall and retain on every turn.', value.hindsight?.turnSync, (v) => setHindsight({ turnSync: v }))}
          </div>
          <div>
            <p className={labelClass}>API Key Secret</p>
            <Select
              id="worker-hindsight-apikey-source"
              aria-label="Hindsight API key sources"
              value={apiKeyMode}
              onChange={(v) => {
                setApiKeyMode(v as 'none' | 'secret');
                if (v === 'none') {
                  setApiKeyRef(undefined);
                }
              }}
              options={[
                { value: 'none', label: 'No secret' },
                { value: 'secret', label: 'Reference a secret' },
              ]}
            />
            {apiKeyMode === 'secret' ? (
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 mt-3">
                <div>
                  <label htmlFor="worker-hindsight-apikey-name" className={labelClass}>
                    Secret Name
                  </label>
                  <input
                    id="worker-hindsight-apikey-name"
                    type="text"
                    value={value.hindsight?.apiKeySecretRef?.name ?? ''}
                    onChange={(e) =>
                      e.target.value ? setApiKeyRef({ name: e.target.value }) : setApiKeyRef(undefined)
                    }
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label htmlFor="worker-hindsight-apikey-key" className={labelClass}>
                    Key
                  </label>
                  <input
                    id="worker-hindsight-apikey-key"
                    type="text"
                    value={value.hindsight?.apiKeySecretRef?.key ?? ''}
                    onChange={(e) => setApiKeyRef({ key: e.target.value })}
                    className={monoInputClass}
                  />
                </div>
                <div className="flex items-end pb-1">
                  <Checkbox
                    id="worker-hindsight-apikey-optional"
                    checked={Boolean(value.hindsight?.apiKeySecretRef?.optional)}
                    onChange={(checked) => setApiKeyRef({ optional: checked })}
                    label="Optional"
                  />
                </div>
              </div>
            ) : (
              <div className="mt-2">
                <input
                  type="text"
                  placeholder="No API key secret referenced"
                  disabled
                  className={`${inputClass} bg-stone-50  text-stone-400 cursor-not-allowed`}
                />
              </div>
            )}
          </div>
        </div>
      </div>

      <div>
        <p className={labelClass}>Remote Control</p>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          {triSelect('worker-remote-enabled', 'Remote Control', 'Antigravity engine only.', value.remoteControl?.enabled, (v) => setRemote({ enabled: v }))}
          {triSelect('worker-remote-autostart', 'Autostart', 'Start with the worker.', value.remoteControl?.autostart, (v) => setRemote({ autostart: v }))}
          {numberInput('worker-remote-checkSecs', 'Check Interval (s)', 'Minimum 10.', value.remoteControl?.checkSecs, (v) => setRemote({ checkSecs: num(v) }), 10)}
        </div>
      </div>

      <div>
        <p className={labelClass}>Agent-to-Agent (A2A)</p>
        <div className="space-y-4 rounded-lg border border-stone-200  p-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            {triSelect('worker-a2a-enabled', 'A2A', '', value.a2a?.enabled, (v) => setA2A({ enabled: v }))}
            {triSelect('worker-a2a-mcp', 'A2A Tools', 'MCP tools for sending and receiving, available in every job.', value.a2a?.mcpEnabled, (v) => setA2A({ mcpEnabled: v }))}
            {triSelect('worker-a2a-echo', 'Echo in Transcript', 'Show received messages in the job transcript.', value.a2a?.echo, (v) => setA2A({ echo: v }))}
            {triSelect('worker-a2a-liveStdin', 'Live Input', 'Deliver messages to a running job over its input stream.', value.a2a?.liveStdin, (v) => setA2A({ liveStdin: v }))}
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            {numberInput('worker-a2a-ackSecs', 'Acknowledge Timeout (s)', 'Next delivery step after this time.', value.a2a?.ackSecs, (v) => setA2A({ ackSecs: num(v) }), 0)}
            {numberInput('worker-a2a-forceSecs', 'Force Timeout (s)', '0: never stop the turn.', value.a2a?.forceSecs, (v) => setA2A({ forceSecs: num(v) }), 0)}
            {numberInput('worker-a2a-interruptMinSecs', 'Min Interrupt Interval (s)', 'Per job.', value.a2a?.interruptMinSecs, (v) => setA2A({ interruptMinSecs: num(v) }), 0)}
            {numberInput('worker-a2a-liveIdleSecs', 'Live Idle Timeout (s)', '0 or at least 10.', value.a2a?.liveIdleSecs, (v) => setA2A({ liveIdleSecs: num(v) }), 0)}
            {numberInput('worker-a2a-inboxTtlSecs', 'Message Retention (s)', 'Minimum 10.', value.a2a?.inboxTtlSecs, (v) => setA2A({ inboxTtlSecs: num(v) }), 10)}
          </div>
        </div>
      </div>

      <div>
        <p className={labelClass}>Paths and Timeouts</p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {textInput('worker-jobsDirName', 'Jobs Directory', 'Job worktrees, below the workspace directory.', value.jobsDirName, (v) => set({ jobsDirName: v }), '.kubeadp')}
          {textInput('worker-reposRoot', 'Repository Cache', 'Bare repositories, absolute path.', value.reposRoot, (v) => set({ reposRoot: v }), '/workspace/projects')}
          {numberInput('worker-launchTimeoutSecs', 'Launch Timeout (s)', '', value.launchTimeoutSecs, (v) => set({ launchTimeoutSecs: num(v) }), 1)}
          {numberInput('worker-shutdownGraceSecs', 'Shutdown Grace (s)', '', value.shutdownGraceSecs, (v) => set({ shutdownGraceSecs: num(v) }), 1)}
        </div>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Orchestrator advanced fields
// ---------------------------------------------------------------------------

export interface AdvancedOrchestratorValue {
  a2aEnabled?: boolean;
  a2aPort?: number;
  webTerminalEnabled?: boolean;
  webTerminalPort?: number;
  adoptionEnabled?: boolean;
  adoptionMaxActiveJobs?: number;
  supervisorHeartbeatIntervalSecs?: number;
  supervisorStaleHeartbeatSecs?: number;
  supervisorShutdownGraceSecs?: number;
  supervisorDefaultSandbox?: boolean;
  supervisorClaudeSessionArgs?: string;
  supervisorLegacySessionPrefix?: string;
  supervisorClaudeConfigDir?: string;
  instructionsGlobalName?: string;
  instructionsGlobalKey?: string;
  instructionsGlobalOptional?: boolean;
  instructionsSessionsFrom?: string;
}

interface AdvancedOrchestratorProps {
  value: AdvancedOrchestratorValue;
  onChange: (next: AdvancedOrchestratorValue) => void;
}

export function AdvancedOrchestratorFields({ value, onChange }: AdvancedOrchestratorProps) {
  const set = (patch: Partial<AdvancedOrchestratorValue>) => onChange({ ...value, ...patch });
  const num = (v: string) => (v === '' ? undefined : Number(v));

  return (
    <div className="space-y-4">
      <div>
        <p className={labelClass}>Agent-to-Agent (A2A)</p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {triSelect('orch-a2a-enabled', 'A2A', '', value.a2aEnabled, (v) => set({ a2aEnabled: v }))}
          {numberInput('orch-a2a-port', 'A2A Port', '', value.a2aPort, (v) => set({ a2aPort: num(v) }), 1)}
        </div>
      </div>

      <div>
        <p className={labelClass}>Web Terminal</p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {triSelect('orch-webterminal-enabled', 'Web Terminal', '', value.webTerminalEnabled, (v) => set({ webTerminalEnabled: v }))}
          {numberInput('orch-webterminal-port', 'Terminal Port', '', value.webTerminalPort, (v) => set({ webTerminalPort: num(v) }), 1)}
        </div>
      </div>

      <div>
        <p className={labelClass}>Session Adoption</p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {triSelect('orch-adoption-enabled', 'Adopt Jobs', 'Create a Job for worker jobs started by a session.', value.adoptionEnabled, (v) => set({ adoptionEnabled: v }))}
          {numberInput('orch-adoption-maxActiveJobs', 'Max Adopted Jobs', 'Active at the same time, per team. Default 200.', value.adoptionMaxActiveJobs, (v) => set({ adoptionMaxActiveJobs: num(v) }), 0)}
        </div>
      </div>

      <div>
        <p className={labelClass}>Supervisor</p>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          {numberInput('orch-supervisor-heartbeat', 'Heartbeat Interval (s)', '', value.supervisorHeartbeatIntervalSecs, (v) => set({ supervisorHeartbeatIntervalSecs: num(v) }), 1)}
          {numberInput('orch-supervisor-staleHeartbeat', 'Stale After (s)', 'Heartbeat age.', value.supervisorStaleHeartbeatSecs, (v) => set({ supervisorStaleHeartbeatSecs: num(v) }), 1)}
          {numberInput('orch-supervisor-shutdownGrace', 'Shutdown Grace (s)', '', value.supervisorShutdownGraceSecs, (v) => set({ supervisorShutdownGraceSecs: num(v) }), 1)}
          {triSelect('orch-supervisor-defaultSandbox', 'Sandbox Sessions', '', value.supervisorDefaultSandbox, (v) => set({ supervisorDefaultSandbox: v }))}
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 mt-4">
          {textInput('orch-supervisor-claudeSessionArgs', 'Session Arguments', 'Claude Code sessions only.', value.supervisorClaudeSessionArgs, (v) => set({ supervisorClaudeSessionArgs: v }), '--foo --bar')}
          {textInput('orch-supervisor-legacySessionPrefix', 'Legacy Session Prefix', '', value.supervisorLegacySessionPrefix, (v) => set({ supervisorLegacySessionPrefix: v }))}
          {textInput('orch-supervisor-claudeConfigDir', 'Claude Config Directory', 'Absolute path.', value.supervisorClaudeConfigDir, (v) => set({ supervisorClaudeConfigDir: v }), '/etc/claude')}
        </div>
      </div>

      <div>
        <p className={labelClass}>Instructions</p>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <div>
            <label htmlFor="orch-instructions-global-name" className={labelClass}>
              Global ConfigMap
            </label>
            <input
              id="orch-instructions-global-name"
              type="text"
              value={value.instructionsGlobalName ?? ''}
              onChange={(e) => set({ instructionsGlobalName: e.target.value })}
              className={monoInputClass}
            />
          </div>
          <div>
            <label htmlFor="orch-instructions-global-key" className={labelClass}>
              ConfigMap Key
            </label>
            <input
              id="orch-instructions-global-key"
              type="text"
              value={value.instructionsGlobalKey ?? ''}
              onChange={(e) => set({ instructionsGlobalKey: e.target.value })}
              className={monoInputClass}
            />
          </div>
          <div className="flex items-end pb-1">
            <Checkbox
              id="orch-instructions-global-optional"
              checked={Boolean(value.instructionsGlobalOptional)}
              onChange={(checked) => set({ instructionsGlobalOptional: checked })}
              label="Optional"
            />
          </div>
        </div>
        <div className="mt-4 max-w-sm">
          {textInput('orch-instructions-sessionsFrom', 'Session Instructions ConfigMap', 'One key per session.', value.instructionsSessionsFrom, (v) => set({ instructionsSessionsFrom: v }))}
        </div>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Quota provider editor
// ---------------------------------------------------------------------------

export interface QuotaProviderValue {
  enforcement?: 'Off' | 'Audit' | 'Warn' | 'Strict';
  accountKey?: string;
  onStale?: 'Allow' | 'Deny';
  staleAfter?: string;
  minRefreshInterval?: string;
  budgetsFiveHourTokens?: number;
  budgetsFiveHourCostUSD?: string;
  budgetsWeeklyTokens?: number;
  budgetsWeeklyCostUSD?: string;
  windowsFiveHourMinRemainingPercent?: number;
  windowsFiveHourReservePercent?: number;
  windowsWeeklyMinRemainingPercent?: number;
  windowsWeeklyReservePercent?: number;
  windowsWeeklyPacing?: boolean;
}

interface QuotaProviderProps {
  value: QuotaProviderValue;
  onChange: (next: QuotaProviderValue) => void;
}

export function QuotaProviderEditor({ value, onChange }: QuotaProviderProps) {
  const set = (patch: Partial<QuotaProviderValue>) => onChange({ ...value, ...patch });
  const num = (v: string) => (v === '' ? undefined : Number(v));

  return (
    <div className="space-y-4 rounded-lg border border-stone-200  p-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <div>
          <label htmlFor="quota-enforcement" className={labelClass}>
            Enforcement
          </label>
          <Select
            id="quota-enforcement"
            value={value.enforcement ?? ''}
            onChange={(v) => set({ enforcement: (v || undefined) as QuotaProviderValue['enforcement'] })}
            options={[
              { value: '', label: 'Default' },
              { value: 'Off', label: 'Off' },
              { value: 'Audit', label: 'Audit' },
              { value: 'Warn', label: 'Warn' },
              { value: 'Strict', label: 'Strict' },
            ]}
          />
          
        </div>
        <div>
          <label htmlFor="quota-onStale" className={labelClass}>
            When Stale
          </label>
          <Select
            id="quota-onStale"
            value={value.onStale ?? ''}
            onChange={(v) => set({ onStale: (v || undefined) as QuotaProviderValue['onStale'] })}
            options={[
              { value: '', label: 'Default' },
              { value: 'Allow', label: 'Allow' },
              { value: 'Deny', label: 'Deny' },
            ]}
          />
          
        </div>
        {textInput('quota-accountKey', 'Account Key', 'Default: account of the worker.', value.accountKey, (v) => set({ accountKey: v }))}
        {durationInput('quota-staleAfter', 'Stale After', 'How long before quota data is considered stale.', value.staleAfter, (v) => set({ staleAfter: v }))}
        {durationInput('quota-minRefreshInterval', 'Min Refresh Interval', 'Minimum time between quota refreshes.', value.minRefreshInterval, (v) => set({ minRefreshInterval: v }))}
      </div>

      <div>
        <p className={labelClass}>Budgets</p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          {numberInput('quota-budget-fivehour-tokens', 'Five-Hour Tokens', '', value.budgetsFiveHourTokens, (v) => set({ budgetsFiveHourTokens: num(v) }), 0)}
          {textInput('quota-budget-fivehour-cost', 'Five-Hour Cost (USD)', '', value.budgetsFiveHourCostUSD, (v) => set({ budgetsFiveHourCostUSD: v }), '10.00')}
          {numberInput('quota-budget-weekly-tokens', 'Weekly Tokens', '', value.budgetsWeeklyTokens, (v) => set({ budgetsWeeklyTokens: num(v) }), 0)}
          {textInput('quota-budget-weekly-cost', 'Weekly Cost (USD)', '', value.budgetsWeeklyCostUSD, (v) => set({ budgetsWeeklyCostUSD: v }), '50.00')}
        </div>
      </div>

      <div>
        <p className={labelClass}>Windows</p>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div className="rounded-lg border border-stone-200  p-4 space-y-4">
            <p className={labelClass}>Five-Hour Window</p>
            {numberInput('quota-window-fivehour-min', 'Min Remaining (%)', '', value.windowsFiveHourMinRemainingPercent, (v) => set({ windowsFiveHourMinRemainingPercent: num(v) }), 0)}
            {numberInput('quota-window-fivehour-reserve', 'Reserve (%)', 'Subtracted from the usable quota.', value.windowsFiveHourReservePercent, (v) => set({ windowsFiveHourReservePercent: num(v) }), 0)}
          </div>
          <div className="rounded-lg border border-stone-200  p-4 space-y-4">
            <p className={labelClass}>Weekly Window</p>
            {numberInput('quota-window-weekly-min', 'Min Remaining (%)', '', value.windowsWeeklyMinRemainingPercent, (v) => set({ windowsWeeklyMinRemainingPercent: num(v) }), 0)}
            {numberInput('quota-window-weekly-reserve', 'Reserve (%)', 'Subtracted from the usable quota.', value.windowsWeeklyReservePercent, (v) => set({ windowsWeeklyReservePercent: num(v) }), 0)}
            <Checkbox
              id="quota-window-weekly-pacing"
              checked={Boolean(value.windowsWeeklyPacing)}
              onChange={(checked) => set({ windowsWeeklyPacing: checked })}
              label="Spread usage across the week"
            />
          </div>
        </div>
      </div>
    </div>
  );
}
