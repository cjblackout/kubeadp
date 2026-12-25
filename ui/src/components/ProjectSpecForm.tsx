import React, { useCallback, useEffect, useState } from 'react';
import {
  ProjectContextSpec,
  ProjectCredentialSpec,
  ProjectExternalSecretSpec,
  ProjectHindsightSpec,
  ProjectPluginSpec,
  ProjectSpec,
} from '../api/client';
import CollapsibleSection, { SectionBadge } from './CollapsibleSection';
import Select from './Select';
import { AdvancedPart, countSet } from './FormShell';
import Checkbox from './Checkbox';
import ItemEditorTable from './ItemEditorTable';
import MCPServersEditor from './MCPServersEditor';
import InstructionsEditor from './InstructionsEditor';
import SandboxGrantsEditor from './SandboxGrantsEditor';

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const DURATION_RE = /^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$/;
const HTTP_URL_RE = /^https?:\/\/.+$/;
const SKILL_NAME_RE = /^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$/;

export const labelClass =
  'block text-xs font-display font-medium text-stone-500 mb-1.5';
export const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-800 placeholder:text-stone-400';
export const subCardClass =
  'rounded-xl border border-stone-200 bg-stone-50 p-4 space-y-4';

export type UnifiedCredentialKind = 'env' | 'mount' | 'external';

export interface UnifiedCredentialEntry {
  kind: UnifiedCredentialKind;
  credential?: ProjectCredentialSpec;
  externalSecret?: ProjectExternalSecretSpec;
}

/**
 * Merges legacy spec.repos and spec.skills into a single unified contexts array
 * so the UI presents one Contexts table and migrates on save.
 */
export function getUnifiedContexts(spec: ProjectSpec): ProjectContextSpec[] {
  const fromRepos: ProjectContextSpec[] = (spec.repos || []).map((r) => ({
    name: r.name,
    description: r.description,
    type: 'Git',
    mountPath: r.name,
    git: { ...r.git },
    baseBranch: r.baseBranch,
  }));
  const fromContexts: ProjectContextSpec[] = spec.contexts || [];
  const fromSkills: ProjectContextSpec[] = (spec.skills || []).map((s) => ({
    name: s.name,
    type: 'Skill',
    skill: s.git ? { ...s.git } : { repository: '' },
  }));
  return [...fromRepos, ...fromContexts, ...fromSkills];
}

export function getUnifiedCredentials(spec: ProjectSpec): UnifiedCredentialEntry[] {
  const creds: UnifiedCredentialEntry[] = (spec.credentials || []).map((c) => ({
    kind: c.env ? 'env' : 'mount',
    credential: c,
  }));
  const externals: UnifiedCredentialEntry[] = (spec.externalSecrets || []).map((es) => ({
    kind: 'external',
    externalSecret: es,
  }));
  return [...creds, ...externals];
}

export function validateContextDraft(
  ctx: ProjectContextSpec,
  editingIndex: number | null,
  existing: ProjectContextSpec[],
): string[] {
  const errors: string[] = [];
  const trimmedName = ctx.name?.trim() || '';
  if (trimmedName) {
    const dup = existing.some(
      (other, idx) => idx !== editingIndex && (other.name?.trim() || '') === trimmedName,
    );
    if (dup) {
      errors.push(`A context named "${trimmedName}" already exists`);
    }
  }
  if (ctx.mountPath?.includes('..')) {
    errors.push('Mount path must not contain ".."');
  }
  if (ctx.type === 'Text' && !ctx.text?.trim()) {
    errors.push('Text content is required for Text context');
  }
  if (ctx.type === 'ConfigMap' && !ctx.configMap?.name?.trim()) {
    errors.push('ConfigMap name is required');
  }
  if (ctx.type === 'Git') {
    if (!ctx.git?.repository?.trim()) {
      errors.push('Git repository URL is required');
    }
    if (!ctx.mountPath?.trim()) {
      errors.push('Mount path is required for Git context');
    }
    if (ctx.git?.depth !== undefined && ctx.git.depth < 0) {
      errors.push('Depth must be 0 or greater');
    }
    if (ctx.git?.sync?.interval && !DURATION_RE.test(ctx.git.sync.interval)) {
      errors.push('Sync interval must be a valid duration (e.g. 5m, 30s)');
    }
  }
  if (ctx.type === 'URL') {
    if (!ctx.url?.source?.trim() || !HTTP_URL_RE.test(ctx.url.source.trim())) {
      errors.push('URL source must start with http:// or https://');
    }
    if (ctx.url?.timeout !== undefined && ctx.url.timeout < 1) {
      errors.push('URL timeout must be at least 1 second');
    }
  }
  if (ctx.type === 'Skill') {
    if (trimmedName && (trimmedName.length > 63 || !DNS_LABEL_RE.test(trimmedName))) {
      errors.push('Skill name must be a valid DNS label (max 63 chars)');
    }
    if (!ctx.skill?.repository?.trim()) {
      errors.push('Git repository URL is required for Skill context');
    }
    (ctx.skill?.names || []).forEach((n) => {
      if (!n || n.length > 253 || !SKILL_NAME_RE.test(n)) {
        errors.push(`Invalid skill directory name "${n}"`);
      }
    });
  }
  return errors;
}

export function validateCredentialDraft(
  entry: UnifiedCredentialEntry,
  editingIndex: number | null,
  existing: UnifiedCredentialEntry[],
): string[] {
  const errors: string[] = [];
  const name =
    entry.kind === 'external'
      ? entry.externalSecret?.name?.trim() || ''
      : entry.credential?.name?.trim() || '';

  if (!name) {
    errors.push('Name is required');
  } else {
    const dup = existing.some((other, idx) => {
      if (idx === editingIndex) return false;
      const otherName =
        other.kind === 'external'
          ? other.externalSecret?.name?.trim() || ''
          : other.credential?.name?.trim() || '';
      return otherName === name;
    });
    if (dup) {
      errors.push(`A credential named "${name}" already exists`);
    }
  }

  if (entry.kind === 'external') {
    const es = entry.externalSecret;
    if (name && (name.length > 40 || !DNS_LABEL_RE.test(name))) {
      errors.push('External Secret name must be a valid DNS label (max 40 chars)');
    }
    if (!es?.storeRef?.name?.trim()) {
      errors.push('Store name is required');
    }
    if (es?.refreshInterval && !DURATION_RE.test(es.refreshInterval)) {
      errors.push('Refresh interval must be a valid duration (e.g. 1h)');
    }
    const hasData = (es?.data || []).length > 0;
    const hasDataFrom = (es?.dataFrom || []).length > 0;
    if (!hasData && !hasDataFrom) {
      errors.push('At least one data mapping or dataFrom entry is required');
    }
    (es?.data || []).forEach((d, di) => {
      if (!d.secretKey.trim() || !d.key.trim()) {
        errors.push(`Mapping #${di + 1}: secret key and remote key path are required`);
      }
    });
    (es?.dataFrom || []).forEach((df, dfi) => {
      if (!df.key.trim()) {
        errors.push(`dataFrom #${dfi + 1}: store key is required`);
      }
    });
  } else {
    const cred = entry.credential;
    if (!cred?.secretRef?.name?.trim()) {
      errors.push('Secret name is required');
    }
    if (entry.kind === 'env') {
      if (!cred?.secretRef?.key?.trim()) {
        errors.push('Secret key is required for Environment Secret');
      }
      if (!cred?.env?.trim()) {
        errors.push('Environment variable name is required');
      }
    } else if (cred?.mountPath?.includes('..')) {
      errors.push('Mount path must not contain ".."');
    }
  }

  return errors;
}

export function validateProjectSpec(spec: ProjectSpec): string[] {
  const errors: string[] = [];
  const contexts = getUnifiedContexts(spec);

  contexts.forEach((ctx, i) => {
    const prefix = `Context #${i + 1}`;
    if (ctx.type === 'Text' && !ctx.text?.trim()) {
      errors.push(`${prefix}: text content is required for Text context`);
    }
    if (ctx.type === 'ConfigMap' && !ctx.configMap?.name?.trim()) {
      errors.push(`${prefix}: ConfigMap name is required`);
    }
    if (ctx.type === 'Git') {
      if (!ctx.git?.repository?.trim()) {
        errors.push(`${prefix}: git repository URL is required`);
      }
      if (!ctx.mountPath?.trim()) {
        errors.push(`${prefix}: mount path is required for Git context`);
      }
      if (ctx.git?.depth !== undefined && ctx.git.depth < 0) {
        errors.push(`${prefix}: depth must be 0 or greater`);
      }
      if (ctx.git?.sync?.interval && !DURATION_RE.test(ctx.git.sync.interval)) {
        errors.push(`${prefix}: sync interval must be a valid duration (e.g. 5m, 30s)`);
      }
    }
    if (ctx.type === 'URL') {
      if (!ctx.url?.source?.trim() || !HTTP_URL_RE.test(ctx.url.source.trim())) {
        errors.push(`${prefix}: URL source must start with http:// or https://`);
      }
      if (ctx.url?.timeout !== undefined && ctx.url.timeout < 1) {
        errors.push(`${prefix}: URL timeout must be at least 1 second`);
      }
    }
    if (ctx.type === 'Skill') {
      if (ctx.name?.trim() && (ctx.name.trim().length > 63 || !DNS_LABEL_RE.test(ctx.name.trim()))) {
        errors.push(`${prefix}: skill name must be a valid DNS label (max 63 chars)`);
      }
      if (!ctx.skill?.repository?.trim()) {
        errors.push(`${prefix}: git repository URL is required for Skill context`);
      }
      (ctx.skill?.names || []).forEach((n) => {
        if (!n || n.length > 253 || !SKILL_NAME_RE.test(n)) {
          errors.push(`${prefix}: invalid skill directory name "${n}"`);
        }
      });
    }
  });

  (spec.plugins || []).forEach((plugin, i) => {
    const prefix = `Plugin #${i + 1}`;
    if (!plugin.name.trim()) {
      errors.push(`${prefix}: package name is required`);
    }
  });

  (spec.credentials || []).forEach((cred, i) => {
    const prefix = `Credential #${i + 1}`;
    if (!cred.name.trim()) {
      errors.push(`${prefix}: name is required`);
    }
    if (!cred.secretRef?.name?.trim()) {
      errors.push(`${prefix}: secret name is required`);
    }
    if (cred.env?.trim() && !cred.secretRef?.key?.trim()) {
      errors.push(`${prefix}: env can only be set when secret key is specified`);
    }
  });

  (spec.externalSecrets || []).forEach((es, i) => {
    const prefix = `External Secret #${i + 1}`;
    if (!es.name.trim()) {
      errors.push(`${prefix}: name is required`);
    } else if (es.name.length > 40 || !DNS_LABEL_RE.test(es.name)) {
      errors.push(`${prefix}: name must be a valid DNS label (max 40 chars)`);
    }
    if (!es.storeRef?.name?.trim()) {
      errors.push(`${prefix}: store name is required`);
    }
    if (es.refreshInterval && !DURATION_RE.test(es.refreshInterval)) {
      errors.push(`${prefix}: refresh interval must be a valid duration (e.g. 1h)`);
    }
    const hasData = (es.data || []).length > 0;
    const hasDataFrom = (es.dataFrom || []).length > 0;
    if (!hasData && !hasDataFrom) {
      errors.push(`${prefix}: at least one data mapping or dataFrom entry is required`);
    }
    (es.data || []).forEach((d, di) => {
      if (!d.secretKey.trim() || !d.key.trim()) {
        errors.push(`${prefix} data #${di + 1}: secretKey and store key are required`);
      }
    });
    (es.dataFrom || []).forEach((df, dfi) => {
      if (!df.key.trim()) {
        errors.push(`${prefix} dataFrom #${dfi + 1}: store key is required`);
      }
    });
  });

  if (spec.hindsight?.bank && spec.hindsight.bank.length > 64) {
    errors.push('Hindsight bank must be at most 64 characters');
  }
  if (spec.hindsight?.tag && spec.hindsight.tag.length > 64) {
    errors.push('Hindsight tag must be at most 64 characters');
  }

  return errors;
}

export function cleanProjectSpec(spec: ProjectSpec): ProjectSpec {
  const out: ProjectSpec = {};
  if (spec.displayName?.trim()) out.displayName = spec.displayName.trim();
  if (spec.description?.trim()) out.description = spec.description.trim();

  const unifiedContexts = getUnifiedContexts(spec);
  if (unifiedContexts.length > 0) {
    out.contexts = unifiedContexts.map((c) => {
      const item: ProjectContextSpec = {
        type: c.type,
        ...(c.name?.trim() ? { name: c.name.trim() } : {}),
        ...(c.description?.trim() ? { description: c.description.trim() } : {}),
        ...(c.mountPath?.trim() ? { mountPath: c.mountPath.trim() } : {}),
        ...(c.fileMode !== undefined ? { fileMode: c.fileMode } : {}),
      };
      if (c.type === 'Text') item.text = c.text || '';
      if (c.type === 'ConfigMap') {
        item.configMap = {
          name: c.configMap?.name?.trim() || '',
          ...(c.configMap?.key?.trim() ? { key: c.configMap.key.trim() } : {}),
          ...(c.configMap?.optional !== undefined ? { optional: c.configMap.optional } : {}),
        };
      }
      if (c.type === 'Git' && c.git) {
        item.git = {
          repository: c.git.repository.trim(),
          ...(c.git.ref?.trim() ? { ref: c.git.ref.trim() } : {}),
          ...(c.git.path?.trim() ? { path: c.git.path.trim() } : {}),
          ...(c.git.depth !== undefined ? { depth: c.git.depth } : {}),
          ...(c.git.recurseSubmodules ? { recurseSubmodules: true } : {}),
          ...(c.git.secretRef?.name?.trim() ? { secretRef: { name: c.git.secretRef.name.trim() } } : {}),
          ...(c.git.sync && (c.git.sync.enabled || c.git.sync.interval?.trim() || c.git.sync.policy)
            ? {
                sync: {
                  enabled: Boolean(c.git.sync.enabled),
                  ...(c.git.sync.interval?.trim() ? { interval: c.git.sync.interval.trim() } : {}),
                  ...(c.git.sync.policy ? { policy: c.git.sync.policy } : {}),
                },
              }
            : {}),
        };
      }
      if (c.type === 'Runtime') {
        item.runtime = {};
      }
      if (c.type === 'URL' && c.url) {
        item.url = {
          source: c.url.source.trim(),
          ...(c.url.headers && Object.keys(c.url.headers).length > 0 ? { headers: c.url.headers } : {}),
          ...(c.url.secretRef?.name?.trim() ? { secretRef: { name: c.url.secretRef.name.trim() } } : {}),
          ...(c.url.insecureSkipTLSVerify ? { insecureSkipTLSVerify: true } : {}),
          ...(c.url.timeout !== undefined ? { timeout: c.url.timeout } : {}),
        };
      }
      if (c.type === 'Skill' && c.skill) {
        const names = (c.skill.names || []).map((n) => n.trim()).filter(Boolean);
        item.skill = {
          repository: c.skill.repository.trim(),
          ...(c.skill.ref?.trim() ? { ref: c.skill.ref.trim() } : {}),
          ...(c.skill.path?.trim() ? { path: c.skill.path.trim() } : {}),
          ...(names.length > 0 ? { names } : {}),
          ...(c.skill.depth !== undefined ? { depth: c.skill.depth } : {}),
          ...(c.skill.recurseSubmodules ? { recurseSubmodules: true } : {}),
          ...(c.skill.secretRef?.name?.trim() ? { secretRef: { name: c.skill.secretRef.name.trim() } } : {}),
        };
      }
      return item;
    });
  }

  if (spec.plugins && spec.plugins.length > 0) {
    out.plugins = spec.plugins.map((p) => ({
      name: p.name.trim(),
      ...(p.target ? { target: p.target } : {}),
      ...(p.options && Object.keys(p.options).length > 0 ? { options: p.options } : {}),
    }));
  }

  if (spec.credentials && spec.credentials.length > 0) {
    out.credentials = spec.credentials.map((c) => ({
      name: c.name.trim(),
      secretRef: {
        name: c.secretRef.name.trim(),
        ...(c.secretRef.key?.trim() ? { key: c.secretRef.key.trim() } : {}),
      },
      ...(c.env?.trim() ? { env: c.env.trim() } : {}),
      ...(c.mountPath?.trim() ? { mountPath: c.mountPath.trim() } : {}),
      ...(c.fileMode !== undefined ? { fileMode: c.fileMode } : {}),
    }));
  }

  if (spec.externalSecrets && spec.externalSecrets.length > 0) {
    out.externalSecrets = spec.externalSecrets.map((es) => ({
      name: es.name.trim(),
      storeRef: {
        name: es.storeRef.name.trim(),
        ...(es.storeRef.kind ? { kind: es.storeRef.kind } : {}),
      },
      ...(es.refreshInterval?.trim() ? { refreshInterval: es.refreshInterval.trim() } : {}),
      ...(es.data && es.data.length > 0
        ? {
            data: es.data.map((d) => ({
              secretKey: d.secretKey.trim(),
              key: d.key.trim(),
              ...(d.property?.trim() ? { property: d.property.trim() } : {}),
              ...(d.version?.trim() ? { version: d.version.trim() } : {}),
            })),
          }
        : {}),
      ...(es.dataFrom && es.dataFrom.length > 0
        ? { dataFrom: es.dataFrom.map((df) => ({ key: df.key.trim() })) }
        : {}),
    }));
  }

  if (spec.hindsight) {
    const h: ProjectHindsightSpec = {};
    if (spec.hindsight.enabled !== undefined) h.enabled = spec.hindsight.enabled;
    if (spec.hindsight.bank?.trim()) h.bank = spec.hindsight.bank.trim();
    if (spec.hindsight.tag?.trim()) h.tag = spec.hindsight.tag.trim();
    if (spec.hindsight.autoRecall !== undefined) h.autoRecall = spec.hindsight.autoRecall;
    if (spec.hindsight.autoRetain !== undefined) h.autoRetain = spec.hindsight.autoRetain;
    if (spec.hindsight.turnSync !== undefined) h.turnSync = spec.hindsight.turnSync;
    if (Object.keys(h).length > 0) out.hindsight = h;
  }

  return out;
}

interface ProjectSpecFormProps {
  value: ProjectSpec;
  onChange: (next: ProjectSpec) => void;
  showDisplayName?: boolean;
  onDraftChange?: (openDrafts: string[]) => void;
}

function summarizeContextSource(c: ProjectContextSpec): string {
  switch (c.type) {
    case 'Git':
      return c.git?.repository || '—';
    case 'Skill':
      return c.skill?.repository || '—';
    case 'ConfigMap':
      return c.configMap?.name ? `${c.configMap.name}${c.configMap.key ? `/${c.configMap.key}` : ''}` : '—';
    case 'URL':
      return c.url?.source || '—';
    case 'Text':
      return c.text ? `${c.text.slice(0, 40)}${c.text.length > 40 ? '…' : ''}` : '—';
    case 'Runtime':
      return 'Platform runtime awareness';
    default:
      return '—';
  }
}

export const ProjectSpecForm: React.FC<ProjectSpecFormProps> = ({
  value,
  onChange,
  showDisplayName = true,
  onDraftChange,
}) => {
  const contexts = getUnifiedContexts(value);
  const unifiedCreds = getUnifiedCredentials(value);
  const plugins = value.plugins || [];

  const [newSkillName, setNewSkillName] = useState('');
  const [contextDraftOpen, setContextDraftOpen] = useState(false);
  const [credentialDraftOpen, setCredentialDraftOpen] = useState(false);

  useEffect(() => {
    if (!onDraftChange) return;
    const open: string[] = [];
    if (contextDraftOpen) open.push('Context');
    if (credentialDraftOpen) open.push('Credential');
    onDraftChange(open);
  }, [contextDraftOpen, credentialDraftOpen, onDraftChange]);

  const handleContextDraftState = useCallback((open: boolean) => {
    setContextDraftOpen(open);
    if (!open) setNewSkillName('');
  }, []);

  const handleCredentialDraftState = useCallback((open: boolean) => {
    setCredentialDraftOpen(open);
  }, []);

  const updateContexts = (next: ProjectContextSpec[]) => {
    onChange({
      ...value,
      repos: undefined,
      skills: undefined,
      contexts: next,
    });
  };

  const saveUnifiedCredentials = (entries: UnifiedCredentialEntry[]) => {
    const nextCreds: ProjectCredentialSpec[] = [];
    const nextExternals: ProjectExternalSecretSpec[] = [];
    entries.forEach((e) => {
      if (e.kind === 'external' && e.externalSecret) {
        nextExternals.push(e.externalSecret);
      } else if (e.credential) {
        nextCreds.push(e.credential);
      }
    });
    onChange({
      ...value,
      credentials: nextCreds,
      externalSecrets: nextExternals,
    });
  };

  const updateHindsight = (patch: Partial<ProjectHindsightSpec>) => {
    onChange({
      ...value,
      hindsight: {
        ...(value.hindsight || {}),
        ...patch,
      },
    });
  };

  const hindsightMode =
    value.hindsight?.enabled === true
      ? 'on'
      : value.hindsight?.enabled === false
        ? 'off'
        : 'inherit';

  return (
    <div className="space-y-6">
      {/* General */}
      <div className="space-y-4">
        {showDisplayName && (
          <div>
            <label htmlFor="project-displayName" className={labelClass}>
              Display Name
            </label>
            <input
              id="project-displayName"
              type="text"
              value={value.displayName || ''}
              onChange={(e) => onChange({ ...value, displayName: e.target.value })}
              placeholder="My Project"
              className={inputClass}
            />
          </div>
        )}
        <div>
          <label htmlFor="project-description" className={labelClass}>
            Description
          </label>
          <textarea
            id="project-description"
            rows={2}
            value={value.description || ''}
            onChange={(e) => onChange({ ...value, description: e.target.value })}
            placeholder="What this project is for..."
            className={inputClass}
          />
        </div>
      </div>

      {/* Unified Contexts */}
      <CollapsibleSection
        id="project-sub-contexts"
        level="subsection"
        title="Contexts"
        badge={contexts.length > 0 ? <SectionBadge>{contexts.length}</SectionBadge> : undefined}
      >
        <ItemEditorTable<ProjectContextSpec>
          items={contexts}
          addLabel="Add Context"
          itemLabel="Context"
          onChange={updateContexts}
          onDraftStateChange={handleContextDraftState}
          createDraft={() => ({
            type: 'Git',
            name: '',
            mountPath: '',
            git: { repository: '', ref: '' },
          })}
          cloneItem={(c) => ({
            ...c,
            git: c.git ? { ...c.git, secretRef: c.git.secretRef ? { ...c.git.secretRef } : undefined } : undefined,
            skill: c.skill
              ? {
                  ...c.skill,
                  names: c.skill.names ? [...c.skill.names] : undefined,
                  secretRef: c.skill.secretRef ? { ...c.skill.secretRef } : undefined,
                }
              : undefined,
            configMap: c.configMap ? { ...c.configMap } : undefined,
            url: c.url ? { ...c.url, secretRef: c.url.secretRef ? { ...c.url.secretRef } : undefined } : undefined,
          })}
          validateDraft={validateContextDraft}
          columns={[
            {
              key: 'name',
              header: 'Name',
              className: 'font-medium text-stone-800',
              render: (ctx, idx) => ctx.name || <span className="text-stone-400">context-{idx + 1}</span>,
            },
            {
              key: 'type',
              header: 'Type',
              render: (ctx) => (
                <span className="px-2 py-0.5 rounded bg-stone-100 text-stone-700 text-xs font-medium">
                  {ctx.type}
                </span>
              ),
            },
            {
              key: 'source',
              header: 'Source',
              className: 'font-mono text-xs text-stone-600 max-w-xs truncate',
              render: (ctx) => summarizeContextSource(ctx),
            },
            {
              key: 'target',
              header: 'Target',
              className: 'font-mono text-xs text-stone-500',
              render: (ctx, idx) =>
                ctx.mountPath ||
                (ctx.type === 'Skill' ? `/skills/${ctx.name || idx + 1}` : 'Default (agent context file)'),
            },
          ]}
          renderEditor={(ctx, setCtx) => (
            <div className="space-y-4">
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div>
                  <label className={labelClass}>Type</label>
                  <Select
                    value={ctx.type}
                    onChange={(nextType) => {
                      const t = nextType as ProjectContextSpec['type'];
                      const base: ProjectContextSpec = {
                        name: ctx.name,
                        description: ctx.description,
                        type: t,
                        mountPath: ctx.mountPath || '',
                      };
                      if (t === 'Git') base.git = ctx.git || { repository: '', ref: '' };
                      if (t === 'Skill') base.skill = ctx.skill || { repository: '', ref: '' };
                      if (t === 'Text') base.text = ctx.text || '';
                      if (t === 'ConfigMap') base.configMap = ctx.configMap || { name: '' };
                      if (t === 'URL') base.url = ctx.url || { source: '' };
                      if (t === 'Runtime') base.runtime = {};
                      setCtx(base);
                    }}
                    options={[
                      { value: 'Git', label: 'Git Repository' },
                      { value: 'Skill', label: 'Skill Repository' },
                      { value: 'Text', label: 'Text' },
                      { value: 'ConfigMap', label: 'ConfigMap' },
                      { value: 'URL', label: 'URL' },
                      { value: 'Runtime', label: 'Runtime' },
                    ]}
                  />
                </div>
                <div>
                  <label className={labelClass}>Name</label>
                  <input
                    type="text"
                    value={ctx.name || ''}
                    onChange={(e) => setCtx({ ...ctx, name: e.target.value })}
                    placeholder={ctx.type === 'Skill' ? 'team-skills' : 'my-context'}
                    className={inputClass}
                  />
                </div>
                {ctx.type !== 'Runtime' && ctx.type !== 'Skill' && (
                  <div>
                    <label className={labelClass}>
                      Mount Path {ctx.type === 'Git' ? '*' : ''}
                    </label>
                    <input
                      type="text"
                      value={ctx.mountPath || ''}
                      onChange={(e) => setCtx({ ...ctx, mountPath: e.target.value })}
                      placeholder={
                        ctx.type === 'Git'
                          ? 'my-repo'
                          : 'Empty = written to the agent context file'
                      }
                      className={inputClass}
                    />
                  </div>
                )}
              </div>

              {ctx.type === 'Git' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div className="sm:col-span-2">
                      <label className={labelClass}>Repository URL <span className="text-red-500">*</span></label>
                      <input
                        type="text"
                        value={ctx.git?.repository || ''}
                        onChange={(e) =>
                          setCtx({
                            ...ctx,
                            git: { ...(ctx.git || { repository: '' }), repository: e.target.value },
                          })
                        }
                        placeholder="https://example.org/org/repo.git"
                        className={inputClass}
                      />
                    </div>
                    <div>
                      <label className={labelClass}>Git Ref</label>
                      <input
                        type="text"
                        value={ctx.git?.ref || ''}
                        onChange={(e) =>
                          setCtx({
                            ...ctx,
                            git: { ...(ctx.git || { repository: '' }), ref: e.target.value },
                          })
                        }
                        placeholder="HEAD"
                        className={inputClass}
                      />
                    </div>
                  </div>
                  <AdvancedPart id="project-context-git-advanced" setCount={countSet(ctx.baseBranch, ctx.git?.secretRef, ctx.git?.sync)}>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={labelClass}>Base Branch</label>
                        <input
                          type="text"
                          value={ctx.baseBranch || ''}
                          onChange={(e) => setCtx({ ...ctx, baseBranch: e.target.value || undefined })}
                          placeholder="Remote default branch"
                          className={inputClass}
                        />
                      </div>
                      <div>
                        <label className={labelClass}>Credentials Secret</label>
                        <input
                          type="text"
                          value={ctx.git?.secretRef?.name || ''}
                          onChange={(e) =>
                            setCtx({
                              ...ctx,
                              git: {
                                ...(ctx.git || { repository: '' }),
                                secretRef: e.target.value ? { name: e.target.value } : undefined,
                              },
                            })
                          }
                          placeholder="git-credentials"
                          className={inputClass}
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                          <div>
                            <label className={labelClass}>Auto-Sync</label>
                            <Select
                              value={ctx.git?.sync?.enabled === false ? 'off' : ctx.git?.sync?.enabled === true ? 'on' : 'inherit'}
                              onChange={(v) =>
                                setCtx({
                                  ...ctx,
                                  git: {
                                    ...(ctx.git || { repository: '' }),
                                    sync: {
                                      ...(ctx.git?.sync || {}),
                                      enabled: v === 'on' ? true : v === 'off' ? false : undefined,
                                    },
                                  },
                                })
                              }
                              options={[
                                { value: 'inherit', label: 'Inherit (default on)' },
                                { value: 'on', label: 'Enabled' },
                                { value: 'off', label: 'Disabled' },
                              ]}
                            />
                            <p className="text-xs text-stone-400 mt-1">
                              Keep the checkout up to date with the remote.
                            </p>
                          </div>
                          <div>
                            <label className={labelClass}>Sync Interval</label>
                            <input
                              type="text"
                              value={ctx.git?.sync?.interval || ''}
                              onChange={(e) =>
                                setCtx({
                                  ...ctx,
                                  git: {
                                    ...(ctx.git || { repository: '' }),
                                    sync: {
                                      ...(ctx.git?.sync || {}),
                                      interval: e.target.value || undefined,
                                    },
                                  },
                                })
                              }
                              placeholder="300s"
                              className={inputClass}
                            />
                            <p className="text-xs text-stone-400 mt-1">
                              How often to check for updates (minimum 30s).
                            </p>
                          </div>
                          <div>
                            <label className={labelClass}>Sync Policy</label>
                            <Select
                              value={ctx.git?.sync?.policy || 'HotReload'}
                              onChange={(v) =>
                                setCtx({
                                  ...ctx,
                                  git: {
                                    ...(ctx.git || { repository: '' }),
                                    sync: {
                                      ...(ctx.git?.sync || {}),
                                      policy: v as 'HotReload' | 'Rollout',
                                    },
                                  },
                                })
                              }
                              options={[
                                { value: 'HotReload', label: 'Hot Reload' },
                                { value: 'Rollout', label: 'Rollout' },
                              ]}
                            />
                            <p className="text-xs text-stone-400 mt-1">
                              How new revisions are applied.
                            </p>
                          </div>
                        </div>
                      </div>
                    </div>
                  </AdvancedPart>
                </div>
              )}

              {ctx.type === 'Skill' && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div className="sm:col-span-2">
                      <label className={labelClass}>Skill Repository URL <span className="text-red-500">*</span></label>
                      <input
                        type="text"
                        value={ctx.skill?.repository || ''}
                        onChange={(e) =>
                          setCtx({
                            ...ctx,
                            skill: { ...(ctx.skill || { repository: '' }), repository: e.target.value },
                          })
                        }
                        placeholder="https://example.org/org/skills.git"
                        className={inputClass}
                      />
                    </div>
                  </div>
                  <AdvancedPart id="project-context-skill-advanced" setCount={countSet(ctx.skill?.ref, ctx.skill?.path, ctx.skill?.names)}>
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={labelClass}>Git Ref</label>
                        <input
                          type="text"
                          value={ctx.skill?.ref || ''}
                          onChange={(e) =>
                            setCtx({
                              ...ctx,
                              skill: { ...(ctx.skill || { repository: '' }), ref: e.target.value },
                            })
                          }
                          placeholder="HEAD"
                          className={inputClass}
                        />
                      </div>
                      <div>
                        <label className={labelClass}>Base Path</label>
                        <input
                          type="text"
                          value={ctx.skill?.path || ''}
                          onChange={(e) =>
                            setCtx({
                              ...ctx,
                              skill: { ...(ctx.skill || { repository: '' }), path: e.target.value },
                            })
                          }
                          placeholder="skills/"
                          className={inputClass}
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <label className={labelClass}>Skill Directory Filter</label>
                        <div className="flex flex-wrap gap-1.5 mb-2">
                          {(ctx.skill?.names || []).map((skillName, si) => (
                            <span
                              key={si}
                              className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-white border border-stone-200 text-xs font-mono text-stone-700"
                            >
                              {skillName}
                              <button
                                type="button"
                                onClick={() =>
                                  setCtx({
                                    ...ctx,
                                    skill: {
                                      ...(ctx.skill || { repository: '' }),
                                      names: (ctx.skill?.names || []).filter((_, j) => j !== si),
                                    },
                                  })
                                }
                                className="text-stone-400 hover:text-rose-600"
                                aria-label={`Remove ${skillName}`}
                              >
                                ×
                              </button>
                            </span>
                          ))}
                        </div>
                        <div className="flex gap-2">
                          <input
                            type="text"
                            value={newSkillName}
                            onChange={(e) => setNewSkillName(e.target.value)}
                            placeholder="Add skill directory name..."
                            className={inputClass}
                          />
                          <button
                            type="button"
                            onClick={() => {
                              const trimmed = newSkillName.trim();
                              if (!trimmed) return;
                              setCtx({
                                ...ctx,
                                skill: {
                                  ...(ctx.skill || { repository: '' }),
                                  names: [...(ctx.skill?.names || []), trimmed],
                                },
                              });
                              setNewSkillName('');
                            }}
                            className="px-3 py-2 text-xs font-medium text-stone-700 bg-white border border-stone-200 rounded-lg hover:bg-stone-50 shrink-0"
                          >
                            Add
                          </button>
                        </div>
                      </div>
                    </div>
                  </AdvancedPart>
                </div>
              )}

              {ctx.type === 'Text' && (
                <div>
                  <label className={labelClass}>Text Content <span className="text-red-500">*</span></label>
                  <textarea
                    rows={3}
                    value={ctx.text || ''}
                    onChange={(e) => setCtx({ ...ctx, text: e.target.value })}
                    placeholder="Context instructions or notes..."
                    className={inputClass}
                  />
                </div>
              )}

              {ctx.type === 'ConfigMap' && (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label className={labelClass}>ConfigMap Name <span className="text-red-500">*</span></label>
                    <input
                      type="text"
                      value={ctx.configMap?.name || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          configMap: { ...(ctx.configMap || { name: '' }), name: e.target.value },
                        })
                      }
                      placeholder="my-configmap"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Key (optional)</label>
                    <input
                      type="text"
                      value={ctx.configMap?.key || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          configMap: { ...(ctx.configMap || { name: '' }), key: e.target.value },
                        })
                      }
                      placeholder="config.md"
                      className={inputClass}
                    />
                  </div>
                </div>
              )}

              {ctx.type === 'URL' && (
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div className="sm:col-span-2">
                    <label className={labelClass}>Source URL <span className="text-red-500">*</span></label>
                    <input
                      type="text"
                      value={ctx.url?.source || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          url: { ...(ctx.url || { source: '' }), source: e.target.value },
                        })
                      }
                      placeholder="https://example.org/spec.yaml"
                      className={inputClass}
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <AdvancedPart id="project-context-url-advanced" setCount={countSet(ctx.url?.secretRef, ctx.url?.timeout)}>
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                        <div>
                          <label className={labelClass}>Auth Secret</label>
                          <input
                            type="text"
                            value={ctx.url?.secretRef?.name || ''}
                            onChange={(e) =>
                              setCtx({
                                ...ctx,
                                url: {
                                  ...(ctx.url || { source: '' }),
                                  secretRef: e.target.value ? { name: e.target.value } : undefined,
                                },
                              })
                            }
                            placeholder="url-auth-secret"
                            className={inputClass}
                          />
                        </div>
                        <div>
                          <label className={labelClass}>Timeout (seconds)</label>
                          <input
                            type="number"
                            min={1}
                            value={ctx.url?.timeout ?? ''}
                            onChange={(e) =>
                              setCtx({
                                ...ctx,
                                url: {
                                  ...(ctx.url || { source: '' }),
                                  timeout: e.target.value ? Number(e.target.value) : undefined,
                                },
                              })
                            }
                            placeholder="30"
                            className={inputClass}
                          />
                        </div>
                      </div>
                    </AdvancedPart>
                  </div>
                </div>
              )}
            </div>
          )}
        />
      </CollapsibleSection>

      {/* Unified Credentials */}
      <CollapsibleSection
        id="project-sub-credentials"
        level="subsection"
        title="Credentials"
        badge={unifiedCreds.length > 0 ? <SectionBadge>{unifiedCreds.length}</SectionBadge> : undefined}
      >
        <ItemEditorTable<UnifiedCredentialEntry>
          items={unifiedCreds}
          addLabel="Add Credential"
          itemLabel="Credential"
          onChange={saveUnifiedCredentials}
          onDraftStateChange={handleCredentialDraftState}
          createDraft={() => ({
            kind: 'env',
            credential: { name: '', secretRef: { name: '', key: '' }, env: '' },
          })}
          cloneItem={(e) => ({
            kind: e.kind,
            credential: e.credential
              ? { ...e.credential, secretRef: { ...e.credential.secretRef } }
              : undefined,
            externalSecret: e.externalSecret
              ? {
                  ...e.externalSecret,
                  storeRef: { ...e.externalSecret.storeRef },
                  data: e.externalSecret.data ? e.externalSecret.data.map((d) => ({ ...d })) : undefined,
                  dataFrom: e.externalSecret.dataFrom
                    ? e.externalSecret.dataFrom.map((df) => ({ ...df }))
                    : undefined,
                }
              : undefined,
          })}
          validateDraft={validateCredentialDraft}
          columns={[
            {
              key: 'name',
              header: 'Name',
              className: 'font-medium text-stone-800',
              render: (entry, idx) => {
                const name =
                  entry.kind === 'external'
                    ? entry.externalSecret?.name
                    : entry.credential?.name;
                return name || <span className="text-stone-400">credential-{idx + 1}</span>;
              },
            },
            {
              key: 'type',
              header: 'Type',
              render: (entry) => (
                <span className="px-2 py-0.5 rounded bg-stone-100 text-stone-700 text-xs font-medium">
                  {entry.kind === 'external'
                    ? 'External Secret'
                    : entry.kind === 'env'
                      ? 'Environment Secret'
                      : 'Mounted Secret'}
                </span>
              ),
            },
            {
              key: 'source',
              header: 'Source',
              className: 'font-mono text-xs text-stone-600',
              render: (entry) =>
                entry.kind === 'external'
                  ? `${entry.externalSecret?.storeRef?.kind || 'ClusterSecretStore'}/${entry.externalSecret?.storeRef?.name || ''}`
                  : entry.credential?.secretRef?.name || '—',
            },
            {
              key: 'target',
              header: 'Target',
              className: 'font-mono text-xs text-stone-500',
              render: (entry) =>
                entry.kind === 'external'
                  ? `${(entry.externalSecret?.data?.length || 0) + (entry.externalSecret?.dataFrom?.length || 0)} mapping(s)`
                  : entry.credential?.env || entry.credential?.mountPath || 'All keys as env',
            },
          ]}
          renderEditor={(entry, setEntry) => (
            <div className="space-y-4">
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className={labelClass}>Credential Type</label>
                  <Select
                    value={entry.kind}
                    onChange={(nextKind) => {
                      const k = nextKind as UnifiedCredentialKind;
                      if (k === 'external') {
                        setEntry({
                          kind: 'external',
                          externalSecret: entry.externalSecret || {
                            name: entry.credential?.name || '',
                            storeRef: { name: '', kind: 'ClusterSecretStore' },
                            data: [{ secretKey: '', key: '' }],
                          },
                        });
                      } else if (k === 'env') {
                        setEntry({
                          kind: 'env',
                          credential: {
                            name: entry.credential?.name || entry.externalSecret?.name || '',
                            secretRef: entry.credential?.secretRef || { name: '', key: '' },
                            env: entry.credential?.env || '',
                          },
                        });
                      } else {
                        setEntry({
                          kind: 'mount',
                          credential: {
                            name: entry.credential?.name || entry.externalSecret?.name || '',
                            secretRef: entry.credential?.secretRef || { name: '' },
                            mountPath: entry.credential?.mountPath || '',
                          },
                        });
                      }
                    }}
                    options={[
                      { value: 'env', label: 'Environment Secret' },
                      { value: 'mount', label: 'Mounted Secret' },
                      { value: 'external', label: 'External Secret (ESO)' },
                    ]}
                  />
                </div>
                <div>
                  <label className={labelClass}>Name <span className="text-red-500">*</span></label>
                  <input
                    type="text"
                    value={
                      entry.kind === 'external'
                        ? entry.externalSecret?.name || ''
                        : entry.credential?.name || ''
                    }
                    onChange={(e) => {
                      if (entry.kind === 'external' && entry.externalSecret) {
                        setEntry({
                          ...entry,
                          externalSecret: { ...entry.externalSecret, name: e.target.value },
                        });
                      } else if (entry.credential) {
                        setEntry({
                          ...entry,
                          credential: { ...entry.credential, name: e.target.value },
                        });
                      }
                    }}
                    placeholder="api-token"
                    className={inputClass}
                  />
                </div>
              </div>

              {entry.kind !== 'external' && entry.credential && (
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <div>
                    <label className={labelClass}>Secret Name <span className="text-red-500">*</span></label>
                    <input
                      type="text"
                      value={entry.credential.secretRef.name}
                      onChange={(e) =>
                        setEntry({
                          ...entry,
                          credential: {
                            ...entry.credential!,
                            secretRef: { ...entry.credential!.secretRef, name: e.target.value },
                          },
                        })
                      }
                      placeholder="my-secret"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>
                      Secret Key {entry.kind === 'env' ? '*' : '(optional)'}
                    </label>
                    <input
                      type="text"
                      value={entry.credential.secretRef.key || ''}
                      onChange={(e) =>
                        setEntry({
                          ...entry,
                          credential: {
                            ...entry.credential!,
                            secretRef: { ...entry.credential!.secretRef, key: e.target.value },
                          },
                        })
                      }
                      placeholder="token"
                      className={inputClass}
                    />
                  </div>
                  {entry.kind === 'env' ? (
                    <div>
                      <label className={labelClass}>Env Variable <span className="text-red-500">*</span></label>
                      <input
                        type="text"
                        value={entry.credential.env || ''}
                        onChange={(e) =>
                          setEntry({
                            ...entry,
                            credential: { ...entry.credential!, env: e.target.value, mountPath: undefined },
                          })
                        }
                        placeholder="API_TOKEN"
                        className={inputClass}
                      />
                    </div>
                  ) : (
                    <div>
                      <label className={labelClass}>Mount Path</label>
                      <input
                        type="text"
                        value={entry.credential.mountPath || ''}
                        onChange={(e) =>
                          setEntry({
                            ...entry,
                            credential: { ...entry.credential!, mountPath: e.target.value, env: undefined },
                          })
                        }
                        placeholder="/etc/secrets/token"
                        className={inputClass}
                      />
                    </div>
                  )}
                </div>
              )}

              {entry.kind === 'external' && entry.externalSecret && (
                <div className="space-y-3">
                  <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                    <div>
                      <label className={labelClass}>Store Kind</label>
                      <Select
                        value={entry.externalSecret.storeRef.kind || 'ClusterSecretStore'}
                        onChange={(kind) =>
                          setEntry({
                            ...entry,
                            externalSecret: {
                              ...entry.externalSecret!,
                              storeRef: {
                                ...entry.externalSecret!.storeRef,
                                kind: kind as 'SecretStore' | 'ClusterSecretStore',
                              },
                            },
                          })
                        }
                        options={[
                          { value: 'ClusterSecretStore', label: 'ClusterSecretStore' },
                          { value: 'SecretStore', label: 'SecretStore' },
                        ]}
                      />
                    </div>
                    <div>
                      <label className={labelClass}>Store Name <span className="text-red-500">*</span></label>
                      <input
                        type="text"
                        value={entry.externalSecret.storeRef.name}
                        onChange={(e) =>
                          setEntry({
                            ...entry,
                            externalSecret: {
                              ...entry.externalSecret!,
                              storeRef: { ...entry.externalSecret!.storeRef, name: e.target.value },
                            },
                          })
                        }
                        placeholder="openbao"
                        className={inputClass}
                      />
                    </div>
                    <div>
                      <label className={labelClass}>Refresh Interval</label>
                      <input
                        type="text"
                        value={entry.externalSecret.refreshInterval || ''}
                        onChange={(e) =>
                          setEntry({
                            ...entry,
                            externalSecret: {
                              ...entry.externalSecret!,
                              refreshInterval: e.target.value,
                            },
                          })
                        }
                        placeholder="1h"
                        className={inputClass}
                      />
                    </div>
                  </div>

                  <div className="space-y-2">
                    <label className={labelClass}>Key Mappings</label>
                    {(entry.externalSecret.data || []).map((d, di) => (
                      <div key={di} className="grid grid-cols-1 sm:grid-cols-5 gap-2 items-center">
                        <input
                          type="text"
                          value={d.secretKey}
                          onChange={(e) => {
                            const data = [...(entry.externalSecret!.data || [])];
                            data[di] = { ...data[di], secretKey: e.target.value };
                            setEntry({
                              ...entry,
                              externalSecret: { ...entry.externalSecret!, data },
                            });
                          }}
                          placeholder="Secret key"
                          className={inputClass}
                        />
                        <input
                          type="text"
                          value={d.key}
                          onChange={(e) => {
                            const data = [...(entry.externalSecret!.data || [])];
                            data[di] = { ...data[di], key: e.target.value };
                            setEntry({
                              ...entry,
                              externalSecret: { ...entry.externalSecret!, data },
                            });
                          }}
                          placeholder="Remote key path"
                          className={inputClass}
                        />
                        <input
                          type="text"
                          value={d.version || ''}
                          onChange={(e) => {
                            const data = [...(entry.externalSecret!.data || [])];
                            data[di] = { ...data[di], version: e.target.value || undefined };
                            setEntry({
                              ...entry,
                              externalSecret: { ...entry.externalSecret!, data },
                            });
                          }}
                          placeholder="Version (optional)"
                          className={inputClass}
                        />
                        <input
                          type="text"
                          value={d.property || ''}
                          onChange={(e) => {
                            const data = [...(entry.externalSecret!.data || [])];
                            data[di] = { ...data[di], property: e.target.value };
                            setEntry({
                              ...entry,
                              externalSecret: { ...entry.externalSecret!, data },
                            });
                          }}
                          placeholder="Property (optional)"
                          className={inputClass}
                        />
                        <button
                          type="button"
                          onClick={() => {
                            const data = (entry.externalSecret!.data || []).filter((_, j) => j !== di);
                            setEntry({
                              ...entry,
                              externalSecret: { ...entry.externalSecret!, data },
                            });
                          }}
                          className="text-xs text-rose-600 hover:text-rose-700 justify-self-start"
                        >
                          Remove
                        </button>
                      </div>
                    ))}
                    <button
                      type="button"
                      onClick={() =>
                        setEntry({
                          ...entry,
                          externalSecret: {
                            ...entry.externalSecret!,
                            data: [...(entry.externalSecret!.data || []), { secretKey: '', key: '' }],
                          },
                        })
                      }
                      className="text-xs font-medium text-primary-600 hover:text-primary-700"
                    >
                      + Add Mapping
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}
        />
      </CollapsibleSection>

      {/* MCP Servers */}
      <CollapsibleSection
        id="project-sub-mcp-servers"
        level="subsection"
        title="MCP Servers"
        badge={value.mcpServers?.length ? <SectionBadge>{value.mcpServers.length}</SectionBadge> : undefined}
      >
        <MCPServersEditor
          items={value.mcpServers || []}
          onChange={(next) => onChange({ ...value, mcpServers: next.length > 0 ? next : undefined })}
        />
      </CollapsibleSection>

      {/* Instructions */}
      <CollapsibleSection
        id="project-sub-instructions"
        level="subsection"
        title="Instructions"
      >
        <InstructionsEditor
          value={value.instructions || {}}
          onChange={(next) => onChange({ ...value, instructions: next.name || next.key ? next : undefined })}
        />
      </CollapsibleSection>

      {/* Sandbox Grants */}
      <CollapsibleSection
        id="project-sub-grants"
        level="subsection"
        title="Sandbox Grants"
      >
        <SandboxGrantsEditor
          value={value.grants || {}}
          onChange={(next) =>
            onChange({
              ...value,
              grants: next.roPaths?.length || next.rwPaths?.length || next.env?.length ? next : undefined,
            })
          }
        />
      </CollapsibleSection>

      {/* Hindsight Memory */}
      <CollapsibleSection
        id="project-sub-hindsight"
        level="subsection"
        title="Hindsight Memory"
      >
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="hindsight-enabled" className={labelClass}>
                Status
              </label>
              <Select
                id="hindsight-enabled"
                value={hindsightMode}
                onChange={(v) =>
                  updateHindsight({
                    enabled: v === 'on' ? true : v === 'off' ? false : undefined,
                  })
                }
                options={[
                  { value: 'inherit', label: 'Inherit Job Default' },
                  { value: 'on', label: 'Enabled' },
                  { value: 'off', label: 'Disabled' },
                ]}
              />
              <p className="text-xs text-stone-400 mt-1">
                Enable or disable Hindsight memory for this project.
              </p>
            </div>
            <div>
              <label htmlFor="hindsight-bank" className={labelClass}>
                Memory Bank
              </label>
              <input
                id="hindsight-bank"
                type="text"
                maxLength={64}
                value={value.hindsight?.bank || ''}
                onChange={(e) => updateHindsight({ bank: e.target.value })}
                placeholder="Normalized project name"
                className={inputClass}
              />
              <p className="text-xs text-stone-400 mt-1">
                Defaults to the normalized project name when empty.
              </p>
            </div>
          </div>
          <AdvancedPart
            id="project-hindsight-advanced"
            setCount={countSet(
              value.hindsight?.tag,
              value.hindsight?.autoRecall,
              value.hindsight?.autoRetain,
              value.hindsight?.turnSync,
            )}
          >
            <div className="space-y-4">
              <div className="sm:max-w-xs">
                <div>
                  <label htmlFor="hindsight-tag" className={labelClass}>
                    Project Tag
                  </label>
                  <input
                    id="hindsight-tag"
                    type="text"
                    maxLength={64}
                    value={value.hindsight?.tag || ''}
                    onChange={(e) => updateHindsight({ tag: e.target.value })}
                    placeholder="e.g. backend"
                    className={inputClass}
                  />
                  <p className="text-xs text-stone-400 mt-1">
                    Optional tag for filtering recall and retain entries.
                  </p>
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <Checkbox
                    id="hindsight-autoRecall"
                    checked={Boolean(value.hindsight?.autoRecall)}
                    onChange={(checked) => updateHindsight({ autoRecall: checked })}
                    label="Auto Recall"
                  />
                  <p className="text-xs text-stone-400 mt-1">
                    Automatically recall relevant memories at job start.
                  </p>
                </div>
                <div>
                  <Checkbox
                    id="hindsight-autoRetain"
                    checked={Boolean(value.hindsight?.autoRetain)}
                    onChange={(checked) => updateHindsight({ autoRetain: checked })}
                    label="Auto Retain"
                  />
                  <p className="text-xs text-stone-400 mt-1">
                    Automatically retain learnings when a job finishes.
                  </p>
                </div>
                <div>
                  <Checkbox
                    id="hindsight-turnSync"
                    checked={Boolean(value.hindsight?.turnSync)}
                    onChange={(checked) => updateHindsight({ turnSync: checked })}
                    label="Per-Turn Hindsight Sync"
                  />
                  <p className="text-xs text-stone-400 mt-1">
                    Recall and retain memory after every conversation turn.
                  </p>
                </div>
              </div>
            </div>
          </AdvancedPart>
        </div>
      </CollapsibleSection>

      {/* Plugins */}
      <CollapsibleSection
        id="project-sub-plugins"
        level="subsection"
        title="Plugins"
        badge={plugins.length > 0 ? <SectionBadge>{plugins.length}</SectionBadge> : undefined}
      >
        <div className="space-y-3">
          {plugins.map((plugin, idx) => (
            <div key={idx} className="grid grid-cols-1 sm:grid-cols-3 gap-3 items-end">
              <div>
                <label className={labelClass}>Package Name <span className="text-red-500">*</span></label>
                <input
                  type="text"
                  value={plugin.name}
                  onChange={(e) => {
                    const next: ProjectPluginSpec[] = plugins.map((p, i) =>
                      i === idx ? { ...p, name: e.target.value } : p
                    );
                    onChange({ ...value, plugins: next });
                  }}
                  placeholder="@scope/plugin"
                  className={inputClass}
                />
              </div>
              <div>
                <label className={labelClass}>Target</label>
                <Select
                  value={plugin.target || 'server'}
                  onChange={(t) => {
                    const next: ProjectPluginSpec[] = plugins.map((p, i) =>
                      i === idx ? { ...p, target: t as 'server' | 'tui' } : p
                    );
                    onChange({ ...value, plugins: next });
                  }}
                  options={[
                    { value: 'server', label: 'Server' },
                    { value: 'tui', label: 'TUI' },
                  ]}
                />
              </div>
              <div>
                <button
                  type="button"
                  onClick={() =>
                    onChange({ ...value, plugins: plugins.filter((_, i) => i !== idx) })
                  }
                  className="px-3 py-2 text-xs font-medium text-rose-600 hover:text-rose-700"
                >
                  Remove
                </button>
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({ ...value, plugins: [...plugins, { name: '', target: 'server' }] })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 bg-primary-50 hover:bg-primary-100 rounded-lg transition-colors"
          >
            + Add Plugin
          </button>
        </div>
      </CollapsibleSection>
    </div>
  );
};

export default ProjectSpecForm;
