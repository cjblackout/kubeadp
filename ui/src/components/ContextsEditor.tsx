import React from 'react';
import {
  type ContextConfigMapSource,
  type ContextGitSource,
  type ContextItem,
  type ContextSkillSource,
  type ContextUrlSource,
} from '../api/client';
import { AdvancedPart, countSet } from './FormShell';
import ItemEditorTable from './ItemEditorTable';
import Select from './Select';
import Checkbox from './Checkbox';

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const DURATION_RE = /^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$/;
const HTTP_URL_RE = /^https?:\/\/.+$/;
const SKILL_NAME_RE = /^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$/;

export type ContextEditorType = ContextItem['type'];

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';

/** Validates a context draft against the CRD constraints for its type. */
export function validateContextDraft(
  ctx: ContextItem,
  editingIndex: number | null,
  existing: ContextItem[],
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
    if (trimmedName.length > 63 || !DNS_LABEL_RE.test(trimmedName)) {
      errors.push('Name must be a valid DNS label (max 63 chars)');
    }
  }
  if (ctx.mountPath?.includes('..')) {
    errors.push('Mount path must not contain ".."');
  }
  if (ctx.type === 'Text' && !ctx.text?.trim()) {
    errors.push('Text content is required for a Text context');
  }
  if (ctx.type === 'ConfigMap') {
    if (!ctx.configMap?.name?.trim()) {
      errors.push('ConfigMap name is required');
    }
    if (ctx.configMap?.key?.trim() && !DNS_LABEL_RE.test(ctx.configMap.key.trim())) {
      errors.push('ConfigMap key must be a valid DNS label');
    }
  }
  if (ctx.type === 'Git') {
    if (!ctx.git?.repository?.trim()) {
      errors.push('Git repository URL is required');
    }
    if (!ctx.mountPath?.trim()) {
      errors.push('Mount path is required for a Git context');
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
    if (!ctx.skill?.repository?.trim()) {
      errors.push('Git repository URL is required for a Skill context');
    }
    (ctx.skill?.names || []).forEach((n) => {
      if (!n || n.length > 253 || !SKILL_NAME_RE.test(n)) {
        errors.push(`Invalid skill directory name "${n}"`);
      }
    });
  }
  return errors;
}

function summarizeSource(ctx: ContextItem): string {
  switch (ctx.type) {
    case 'Git':
      return ctx.git?.repository || '—';
    case 'Skill':
      return ctx.skill?.repository || '—';
    case 'ConfigMap':
      return ctx.configMap?.name
        ? `${ctx.configMap.name}${ctx.configMap.key ? `/${ctx.configMap.key}` : ''}`
        : '—';
    case 'URL':
      return ctx.url?.source || '—';
    case 'Text':
      return ctx.text ? `${ctx.text.slice(0, 40)}${ctx.text.length > 40 ? '…' : ''}` : '—';
    case 'Runtime':
      return 'Platform runtime awareness';
    default:
      return '—';
  }
}

function summarizeTarget(ctx: ContextItem, idx: number): string {
  return (
    ctx.mountPath ||
    (ctx.type === 'Skill' ? `/skills/${ctx.name || idx + 1}` : 'Default (agent context file)')
  );
}

/** Serializes a context item to the CRD shape, dropping empty optional fields. */
export function cleanContextItem(ctx: ContextItem): ContextItem {
  const item: ContextItem = {
    type: ctx.type,
    ...(ctx.name?.trim() ? { name: ctx.name.trim() } : {}),
    ...(ctx.description?.trim() ? { description: ctx.description.trim() } : {}),
    ...(ctx.mountPath?.trim() ? { mountPath: ctx.mountPath.trim() } : {}),
    ...(ctx.fileMode !== undefined ? { fileMode: ctx.fileMode } : {}),
  };
  if (ctx.type === 'Text') item.text = ctx.text || '';
  if (ctx.type === 'ConfigMap') {
    item.configMap = {
      name: ctx.configMap?.name?.trim() || '',
      ...(ctx.configMap?.key?.trim() ? { key: ctx.configMap.key.trim() } : {}),
      ...(ctx.configMap?.optional ? { optional: true } : {}),
    };
  }
  if (ctx.type === 'Git' && ctx.git) {
    const g = ctx.git;
    item.git = {
      repository: g.repository,
      ...(g.ref?.trim() ? { ref: g.ref.trim() } : {}),
      ...(g.path?.trim() ? { path: g.path.trim() } : {}),
      ...(g.depth !== undefined ? { depth: g.depth } : {}),
      ...(g.recurseSubmodules ? { recurseSubmodules: true } : {}),
      ...(g.secretRef?.name?.trim() ? { secretRef: { name: g.secretRef.name.trim() } } : {}),
      ...(g.sync && (g.sync.enabled || g.sync.interval?.trim() || g.sync.policy)
        ? {
            sync: {
              enabled: Boolean(g.sync.enabled),
              ...(g.sync.interval?.trim() ? { interval: g.sync.interval.trim() } : {}),
              ...(g.sync.policy ? { policy: g.sync.policy } : {}),
            },
          }
        : {}),
    };
  }
  if (ctx.type === 'Runtime') item.runtime = {};
  if (ctx.type === 'URL' && ctx.url) {
    const u = ctx.url;
    item.url = {
      source: u.source.trim(),
      ...(u.headers && Object.keys(u.headers).length > 0 ? { headers: u.headers } : {}),
      ...(u.secretRef?.name?.trim() ? { secretRef: { name: u.secretRef.name.trim() } } : {}),
      ...(u.insecureSkipTLSVerify ? { insecureSkipTLSVerify: true } : {}),
      ...(u.timeout !== undefined ? { timeout: u.timeout } : {}),
    };
  }
  if (ctx.type === 'Skill' && ctx.skill) {
    const s = ctx.skill;
    const names = (s.names || []).map((n) => n.trim()).filter(Boolean);
    item.skill = {
      repository: s.repository.trim(),
      ...(s.ref?.trim() ? { ref: s.ref.trim() } : {}),
      ...(s.path?.trim() ? { path: s.path.trim() } : {}),
      ...(names.length > 0 ? { names } : {}),
      ...(s.depth !== undefined ? { depth: s.depth } : {}),
      ...(s.recurseSubmodules ? { recurseSubmodules: true } : {}),
      ...(s.secretRef?.name?.trim() ? { secretRef: { name: s.secretRef.name.trim() } } : {}),
    };
  }
  return item;
}

export interface ContextsEditorProps {
  items: ContextItem[];
  onChange: (next: ContextItem[]) => void;
  onDraftStateChange?: (hasOpenDraft: boolean) => void;
  /** Set to disable mount path for Git contexts (some CRDs require it always). */
  gitMountRequired?: boolean;
}

/**
 * A reusable, full-featured editor for inline context items that appear on
 * Agent, AgentTemplate, Job, and CronJob specs. Covers every type the CRD
 * supports (Text, ConfigMap, Git, Runtime, URL, Skill) with validation and a
 * live table that reflects the current items.
 */
export default function ContextsEditor({
  items,
  onChange,
  onDraftStateChange,
  gitMountRequired = true,
}: ContextsEditorProps) {
  const cloneItem = (c: ContextItem): ContextItem => ({
    ...c,
    git: c.git
      ? {
          ...c.git,
          secretRef: c.git.secretRef ? { ...c.git.secretRef } : undefined,
          sync: c.git.sync ? { ...c.git.sync } : undefined,
        }
      : undefined,
    skill: c.skill
      ? {
          ...c.skill,
          names: c.skill.names ? [...c.skill.names] : undefined,
          secretRef: c.skill.secretRef ? { ...c.skill.secretRef } : undefined,
        }
      : undefined,
    configMap: c.configMap ? { ...c.configMap } : undefined,
    url: c.url ? { ...c.url, secretRef: c.url.secretRef ? { ...c.url.secretRef } : undefined } : undefined,
  });

  return (
    <ItemEditorTable<ContextItem>
      items={items}
      addLabel="Add Context"
      itemLabel="Context"
      onChange={onChange}
      onDraftStateChange={onDraftStateChange}
      createDraft={() => ({
        type: 'Git',
        name: '',
        mountPath: '',
        git: { repository: '', ref: '' },
      })}
      cloneItem={cloneItem}
      validateDraft={validateContextDraft}
      columns={[
        {
          key: 'name',
          header: 'Name',
          className: 'font-medium text-stone-800',
          render: (ctx, idx) =>
            ctx.name || <span className="text-stone-400">context-{idx + 1}</span>,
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
          render: (ctx) => summarizeSource(ctx),
        },
        {
          key: 'target',
          header: 'Target',
          className: 'font-mono text-xs text-stone-500',
          render: (ctx, idx) => summarizeTarget(ctx, idx),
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
                  const t = nextType as ContextEditorType;
                  const base: ContextItem = {
                    name: ctx.name,
                    description: ctx.description,
                    type: t,
                    mountPath: ctx.mountPath || '',
                  };
                  if (t === 'Git') base.git = ctx.git || { repository: '' };
                  if (t === 'Skill') base.skill = ctx.skill || { repository: '' };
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
                  Mount Path {ctx.type === 'Git' && gitMountRequired ? '*' : ''}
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

          {ctx.type === 'Text' && (
            <div>
              <label className={labelClass}>Text Content <span className="text-red-500">*</span></label>
              <textarea
                rows={4}
                value={ctx.text || ''}
                onChange={(e) => setCtx({ ...ctx, text: e.target.value })}
                placeholder="Plain text injected into the agent context"
                className={inputClass}
              />
            </div>
          )}

          {ctx.type === 'ConfigMap' && (
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div>
                <label className={labelClass}>ConfigMap Name <span className="text-red-500">*</span></label>
                <input
                  type="text"
                  value={ctx.configMap?.name || ''}
                  onChange={(e) =>
                    setCtx({
                      ...ctx,
                      configMap: {
                        ...(ctx.configMap || { name: '' }),
                        name: e.target.value,
                      } as ContextConfigMapSource,
                    })
                  }
                  placeholder="my-config"
                  className={inputClass}
                />
              </div>
              <div>
                <label className={labelClass}>Key</label>
                <input
                  type="text"
                  value={ctx.configMap?.key || ''}
                  onChange={(e) =>
                    setCtx({
                      ...ctx,
                      configMap: {
                        ...(ctx.configMap || { name: '' }),
                        key: e.target.value || undefined,
                      } as ContextConfigMapSource,
                    })
                  }
                  placeholder="optional key"
                  className={inputClass}
                />
              </div>
              <div className="flex items-end pb-1">
                <Checkbox
                  id={`ctx-optional-${ctx.type}`}
                  checked={Boolean(ctx.configMap?.optional)}
                  onChange={(checked) =>
                    setCtx({
                      ...ctx,
                      configMap: {
                        ...(ctx.configMap || { name: '' }),
                        optional: checked,
                      } as ContextConfigMapSource,
                    })
                  }
                  label="Optional"
                />
              </div>
            </div>
          )}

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
                        git: {
                          ...(ctx.git || { repository: '' }),
                          repository: e.target.value,
                        } as ContextGitSource,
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
                        git: { ...(ctx.git || { repository: '' }), ref: e.target.value || undefined } as ContextGitSource,
                      })
                    }
                    placeholder="HEAD"
                    className={inputClass}
                  />
                </div>
              </div>
              <AdvancedPart id="context-git-advanced" setCount={countSet(ctx.git?.path, ctx.git?.depth, ctx.git?.secretRef, ctx.git?.recurseSubmodules, ctx.git?.sync)}>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label className={labelClass}>Path</label>
                    <input
                      type="text"
                      value={ctx.git?.path || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          git: {
                            ...(ctx.git || { repository: '' }),
                            path: e.target.value || undefined,
                          } as ContextGitSource,
                        })
                      }
                      placeholder="subdirectory (optional)"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Depth</label>
                    <input
                      type="number"
                      min={0}
                      value={ctx.git?.depth ?? ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          git: {
                            ...(ctx.git || { repository: '' }),
                            depth: e.target.value === '' ? undefined : Number(e.target.value),
                          } as ContextGitSource,
                        })
                      }
                      placeholder="Full clone (default)"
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
                          } as ContextGitSource,
                        })
                      }
                      placeholder="git-credentials"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Recurse Submodules</label>
                    <Checkbox
                      id={`ctx-recurse-${ctx.type}`}
                      checked={Boolean(ctx.git?.recurseSubmodules)}
                      onChange={(checked) =>
                        setCtx({
                          ...ctx,
                          git: {
                            ...(ctx.git || { repository: '' }),
                            recurseSubmodules: checked,
                          } as ContextGitSource,
                        })
                      }
                      label="Clone submodules"
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <GitSyncEditor
                      label="Auto Sync"
                      sync={ctx.git?.sync}
                      onChange={(sync) =>
                        setCtx({
                          ...ctx,
                          git: {
                            ...(ctx.git || { repository: '' }),
                            sync: sync || undefined,
                          } as ContextGitSource,
                        })
                      }
                    />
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
                        skill: {
                          ...(ctx.skill || { repository: '' }),
                          repository: e.target.value,
                        } as ContextSkillSource,
                      })
                    }
                    placeholder="https://example.org/org/skills.git"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Git Ref</label>
                  <input
                    type="text"
                    value={ctx.skill?.ref || ''}
                    onChange={(e) =>
                      setCtx({
                        ...ctx,
                        skill: {
                          ...(ctx.skill || { repository: '' }),
                          ref: e.target.value || undefined,
                        } as ContextSkillSource,
                      })
                    }
                    placeholder="HEAD"
                    className={inputClass}
                  />
                </div>
              </div>
              <AdvancedPart id="context-skill-advanced" setCount={countSet(ctx.skill?.path, ctx.skill?.depth, ctx.skill?.secretRef, ctx.skill?.recurseSubmodules, ctx.skill?.names)}>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label className={labelClass}>Path</label>
                    <input
                      type="text"
                      value={ctx.skill?.path || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          skill: {
                            ...(ctx.skill || { repository: '' }),
                            path: e.target.value || undefined,
                          } as ContextSkillSource,
                        })
                      }
                      placeholder="skills/ (optional)"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Depth</label>
                    <input
                      type="number"
                      min={0}
                      value={ctx.skill?.depth ?? ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          skill: {
                            ...(ctx.skill || { repository: '' }),
                            depth: e.target.value === '' ? undefined : Number(e.target.value),
                          } as ContextSkillSource,
                        })
                      }
                      placeholder="Full clone (default)"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Credentials Secret</label>
                    <input
                      type="text"
                      value={ctx.skill?.secretRef?.name || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          skill: {
                            ...(ctx.skill || { repository: '' }),
                            secretRef: e.target.value ? { name: e.target.value } : undefined,
                          } as ContextSkillSource,
                        })
                      }
                      placeholder="git-credentials"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Recurse Submodules</label>
                    <Checkbox
                      id={`ctx-skill-recurse`}
                      checked={Boolean(ctx.skill?.recurseSubmodules)}
                      onChange={(checked) =>
                        setCtx({
                          ...ctx,
                          skill: {
                            ...(ctx.skill || { repository: '' }),
                            recurseSubmodules: checked,
                          } as ContextSkillSource,
                        })
                      }
                      label="Clone submodules"
                    />
                  </div>
                  <div className="sm:col-span-2">
                    <SkillNamesEditor
                      names={ctx.skill?.names || []}
                      onChange={(names) =>
                        setCtx({
                          ...ctx,
                          skill: {
                            ...(ctx.skill || { repository: '' }),
                            names: names.length > 0 ? names : undefined,
                          } as ContextSkillSource,
                        })
                      }
                    />
                  </div>
                </div>
              </AdvancedPart>
            </div>
          )}

          {ctx.type === 'URL' && (
            <div className="space-y-3">
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="sm:col-span-2">
                  <label className={labelClass}>URL Source <span className="text-red-500">*</span></label>
                  <input
                    type="text"
                    value={ctx.url?.source || ''}
                    onChange={(e) =>
                      setCtx({
                        ...ctx,
                        url: {
                          ...(ctx.url || { source: '' }),
                          source: e.target.value,
                        } as ContextUrlSource,
                      })
                    }
                    placeholder="https://example.org/doc.md"
                    className={inputClass}
                  />
                </div>
              </div>
              <AdvancedPart id="context-url-advanced" setCount={countSet(ctx.url?.timeout, ctx.url?.secretRef, ctx.url?.insecureSkipTLSVerify)}>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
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
                            timeout: e.target.value === '' ? undefined : Number(e.target.value),
                          } as ContextUrlSource,
                        })
                      }
                      placeholder="30 (default)"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Credentials Secret</label>
                    <input
                      type="text"
                      value={ctx.url?.secretRef?.name || ''}
                      onChange={(e) =>
                        setCtx({
                          ...ctx,
                          url: {
                            ...(ctx.url || { source: '' }),
                            secretRef: e.target.value ? { name: e.target.value } : undefined,
                          } as ContextUrlSource,
                        })
                      }
                      placeholder="url-credentials"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Insecure TLS</label>
                    <Checkbox
                      id={`ctx-url-insecure`}
                      checked={Boolean(ctx.url?.insecureSkipTLSVerify)}
                      onChange={(checked) =>
                        setCtx({
                          ...ctx,
                          url: {
                            ...(ctx.url || { source: '' }),
                            insecureSkipTLSVerify: checked,
                          } as ContextUrlSource,
                        })
                      }
                      label="Skip TLS verification"
                    />
                  </div>
                </div>
              </AdvancedPart>
              {ctx.url?.headers && Object.keys(ctx.url.headers).length > 0 && (
                <div className="space-y-2">
                  <label className={labelClass}>Headers</label>
                  {Object.entries(ctx.url.headers).map(([k, v]) => (
                    <div key={k} className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                      <input
                        type="text"
                        value={k}
                        onChange={(e) => {
                          const headers = { ...(ctx.url?.headers || {}) };
                          const newKey = e.target.value;
                          delete headers[k];
                          if (newKey) headers[newKey] = v;
                          setCtx({
                            ...ctx,
                            url: { ...(ctx.url || { source: '' }), headers } as ContextUrlSource,
                          });
                        }}
                        className={inputClass}
                      />
                      <div className="flex gap-2">
                        <input
                          type="text"
                          value={v}
                          onChange={(e) =>
                            setCtx({
                              ...ctx,
                              url: {
                                ...(ctx.url || { source: '' }),
                                headers: { ...(ctx.url?.headers || {}), [k]: e.target.value },
                              } as ContextUrlSource,
                            })
                          }
                          className={inputClass}
                        />
                        <button
                          type="button"
                          className="px-2 text-xs text-stone-400 hover:text-red-500"
                          onClick={() => {
                            const headers = { ...(ctx.url?.headers || {}) };
                            delete headers[k];
                            setCtx({
                              ...ctx,
                              url: { ...(ctx.url || { source: '' }), headers } as ContextUrlSource,
                            });
                          }}
                          aria-label={`Remove header ${k}`}
                        >
                          Remove
                        </button>
                      </div>
                    </div>
                  ))}
                  <button
                    type="button"
                    className="text-xs font-medium text-primary-600 dark:text-primary-400 hover:underline"
                    onClick={() =>
                      setCtx({
                        ...ctx,
                        url: {
                          ...(ctx.url || { source: '' }),
                          headers: { ...(ctx.url?.headers || {}), '': '' },
                        } as ContextUrlSource,
                      })
                    }
                  >
                    + Add Header
                  </button>
                </div>
              )}
            </div>
          )}

          <div>
            <label className={labelClass}>Description</label>
            <input
              type="text"
              value={ctx.description || ''}
              onChange={(e) => setCtx({ ...ctx, description: e.target.value })}
              placeholder="What this context provides (optional)"
              className={inputClass}
            />
          </div>
        </div>
      )}
    />
  );
}

function GitSyncEditor({
  label,
  sync,
  onChange,
}: {
  label: string;
  sync?: ContextGitSource['sync'];
  onChange: (sync: ContextGitSource['sync']) => void;
}) {
  return (
    <div className="space-y-2 rounded-lg border border-stone-200 p-3">
      <Checkbox
        id={`ctx-sync-${label}`}
        checked={Boolean(sync?.enabled)}
        onChange={(checked) => onChange({ ...(sync || { enabled: checked }), enabled: checked })}
        label={label}
      />
      {sync?.enabled && (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label className={labelClass}>Interval</label>
            <input
              type="text"
              value={sync?.interval || ''}
              onChange={(e) => onChange({ ...(sync || { enabled: true }), interval: e.target.value || undefined })}
              placeholder="300s (default)"
              className={inputClass}
            />
          </div>
          <div>
            <label className={labelClass}>Policy</label>
            <Select
              value={sync?.policy || ''}
              onChange={(v) => onChange({ ...(sync || { enabled: true }), policy: v || undefined })}
              options={[
                { value: '', label: 'Default' },
                { value: 'HotReload', label: 'Hot Reload' },
                { value: 'Rollout', label: 'Rollout' },
              ]}
            />
          </div>
        </div>
      )}
    </div>
  );
}

function SkillNamesEditor({
  names,
  onChange,
}: {
  names: string[];
  onChange: (names: string[]) => void;
}) {
  return (
    <div className="space-y-2">
      <label className={labelClass}>Skill Directories</label>
      {names.map((n, i) => (
        <div key={i} className="flex gap-2">
          <input
            type="text"
            value={n}
            onChange={(e) =>
              onChange(names.map((x, xi) => (xi === i ? e.target.value : x)))
            }
            placeholder="skill-name"
            className={inputClass}
          />
          <button
            type="button"
            className="px-2 text-xs text-stone-400 hover:text-red-500"
            onClick={() => onChange(names.filter((_, xi) => xi !== i))}
            aria-label={`Remove skill ${n}`}
          >
            Remove
          </button>
        </div>
      ))}
      <button
        type="button"
        className="text-xs font-medium text-primary-600 dark:text-primary-400 hover:underline"
        onClick={() => onChange([...names, ''])}
      >
        + Add Skill Directory
      </button>
    </div>
  );
}
