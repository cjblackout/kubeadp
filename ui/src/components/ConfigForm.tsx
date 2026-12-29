import PullSecretsEditor from './PullSecretsEditor';
import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { engineDisplayName, type ConfigResponse } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { list, specChanges, specPatch } from '../forms/spec';
import { countLeaves, namedRef, pruned, specFields } from '../forms/specFields';
import { errorClass, monoInputClass } from '../lib/formStyles';
import {
  compactionFields,
  proxyFields,
  workerJobFields,
  workerMemoryFields,
  workerMessagingFields,
  workerProxyFields,
} from './AgentSettings';
import { EngineLogo } from './EngineLabel';
import FormField from './FormField';
import FormShell, { countSet, openFields, type FormSectionConfig } from './FormShell';
import ItemEditorTable from './ItemEditorTable';
import SecretOrValueField from './SecretOrValueField';
import { PodSpecEditor, clonePodSpec, invalidYamlError, type AgentPodSpec, type InvalidYaml } from './pod';

export interface ConfigFormProps {
  initial: ConfigResponse;
  onSuccess?: () => void;
  onCancel: () => void;
}

type SecretRef = { name?: string; key?: string; optional?: boolean };

interface HeaderRow {
  name: string;
  value?: string;
  secretKeyRef?: SecretRef;
}

interface AttributeRow {
  key: string;
  value: string;
}

interface ConfigSpec {
  agentDefaults?: { podSpec?: AgentPodSpec; imagePullSecrets?: { name?: string }[]; [key: string]: unknown };
  observability?: {
    openTelemetry?: {
      headers?: Record<string, { value?: string; valueFrom?: { secretKeyRef?: SecretRef } }>;
      resourceAttributes?: Record<string, string>;
      [key: string]: unknown;
    };
  };
  workerDefaults?: { hindsight?: { apiKeySecretRef?: SecretRef; [key: string]: unknown }; [key: string]: unknown };
  [key: string]: unknown;
}

const AGENTS_GROUP = 'Defaults for Agents';
const JOBS_GROUP = 'Defaults for Jobs';
const CLUSTER_GROUP = 'Cluster';
const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

export default function ConfigForm({ initial, onSuccess, onCancel }: ConfigFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const stored = (initial?.rawSpec ?? {}) as ConfigSpec;
  const telemetry = stored.observability?.openTelemetry;

  const [spec, setSpec] = useState<ConfigSpec>(stored);
  const [podSpec, setPodSpec] = useState(() => clonePodSpec(stored.agentDefaults?.podSpec));
  const [pullSecrets, setPullSecrets] = useState(() =>
    (stored.agentDefaults?.imagePullSecrets ?? []).map((s) => s.name ?? ''),
  );
  const [headers, setHeaders] = useState<HeaderRow[]>(() =>
    Object.entries(telemetry?.headers ?? {}).map(([name, h]) => ({
      name,
      value: h.value,
      secretKeyRef: h.valueFrom?.secretKeyRef,
    })),
  );
  const [attributes, setAttributes] = useState<AttributeRow[]>(() =>
    Object.entries(telemetry?.resourceAttributes ?? {}).map(([key, value]) => ({ key, value })),
  );
  const [invalidYaml, setInvalidYaml] = useState<InvalidYaml>({});
  const [showValidation, setShowValidation] = useState(false);

  const buildSpec = (): ConfigSpec => {
    const { agentDefaults, observability, workerDefaults, ...rest } = spec;
    const { podSpec: _pod, imagePullSecrets: _pull, ...agent } = agentDefaults ?? {};
    const agentPart = {
      ...pruned(agent),
      ...(podSpec && { podSpec }),
      ...(pullSecrets.length > 0 && { imagePullSecrets: list(pullSecrets.map((name) => ({ name }))) }),
    };
    return {
      ...pruned(rest),
      observability: pruned({
        ...observability,
        openTelemetry: {
          ...observability?.openTelemetry,
          headers: Object.fromEntries(
            headers.map((h) => [h.name, h.secretKeyRef ? { valueFrom: { secretKeyRef: h.secretKeyRef } } : { value: h.value }]),
          ),
          resourceAttributes: Object.fromEntries(attributes.map((a) => [a.key, a.value])),
        },
      }),
      agentDefaults: Object.keys(agentPart).length > 0 ? agentPart : undefined,
      workerDefaults: pruned({
        ...workerDefaults,
        hindsight: {
          ...workerDefaults?.hindsight,
          apiKeySecretRef: namedRef(workerDefaults?.hindsight?.apiKeySecretRef),
        },
      }),
    };
  };
  const [original] = useState(buildSpec);
  const changes = specChanges(original, buildSpec());

  const mutation = useMutation({
    mutationFn: () => api.patchConfig({ generation: initial?.generation, spec: specPatch(original, buildSpec()) }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['config'] });
      addToast('Configuration updated', 'success');
      onSuccess?.();
    },
    onError: (err: Error) => addToast(`The configuration could not be saved: ${err.message}`, 'error'),
  });

  const f = specFields({ spec, onChange: setSpec });
  const otel = 'observability.openTelemetry';
  const errors: Record<string, string> = {};
  if (f.get(`${otel}.enabled`) && !String(f.get(`${otel}.endpoint`) ?? '').trim()) {
    errors.endpoint = 'Collector is required while telemetry is on.';
  }
  const dir = String(f.get('agentDefaults.workspaceDir') ?? '').trim();
  if (dir && !dir.startsWith('/')) errors.workspaceDir = 'An absolute path is required.';
  const podError = invalidYamlError(invalidYaml);
  if (podError) errors.podSpec = podError;
  const shown: Record<string, string> = showValidation ? errors : {};

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length === 0) mutation.mutate();
  };

  const jobFields = workerJobFields(f, 'workerDefaults');
  const memory = workerMemoryFields(f, 'workerDefaults');
  const messaging = workerMessagingFields(f, 'workerDefaults');
  const compaction = compactionFields(f, 'agentDefaults.compaction');

  const sections: FormSectionConfig[] = [
    {
      id: 'section-cleanup',
      title: 'Cleanup',
      description: 'Automatic deletion of finished jobs in all namespaces.',
      render: () => (
        <div className={grid}>
          {f.duration({ path: 'cleanup.ttlSecondsAfterFinished', label: 'Finished Job Retention', hint: 'Default: no deletion by age.', base: 'seconds' })}
          {f.number({ path: 'cleanup.maxRetainedJobs', label: 'Retained Finished Jobs', hint: 'Most recent jobs per namespace. Default: unlimited.', min: 0 })}
        </div>
      ),
    },
    {
      id: 'section-agent-defaults',
      group: AGENTS_GROUP,
      title: 'Engine and Workspace',
      description: 'Defaults for agents without these settings.',
      hasError: !!shown.workspaceDir,
      setCount: f.count('agentDefaults.engine', 'agentDefaults.workspaceDir', 'agentDefaults.caBundle') + pullSecrets.length,
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            {f.select({
              path: 'agentDefaults.engine',
              label: 'Engine',
              options: [
                { value: '', label: `Default (${engineDisplayName('opencode')})`, icon: <EngineLogo engine="opencode" /> },
                ...['opencode', 'claude-code', 'antigravity'].map((engine) => ({
                  value: engine,
                  label: engineDisplayName(engine),
                  icon: <EngineLogo engine={engine} />,
                })),
              ],
            })}
            {f.code({ path: 'agentDefaults.workspaceDir', label: 'Workspace Directory', placeholder: '/workspace', error: shown.workspaceDir })}
          </div>
          {f.keyRef({ path: 'agentDefaults.caBundle', label: 'Certificate Authority', kind: 'either', keyPlaceholder: 'ca-bundle.crt' })}
          <FormField id="config-pull-secrets" label="Image Pull Secrets">
            <PullSecretsEditor
              id="config-pull-secrets"
              values={pullSecrets}
              onChange={setPullSecrets}
            />
          </FormField>
        </div>
      ),
    },
    {
      id: 'section-compaction',
      group: AGENTS_GROUP,
      title: 'Compaction',
      description: 'Summarization of long conversations.',
      setCount: compaction.count,
      render: compaction.render,
    },
    {
      id: 'section-pod',
      group: AGENTS_GROUP,
      title: 'Pod and Resources',
      description: 'CPU, memory, environment variables, volumes, scheduling and security.',
      hasError: !!shown.podSpec,
      setCount: countLeaves(podSpec?.resources) + countSet(...Object.values({ ...podSpec, resources: undefined })),
      render: () => (
        <div className="space-y-4">
          {shown.podSpec && <p className={errorClass}>{shown.podSpec}</p>}
          <PodSpecEditor value={podSpec} onChange={setPodSpec} schemaKind="Agent" onInvalidYamlChange={setInvalidYaml} />
        </div>
      ),
    },
    {
      id: 'section-worker-defaults',
      group: JOBS_GROUP,
      title: 'Limits and Retries',
      description: 'Defaults for agents and jobs without these settings.',
      setCount: jobFields.count + f.count('jobDefaults.effort', 'jobDefaults.sandbox'),
      render: () => (
        <div className={grid}>
          {jobFields.usual}
          {f.effort({ path: 'jobDefaults.effort', label: 'Priority Effort', hint: 'Default for jobs without an effort. Takes precedence over the agent.' })}
          {f.onOff({ path: 'jobDefaults.sandbox', label: 'Run in Sandbox' })}
        </div>
      ),
      advanced: {
        setCount: f.count(
          ...['stallPolicy', 'stallMinutes', 'launchTimeoutSecs', 'shutdownGraceSecs'].map((k) => `workerDefaults.${k}`),
        ),
        render: () => jobFields.rare,
      },
    },
    {
      id: 'section-memory',
      group: JOBS_GROUP,
      title: 'Memory',
      description: 'Defaults for projects and agents without memory settings.',
      setCount: memory.count + f.count('jobDefaults.hindsight'),
      render: () => (
        <div className="space-y-4">
          {memory.render()}
          <div className={grid}>
            {f.onOff({ path: 'jobDefaults.hindsight.enabled', label: 'Job Memory', hint: 'Default for jobs without this setting.' })}
            {f.onOff({ path: 'jobDefaults.hindsight.turnSync', label: 'Save Jobs After Each Turn' })}
          </div>
          {f.text({ path: 'jobDefaults.hindsight.query', label: 'Recall Query', hint: 'Default: the prompt of the job.' })}
        </div>
      ),
    },
    {
      id: 'section-messaging',
      group: JOBS_GROUP,
      title: 'Messaging',
      description: 'Exchange and delivery of messages between agents.',
      setCount: messaging.count + f.count('a2a.audit.enabled'),
      render: () => (
        <div className={grid}>
          {messaging.usual}
          {f.onOff({ path: 'a2a.audit.enabled', label: 'Audit Log', hint: 'Records all messages in the cluster.', default: 'Off' })}
        </div>
      ),
      advanced: {
        setCount: f.count(
          ...['liveStdin', 'liveIdleSecs', 'ackSecs', 'forceSecs', 'interruptMinSecs', 'inboxTtlSecs'].map((k) => `workerDefaults.a2a.${k}`),
        ),
        render: () => <div className={grid}>{messaging.rare}</div>,
      },
    },
    {
      id: 'section-proxy',
      group: CLUSTER_GROUP,
      title: 'Proxy',
      description: 'Proxy settings of all kubeadp pods and jobs.',
      setCount: f.count('proxy', 'workerDefaults.proxy', 'jobDefaults.proxy'),
      render: () => (
        <div className="space-y-4">
          {proxyFields(f, 'proxy')}
          {workerProxyFields(f, 'workerDefaults')}
          {f.code({ path: 'jobDefaults.proxy', label: 'Job Proxy', hint: 'Default for jobs without an effort.', placeholder: 'http://proxy:3128' })}
        </div>
      ),
    },
    {
      id: 'section-observability',
      group: CLUSTER_GROUP,
      title: 'Telemetry',
      description: 'OpenTelemetry traces of OpenCode agents.',
      hasError: !!shown.endpoint,
      setCount: f.count(...['enabled', 'endpoint', 'enableLLMTraces', 'recordContent'].map((k) => `${otel}.${k}`)) + headers.length + attributes.length,
      render: () => (
        <div className="space-y-4">
          <div className={grid}>
            {f.onOff({ path: `${otel}.enabled`, label: 'Telemetry', default: 'Off' })}
            {f.code({ path: `${otel}.endpoint`, label: 'Collector', hint: 'OTLP/HTTP endpoint.', placeholder: 'http://otel-collector.observability:4318', error: shown.endpoint })}
            {f.onOff({ path: `${otel}.enableLLMTraces`, label: 'Model Calls', hint: 'Records one span per model call.', default: 'Off' })}
            {f.onOff({ path: `${otel}.recordContent`, label: 'Prompts and Responses', hint: 'Sends the complete text to the collector.', default: 'Off' })}
          </div>
          <FormField id="otel-headers" label="Request Headers" hint="Headers for authentication at the collector.">
            <ItemEditorTable<HeaderRow>
              items={headers}
              onChange={setHeaders}
              columns={[
                { key: 'name', header: 'Name', render: (h) => <span className="font-mono">{h.name}</span> },
                {
                  key: 'value',
                  header: 'Value',
                  render: (h) => (h.secretKeyRef ? `Secret ${h.secretKeyRef.name}${h.secretKeyRef.key ? `, key ${h.secretKeyRef.key}` : ''}` : h.value),
                },
              ]}
              createDraft={() => ({ name: '' })}
              validateDraft={(d, index, items) => [
                ...(d.name.trim() ? [] : ['Name is required.']),
                ...(items.some((h, i) => i !== index && h.name === d.name.trim()) ? ['The name is already in use.'] : []),
                ...(d.value?.trim() || d.secretKeyRef?.name?.trim() ? [] : ['Value is required.']),
              ]}
              addLabel="Add Header"
              itemLabel="header"
              renderEditor={(draft, setDraft) => (
                <div className={grid}>
                  <FormField id="otel-header-name" label="Name" required>
                    <input
                      id="otel-header-name"
                      type="text"
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                      placeholder="Authorization"
                      className={monoInputClass}
                    />
                  </FormField>
                  <SecretOrValueField
                    id="otel-header-value"
                    label="Value"
                    value={draft}
                    onChange={(v) => setDraft({ name: draft.name, ...v })}
                  />
                </div>
              )}
            />
          </FormField>
          <FormField id="otel-attributes" label="Resource Attributes" hint="Attributes of every span.">
            <ItemEditorTable<AttributeRow>
              items={attributes}
              onChange={setAttributes}
              columns={[
                { key: 'key', header: 'Name', render: (a) => <span className="font-mono">{a.key}</span> },
                { key: 'value', header: 'Value', render: (a) => <span className="font-mono">{a.value}</span> },
              ]}
              createDraft={() => ({ key: '', value: '' })}
              validateDraft={(d, index, items) => [
                ...(d.key.trim() ? [] : ['Name is required.']),
                ...(items.some((a, i) => i !== index && a.key === d.key.trim()) ? ['The name is already in use.'] : []),
                ...(d.value.trim() ? [] : ['Value is required.']),
              ]}
              addLabel="Add Attribute"
              itemLabel="attribute"
              renderEditor={(draft, setDraft) => (
                <div className={grid}>
                  <FormField id="otel-attribute-key" label="Name" required>
                    <input
                      id="otel-attribute-key"
                      type="text"
                      value={draft.key}
                      onChange={(e) => setDraft({ ...draft, key: e.target.value })}
                      placeholder="deployment.environment"
                      className={monoInputClass}
                    />
                  </FormField>
                  <FormField id="otel-attribute-value" label="Value" required>
                    <input
                      id="otel-attribute-value"
                      type="text"
                      value={draft.value}
                      onChange={(e) => setDraft({ ...draft, value: e.target.value })}
                      placeholder="production"
                      className={monoInputClass}
                    />
                  </FormField>
                </div>
              )}
            />
          </FormField>
        </div>
      ),
    },
    {
      id: 'section-system',
      group: CLUSTER_GROUP,
      title: 'System',
      description: 'Cluster domain and image of the init containers.',
      setCount: f.count('clusterDomain', 'systemImage'),
      render: () => (
        <div className={grid}>
          {f.code({ path: 'clusterDomain', label: 'Cluster Domain', hint: 'DNS suffix of all Services.', placeholder: 'cluster.local' })}
          <div className="hidden sm:block" />
          {f.code({ path: 'systemImage.image', label: 'Init Image', hint: 'Prepares repositories and plugins. Default: the operator image.' })}
          {f.select({
            path: 'systemImage.imagePullPolicy',
            label: 'Init Image Pull Policy',
            options: [
              { value: '', label: 'Default' },
              { value: 'Always', label: 'Always' },
              { value: 'IfNotPresent', label: 'If Not Present' },
              { value: 'Never', label: 'Never' },
            ],
          })}
        </div>
      ),
    },
  ];

  return (
    <FormShell
      kind="config"
      mode="edit"
      title="Settings"
      subtitle="Cluster-wide defaults. Agents, projects and jobs can override them."
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel="Save Changes"
      isSubmitting={mutation.isPending}
      isDirty={changes.length > 0}
      changes={changes}
      open={openFields(errors, {
        endpoint: ['observability-openTelemetry-endpoint', 'Collector'],
        workspaceDir: ['agentDefaults-workspaceDir', 'Workspace Directory'],
        podSpec: ['section-pod', 'Pod'],
      })}
      formError={mutation.error?.message ?? null}
    />
  );
}
