import React from 'react';
import {
  ProjectContextSpec,
  ProjectCredentialSpec,
  ProjectExternalSecretSpec,
  ProjectPluginSpec,
  ProjectRepoSpec,
  ProjectSkillSpec,
  ProjectSpec,
} from '../api/client';
import CollapsibleSection from './CollapsibleSection';
import Select from './Select';
import Checkbox from './Checkbox';

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const DURATION_RE = /^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$/;
const HTTP_URL_RE = /^https?:\/\/.+$/;
const SKILL_NAME_RE = /^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$/;

export const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5';
export const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-800 dark:text-stone-100 placeholder:text-stone-400 dark:placeholder:text-stone-500';
export const subCardClass =
  'rounded-xl border border-stone-200 dark:border-stone-700 bg-stone-50/60 dark:bg-stone-800/40 p-4 space-y-4';

export function validateProjectSpec(spec: ProjectSpec): string[] {
  const errors: string[] = [];

  (spec.repos || []).forEach((repo, i) => {
    const prefix = `Repository #${i + 1}`;
    if (!repo.name.trim()) {
      errors.push(`${prefix}: name is required`);
    } else if (repo.name.length > 63 || !DNS_LABEL_RE.test(repo.name)) {
      errors.push(`${prefix}: name must be a valid DNS label (max 63 chars)`);
    }
    if (!repo.git?.repository?.trim()) {
      errors.push(`${prefix}: git repository URL is required`);
    }
    if (repo.git?.depth !== undefined && repo.git.depth < 0) {
      errors.push(`${prefix}: depth must be 0 or greater`);
    }
    if (repo.git?.sync?.interval && !DURATION_RE.test(repo.git.sync.interval)) {
      errors.push(`${prefix}: sync interval must be a valid duration (e.g. 5m, 30s)`);
    }
  });

  (spec.contexts || []).forEach((ctx, i) => {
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
      if (ctx.git?.sync?.interval && !DURATION_RE.test(ctx.git.sync.interval)) {
        errors.push(`${prefix}: sync interval must be a valid duration`);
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
  });

  (spec.skills || []).forEach((skill, i) => {
    const prefix = `Skill #${i + 1}`;
    if (!skill.name.trim()) {
      errors.push(`${prefix}: name is required`);
    } else if (skill.name.length > 63 || !DNS_LABEL_RE.test(skill.name)) {
      errors.push(`${prefix}: name must be a valid DNS label (max 63 chars)`);
    }
    if (!skill.git?.repository?.trim()) {
      errors.push(`${prefix}: git repository URL is required`);
    }
    (skill.git?.names || []).forEach((n) => {
      if (!n || n.length > 253 || !SKILL_NAME_RE.test(n)) {
        errors.push(`${prefix}: invalid skill directory name "${n}"`);
      }
    });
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

  return errors;
}

export function cleanProjectSpec(spec: ProjectSpec): ProjectSpec {
  const out: ProjectSpec = {};
  if (spec.displayName?.trim()) out.displayName = spec.displayName.trim();
  if (spec.description?.trim()) out.description = spec.description.trim();

  if (spec.repos && spec.repos.length > 0) {
    out.repos = spec.repos.map((r) => ({
      name: r.name.trim(),
      ...(r.description?.trim() ? { description: r.description.trim() } : {}),
      git: {
        repository: r.git.repository.trim(),
        ...(r.git.ref?.trim() ? { ref: r.git.ref.trim() } : {}),
        ...(r.git.path?.trim() ? { path: r.git.path.trim() } : {}),
        ...(r.git.depth !== undefined ? { depth: r.git.depth } : {}),
        ...(r.git.recurseSubmodules ? { recurseSubmodules: true } : {}),
        ...(r.git.secretRef?.name?.trim() ? { secretRef: { name: r.git.secretRef.name.trim() } } : {}),
        ...(r.git.sync && (r.git.sync.enabled || r.git.sync.interval?.trim() || r.git.sync.policy)
          ? {
              sync: {
                enabled: Boolean(r.git.sync.enabled),
                ...(r.git.sync.interval?.trim() ? { interval: r.git.sync.interval.trim() } : {}),
                ...(r.git.sync.policy ? { policy: r.git.sync.policy } : {}),
              },
            }
          : {}),
      },
    }));
  }

  if (spec.contexts && spec.contexts.length > 0) {
    out.contexts = spec.contexts.map((c) => {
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
        };
      }
      if (c.type === 'Runtime') item.runtime = {};
      if (c.type === 'URL' && c.url) {
        item.url = {
          source: c.url.source.trim(),
          ...(c.url.secretRef?.name?.trim() ? { secretRef: { name: c.url.secretRef.name.trim() } } : {}),
          ...(c.url.insecureSkipTLSVerify ? { insecureSkipTLSVerify: true } : {}),
          ...(c.url.timeout !== undefined ? { timeout: c.url.timeout } : {}),
          ...(c.url.headers && Object.keys(c.url.headers).length > 0 ? { headers: c.url.headers } : {}),
        };
      }
      return item;
    });
  }

  if (spec.skills && spec.skills.length > 0) {
    out.skills = spec.skills.map((s) => ({
      name: s.name.trim(),
      git: {
        repository: s.git?.repository?.trim() || '',
        ...(s.git?.ref?.trim() ? { ref: s.git.ref.trim() } : {}),
        ...(s.git?.path?.trim() ? { path: s.git.path.trim() } : {}),
        ...(s.git?.names && s.git.names.length > 0 ? { names: s.git.names } : {}),
        ...(s.git?.depth !== undefined ? { depth: s.git.depth } : {}),
        ...(s.git?.recurseSubmodules ? { recurseSubmodules: true } : {}),
        ...(s.git?.secretRef?.name?.trim() ? { secretRef: { name: s.git.secretRef.name.trim() } } : {}),
      },
    }));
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
      ...(c.mountPath?.trim() ? { mountPath: c.mountPath.trim() } : {}),
      ...(c.env?.trim() ? { env: c.env.trim() } : {}),
      ...(c.fileMode !== undefined ? { fileMode: c.fileMode } : {}),
    }));
  }

  if (spec.externalSecrets && spec.externalSecrets.length > 0) {
    out.externalSecrets = spec.externalSecrets.map((es) => ({
      name: es.name.trim(),
      storeRef: {
        name: es.storeRef.name.trim(),
        kind: es.storeRef.kind || 'ClusterSecretStore',
      },
      ...(es.refreshInterval?.trim() ? { refreshInterval: es.refreshInterval.trim() } : {}),
      ...(es.data && es.data.length > 0 ? { data: es.data } : {}),
      ...(es.dataFrom && es.dataFrom.length > 0 ? { dataFrom: es.dataFrom } : {}),
    }));
  }

  if (spec.hindsight && (spec.hindsight.bank?.trim() || spec.hindsight.turnSync !== undefined)) {
    out.hindsight = {
      ...(spec.hindsight.bank?.trim() ? { bank: spec.hindsight.bank.trim() } : {}),
      ...(spec.hindsight.turnSync !== undefined ? { turnSync: spec.hindsight.turnSync } : {}),
    };
  }

  return out;
}

interface ProjectSpecFormProps {
  value: ProjectSpec;
  onChange: (next: ProjectSpec) => void;
  showDisplayName?: boolean;
}

export const ProjectSpecForm: React.FC<ProjectSpecFormProps> = ({
  value,
  onChange,
  showDisplayName = true,
}) => {
  const repos = value.repos || [];
  const contexts = value.contexts || [];
  const skills = value.skills || [];
  const plugins = value.plugins || [];
  const credentials = value.credentials || [];
  const externalSecrets = value.externalSecrets || [];

  const updateRepo = (idx: number, patch: Partial<ProjectRepoSpec>) => {
    const next = repos.map((r, i) => (i === idx ? { ...r, ...patch } : r));
    onChange({ ...value, repos: next });
  };

  const updateContext = (idx: number, patch: Partial<ProjectContextSpec>) => {
    const next = contexts.map((c, i) => (i === idx ? { ...c, ...patch } : c));
    onChange({ ...value, contexts: next });
  };

  const updateSkill = (idx: number, patch: Partial<ProjectSkillSpec>) => {
    const next = skills.map((s, i) => (i === idx ? { ...s, ...patch } : s));
    onChange({ ...value, skills: next });
  };

  const updatePlugin = (idx: number, patch: Partial<ProjectPluginSpec>) => {
    const next = plugins.map((p, i) => (i === idx ? { ...p, ...patch } : p));
    onChange({ ...value, plugins: next });
  };

  const updateCredential = (idx: number, patch: Partial<ProjectCredentialSpec>) => {
    const next = credentials.map((c, i) => (i === idx ? { ...c, ...patch } : c));
    onChange({ ...value, credentials: next });
  };

  const updateExternalSecret = (idx: number, patch: Partial<ProjectExternalSecretSpec>) => {
    const next = externalSecrets.map((es, i) => (i === idx ? { ...es, ...patch } : es));
    onChange({ ...value, externalSecrets: next });
  };

  return (
    <div className="space-y-6">
      {/* General */}
      {showDisplayName && (
        <div>
          <label htmlFor="project-displayName" className={labelClass}>
            Display Name
          </label>
          <input
            type="text"
            id="project-displayName"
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
          value={value.description || ''}
          onChange={(e) => onChange({ ...value, description: e.target.value })}
          rows={3}
          placeholder="What is this project for?"
          className={inputClass}
        />
      </div>

      {/* Repositories */}
      <CollapsibleSection
        title={`Repositories (${repos.length})`}
        defaultOpen={repos.length > 0}
      >
        <div className="space-y-4">
          {repos.map((repo, idx) => (
            <div key={idx} className={subCardClass}>
              <div className="flex items-center justify-between">
                <span className="text-xs font-display font-semibold text-stone-600 dark:text-stone-300">
                  Repository #{idx + 1}
                </span>
                <button
                  type="button"
                  onClick={() => onChange({ ...value, repos: repos.filter((_, i) => i !== idx) })}
                  className="text-xs text-rose-600 dark:text-rose-400 hover:underline"
                >
                  Remove
                </button>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label className={labelClass}>Name *</label>
                  <input
                    type="text"
                    value={repo.name}
                    onChange={(e) => updateRepo(idx, { name: e.target.value.toLowerCase() })}
                    placeholder="app"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Description</label>
                  <input
                    type="text"
                    value={repo.description || ''}
                    onChange={(e) => updateRepo(idx, { description: e.target.value })}
                    placeholder="Main application repository"
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label className={labelClass}>Repository URL *</label>
                  <input
                    type="text"
                    value={repo.git?.repository || ''}
                    onChange={(e) =>
                      updateRepo(idx, { git: { ...repo.git, repository: e.target.value } })
                    }
                    placeholder="https://example.org/org/repo.git"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Git Ref</label>
                  <input
                    type="text"
                    value={repo.git?.ref || ''}
                    onChange={(e) =>
                      updateRepo(idx, { git: { ...repo.git, ref: e.target.value } })
                    }
                    placeholder="main"
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label className={labelClass}>Subdirectory Path</label>
                  <input
                    type="text"
                    value={repo.git?.path || ''}
                    onChange={(e) =>
                      updateRepo(idx, { git: { ...repo.git, path: e.target.value } })
                    }
                    placeholder="Optional path"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Clone Depth</label>
                  <input
                    type="number"
                    min={0}
                    value={repo.git?.depth ?? ''}
                    onChange={(e) =>
                      updateRepo(idx, {
                        git: {
                          ...repo.git,
                          depth: e.target.value === '' ? undefined : Number(e.target.value),
                        },
                      })
                    }
                    placeholder="1"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Credentials Secret</label>
                  <input
                    type="text"
                    value={repo.git?.secretRef?.name || ''}
                    onChange={(e) =>
                      updateRepo(idx, {
                        git: {
                          ...repo.git,
                          secretRef: e.target.value ? { name: e.target.value } : undefined,
                        },
                      })
                    }
                    placeholder="git-credentials"
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 items-center">
                <Checkbox
                  id={`repo-submodules-${idx}`}
                  checked={Boolean(repo.git?.recurseSubmodules)}
                  onChange={(checked) =>
                    updateRepo(idx, { git: { ...repo.git, recurseSubmodules: checked } })
                  }
                  label="Recurse submodules"
                />
                <Checkbox
                  id={`repo-sync-${idx}`}
                  checked={Boolean(repo.git?.sync?.enabled)}
                  onChange={(checked) =>
                    updateRepo(idx, {
                      git: {
                        ...repo.git,
                        sync: { ...repo.git?.sync, enabled: checked },
                      },
                    })
                  }
                  label="Enable periodic sync"
                />
                {repo.git?.sync?.enabled && (
                  <div>
                    <label className={labelClass}>Sync Interval</label>
                    <input
                      type="text"
                      value={repo.git?.sync?.interval || ''}
                      onChange={(e) =>
                        updateRepo(idx, {
                          git: {
                            ...repo.git,
                            sync: { ...repo.git?.sync, enabled: true, interval: e.target.value },
                          },
                        })
                      }
                      placeholder="5m"
                      className={inputClass}
                    />
                  </div>
                )}
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({
                ...value,
                repos: [...repos, { name: '', git: { repository: '', ref: 'main' } }],
              })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 dark:text-primary-300 bg-primary-50 dark:bg-primary-900/30 rounded-lg hover:bg-primary-100 dark:hover:bg-primary-900/50 transition-colors"
          >
            + Add Repository
          </button>
        </div>
      </CollapsibleSection>

      {/* Contexts */}
      <CollapsibleSection
        title={`Contexts (${contexts.length})`}
        defaultOpen={contexts.length > 0}
      >
        <div className="space-y-4">
          {contexts.map((ctx, idx) => (
            <div key={idx} className={subCardClass}>
              <div className="flex items-center justify-between">
                <span className="text-xs font-display font-semibold text-stone-600 dark:text-stone-300">
                  Context #{idx + 1}
                </span>
                <button
                  type="button"
                  onClick={() =>
                    onChange({ ...value, contexts: contexts.filter((_, i) => i !== idx) })
                  }
                  className="text-xs text-rose-600 dark:text-rose-400 hover:underline"
                >
                  Remove
                </button>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label className={labelClass}>Type *</label>
                  <Select
                    id={`ctx-type-${idx}`}
                    value={ctx.type}
                    onChange={(nextType) =>
                      updateContext(idx, {
                        type: nextType as ProjectContextSpec['type'],
                      })
                    }
                    options={[
                      { value: 'Text', label: 'Text' },
                      { value: 'ConfigMap', label: 'ConfigMap' },
                      { value: 'Git', label: 'Git' },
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
                    onChange={(e) => updateContext(idx, { name: e.target.value })}
                    placeholder="guidelines"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>
                    Mount Path {ctx.type === 'Git' ? '*' : ''}
                  </label>
                  <input
                    type="text"
                    value={ctx.mountPath || ''}
                    onChange={(e) => updateContext(idx, { mountPath: e.target.value })}
                    placeholder="docs/guide.md"
                    className={inputClass}
                  />
                </div>
              </div>

              {ctx.type === 'Text' && (
                <div>
                  <label className={labelClass}>Text Content *</label>
                  <textarea
                    rows={3}
                    value={ctx.text || ''}
                    onChange={(e) => updateContext(idx, { text: e.target.value })}
                    placeholder="Context instructions..."
                    className={inputClass}
                  />
                </div>
              )}

              {ctx.type === 'ConfigMap' && (
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 items-center">
                  <div>
                    <label className={labelClass}>ConfigMap Name *</label>
                    <input
                      type="text"
                      value={ctx.configMap?.name || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          configMap: { ...ctx.configMap, name: e.target.value },
                        })
                      }
                      placeholder="project-config"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Key</label>
                    <input
                      type="text"
                      value={ctx.configMap?.key || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          configMap: {
                            name: ctx.configMap?.name || '',
                            ...ctx.configMap,
                            key: e.target.value,
                          },
                        })
                      }
                      placeholder="Optional single key"
                      className={inputClass}
                    />
                  </div>
                  <Checkbox
                    id={`ctx-cm-opt-${idx}`}
                    checked={Boolean(ctx.configMap?.optional)}
                    onChange={(checked) =>
                      updateContext(idx, {
                        configMap: {
                          name: ctx.configMap?.name || '',
                          ...ctx.configMap,
                          optional: checked,
                        },
                      })
                    }
                    label="Optional"
                  />
                </div>
              )}

              {ctx.type === 'Git' && (
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                  <div>
                    <label className={labelClass}>Repository URL *</label>
                    <input
                      type="text"
                      value={ctx.git?.repository || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          git: { ...ctx.git, repository: e.target.value },
                        })
                      }
                      placeholder="https://example.org/org/docs.git"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Git Ref</label>
                    <input
                      type="text"
                      value={ctx.git?.ref || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          git: { repository: ctx.git?.repository || '', ...ctx.git, ref: e.target.value },
                        })
                      }
                      placeholder="HEAD"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Secret Name</label>
                    <input
                      type="text"
                      value={ctx.git?.secretRef?.name || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          git: {
                            repository: ctx.git?.repository || '',
                            ...ctx.git,
                            secretRef: e.target.value ? { name: e.target.value } : undefined,
                          },
                        })
                      }
                      placeholder="git-secret"
                      className={inputClass}
                    />
                  </div>
                </div>
              )}

              {ctx.type === 'URL' && (
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 items-center">
                  <div>
                    <label className={labelClass}>Source URL *</label>
                    <input
                      type="text"
                      value={ctx.url?.source || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          url: { ...ctx.url, source: e.target.value },
                        })
                      }
                      placeholder="https://example.org/openapi.yaml"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Auth Secret</label>
                    <input
                      type="text"
                      value={ctx.url?.secretRef?.name || ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          url: {
                            source: ctx.url?.source || '',
                            ...ctx.url,
                            secretRef: e.target.value ? { name: e.target.value } : undefined,
                          },
                        })
                      }
                      placeholder="Optional secret"
                      className={inputClass}
                    />
                  </div>
                  <div>
                    <label className={labelClass}>Timeout (s)</label>
                    <input
                      type="number"
                      min={1}
                      value={ctx.url?.timeout ?? ''}
                      onChange={(e) =>
                        updateContext(idx, {
                          url: {
                            source: ctx.url?.source || '',
                            ...ctx.url,
                            timeout: e.target.value === '' ? undefined : Number(e.target.value),
                          },
                        })
                      }
                      placeholder="30"
                      className={inputClass}
                    />
                  </div>
                </div>
              )}
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({
                ...value,
                contexts: [...contexts, { type: 'Text', text: '' }],
              })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 dark:text-primary-300 bg-primary-50 dark:bg-primary-900/30 rounded-lg hover:bg-primary-100 dark:hover:bg-primary-900/50 transition-colors"
          >
            + Add Context
          </button>
        </div>
      </CollapsibleSection>

      {/* Skills */}
      <CollapsibleSection title={`Skills (${skills.length})`} defaultOpen={skills.length > 0}>
        <div className="space-y-4">
          {skills.map((skill, idx) => (
            <div key={idx} className={subCardClass}>
              <div className="flex items-center justify-between">
                <span className="text-xs font-display font-semibold text-stone-600 dark:text-stone-300">
                  Skill Source #{idx + 1}
                </span>
                <button
                  type="button"
                  onClick={() => onChange({ ...value, skills: skills.filter((_, i) => i !== idx) })}
                  className="text-xs text-rose-600 dark:text-rose-400 hover:underline"
                >
                  Remove
                </button>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label className={labelClass}>Name *</label>
                  <input
                    type="text"
                    value={skill.name}
                    onChange={(e) => updateSkill(idx, { name: e.target.value.toLowerCase() })}
                    placeholder="team-skills"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Repository URL *</label>
                  <input
                    type="text"
                    value={skill.git?.repository || ''}
                    onChange={(e) =>
                      updateSkill(idx, { git: { ...skill.git, repository: e.target.value } })
                    }
                    placeholder="https://example.org/org/skills.git"
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label className={labelClass}>Git Ref</label>
                  <input
                    type="text"
                    value={skill.git?.ref || ''}
                    onChange={(e) =>
                      updateSkill(idx, {
                        git: { repository: skill.git?.repository || '', ...skill.git, ref: e.target.value },
                      })
                    }
                    placeholder="main"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Base Path</label>
                  <input
                    type="text"
                    value={skill.git?.path || ''}
                    onChange={(e) =>
                      updateSkill(idx, {
                        git: { repository: skill.git?.repository || '', ...skill.git, path: e.target.value },
                      })
                    }
                    placeholder="skills/"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Secret Name</label>
                  <input
                    type="text"
                    value={skill.git?.secretRef?.name || ''}
                    onChange={(e) =>
                      updateSkill(idx, {
                        git: {
                          repository: skill.git?.repository || '',
                          ...skill.git,
                          secretRef: e.target.value ? { name: e.target.value } : undefined,
                        },
                      })
                    }
                    placeholder="git-secret"
                    className={inputClass}
                  />
                </div>
              </div>
              <div>
                <label className={labelClass}>Skill Names (comma-separated, optional)</label>
                <input
                  type="text"
                  value={(skill.git?.names || []).join(', ')}
                  onChange={(e) => {
                    const parsed = e.target.value
                      .split(',')
                      .map((s) => s.trim())
                      .filter(Boolean);
                    updateSkill(idx, {
                      git: {
                        repository: skill.git?.repository || '',
                        ...skill.git,
                        names: parsed.length > 0 ? parsed : undefined,
                      },
                    });
                  }}
                  placeholder="frontend-design, testing"
                  className={inputClass}
                />
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({
                ...value,
                skills: [...skills, { name: '', git: { repository: '', ref: 'main' } }],
              })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 dark:text-primary-300 bg-primary-50 dark:bg-primary-900/30 rounded-lg hover:bg-primary-100 dark:hover:bg-primary-900/50 transition-colors"
          >
            + Add Skill
          </button>
        </div>
      </CollapsibleSection>

      {/* Plugins */}
      <CollapsibleSection title={`Plugins (${plugins.length})`} defaultOpen={plugins.length > 0}>
        <div className="space-y-4">
          {plugins.map((plugin, idx) => (
            <div key={idx} className={subCardClass}>
              <div className="flex items-center justify-between">
                <span className="text-xs font-display font-semibold text-stone-600 dark:text-stone-300">
                  Plugin #{idx + 1}
                </span>
                <button
                  type="button"
                  onClick={() =>
                    onChange({ ...value, plugins: plugins.filter((_, i) => i !== idx) })
                  }
                  className="text-xs text-rose-600 dark:text-rose-400 hover:underline"
                >
                  Remove
                </button>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label className={labelClass}>Package Name *</label>
                  <input
                    type="text"
                    value={plugin.name}
                    onChange={(e) => updatePlugin(idx, { name: e.target.value })}
                    placeholder="my-plugin@1.0.0"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Target</label>
                  <Select
                    id={`plugin-target-${idx}`}
                    value={plugin.target || 'server'}
                    onChange={(t) => updatePlugin(idx, { target: t as 'server' | 'tui' })}
                    options={[
                      { value: 'server', label: 'server' },
                      { value: 'tui', label: 'tui' },
                    ]}
                  />
                </div>
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({ ...value, plugins: [...plugins, { name: '', target: 'server' }] })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 dark:text-primary-300 bg-primary-50 dark:bg-primary-900/30 rounded-lg hover:bg-primary-100 dark:hover:bg-primary-900/50 transition-colors"
          >
            + Add Plugin
          </button>
        </div>
      </CollapsibleSection>

      {/* Credentials */}
      <CollapsibleSection
        title={`Credentials (${credentials.length})`}
        defaultOpen={credentials.length > 0}
      >
        <div className="space-y-4">
          {credentials.map((cred, idx) => (
            <div key={idx} className={subCardClass}>
              <div className="flex items-center justify-between">
                <span className="text-xs font-display font-semibold text-stone-600 dark:text-stone-300">
                  Credential #{idx + 1}
                </span>
                <button
                  type="button"
                  onClick={() =>
                    onChange({ ...value, credentials: credentials.filter((_, i) => i !== idx) })
                  }
                  className="text-xs text-rose-600 dark:text-rose-400 hover:underline"
                >
                  Remove
                </button>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                <div>
                  <label className={labelClass}>Name *</label>
                  <input
                    type="text"
                    value={cred.name}
                    onChange={(e) => updateCredential(idx, { name: e.target.value })}
                    placeholder="api-token"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Secret Name *</label>
                  <input
                    type="text"
                    value={cred.secretRef?.name || ''}
                    onChange={(e) =>
                      updateCredential(idx, {
                        secretRef: { ...cred.secretRef, name: e.target.value },
                      })
                    }
                    placeholder="my-secret"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Secret Key</label>
                  <input
                    type="text"
                    value={cred.secretRef?.key || ''}
                    onChange={(e) =>
                      updateCredential(idx, {
                        secretRef: { ...cred.secretRef, key: e.target.value || undefined },
                      })
                    }
                    placeholder="token"
                    className={inputClass}
                  />
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                <div>
                  <label className={labelClass}>Env Variable (requires Secret Key)</label>
                  <input
                    type="text"
                    value={cred.env || ''}
                    onChange={(e) => updateCredential(idx, { env: e.target.value })}
                    placeholder="API_TOKEN"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Mount Path</label>
                  <input
                    type="text"
                    value={cred.mountPath || ''}
                    onChange={(e) => updateCredential(idx, { mountPath: e.target.value })}
                    placeholder="/etc/credentials/token"
                    className={inputClass}
                  />
                </div>
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({
                ...value,
                credentials: [...credentials, { name: '', secretRef: { name: '' } }],
              })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 dark:text-primary-300 bg-primary-50 dark:bg-primary-900/30 rounded-lg hover:bg-primary-100 dark:hover:bg-primary-900/50 transition-colors"
          >
            + Add Credential
          </button>
        </div>
      </CollapsibleSection>

      {/* External Secrets */}
      <CollapsibleSection
        title={`External Secrets (${externalSecrets.length})`}
        defaultOpen={externalSecrets.length > 0}
      >
        <div className="space-y-4">
          {externalSecrets.map((es, idx) => (
            <div key={idx} className={subCardClass}>
              <div className="flex items-center justify-between">
                <span className="text-xs font-display font-semibold text-stone-600 dark:text-stone-300">
                  External Secret #{idx + 1}
                </span>
                <button
                  type="button"
                  onClick={() =>
                    onChange({
                      ...value,
                      externalSecrets: externalSecrets.filter((_, i) => i !== idx),
                    })
                  }
                  className="text-xs text-rose-600 dark:text-rose-400 hover:underline"
                >
                  Remove
                </button>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
                <div>
                  <label className={labelClass}>Name *</label>
                  <input
                    type="text"
                    value={es.name}
                    onChange={(e) => updateExternalSecret(idx, { name: e.target.value.toLowerCase() })}
                    placeholder="app-creds"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Store Name *</label>
                  <input
                    type="text"
                    value={es.storeRef?.name || ''}
                    onChange={(e) =>
                      updateExternalSecret(idx, {
                        storeRef: { ...es.storeRef, name: e.target.value },
                      })
                    }
                    placeholder="openbao"
                    className={inputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Store Kind</label>
                  <Select
                    id={`es-kind-${idx}`}
                    value={es.storeRef?.kind || 'ClusterSecretStore'}
                    onChange={(k) =>
                      updateExternalSecret(idx, {
                        storeRef: {
                          ...es.storeRef,
                          kind: k as 'SecretStore' | 'ClusterSecretStore',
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
                  <label className={labelClass}>Refresh Interval</label>
                  <input
                    type="text"
                    value={es.refreshInterval || ''}
                    onChange={(e) =>
                      updateExternalSecret(idx, { refreshInterval: e.target.value })
                    }
                    placeholder="1h"
                    className={inputClass}
                  />
                </div>
              </div>

              {/* Data mappings */}
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <span className={labelClass}>Data Mappings</span>
                  <button
                    type="button"
                    onClick={() =>
                      updateExternalSecret(idx, {
                        data: [...(es.data || []), { secretKey: '', key: '' }],
                      })
                    }
                    className="text-xs text-primary-600 dark:text-primary-400 hover:underline"
                  >
                    + Add Mapping
                  </button>
                </div>
                {(es.data || []).map((d, di) => (
                  <div key={di} className="grid grid-cols-1 sm:grid-cols-4 gap-2 items-center">
                    <input
                      type="text"
                      value={d.secretKey}
                      onChange={(e) => {
                        const nextData = (es.data || []).map((item, j) =>
                          j === di ? { ...item, secretKey: e.target.value } : item
                        );
                        updateExternalSecret(idx, { data: nextData });
                      }}
                      placeholder="Secret key *"
                      className={inputClass}
                    />
                    <input
                      type="text"
                      value={d.key}
                      onChange={(e) => {
                        const nextData = (es.data || []).map((item, j) =>
                          j === di ? { ...item, key: e.target.value } : item
                        );
                        updateExternalSecret(idx, { data: nextData });
                      }}
                      placeholder="Store path *"
                      className={inputClass}
                    />
                    <input
                      type="text"
                      value={d.property || ''}
                      onChange={(e) => {
                        const nextData = (es.data || []).map((item, j) =>
                          j === di ? { ...item, property: e.target.value } : item
                        );
                        updateExternalSecret(idx, { data: nextData });
                      }}
                      placeholder="Property (optional)"
                      className={inputClass}
                    />
                    <button
                      type="button"
                      onClick={() =>
                        updateExternalSecret(idx, {
                          data: (es.data || []).filter((_, j) => j !== di),
                        })
                      }
                      className="text-xs text-rose-600 dark:text-rose-400 hover:underline text-left"
                    >
                      Remove
                    </button>
                  </div>
                ))}
              </div>

              {/* DataFrom */}
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <span className={labelClass}>Extract All Keys (dataFrom)</span>
                  <button
                    type="button"
                    onClick={() =>
                      updateExternalSecret(idx, {
                        dataFrom: [...(es.dataFrom || []), { key: '' }],
                      })
                    }
                    className="text-xs text-primary-600 dark:text-primary-400 hover:underline"
                  >
                    + Add Extract
                  </button>
                </div>
                {(es.dataFrom || []).map((df, dfi) => (
                  <div key={dfi} className="flex items-center gap-2">
                    <input
                      type="text"
                      value={df.key}
                      onChange={(e) => {
                        const nextDF = (es.dataFrom || []).map((item, j) =>
                          j === dfi ? { key: e.target.value } : item
                        );
                        updateExternalSecret(idx, { dataFrom: nextDF });
                      }}
                      placeholder="Store path *"
                      className={inputClass}
                    />
                    <button
                      type="button"
                      onClick={() =>
                        updateExternalSecret(idx, {
                          dataFrom: (es.dataFrom || []).filter((_, j) => j !== dfi),
                        })
                      }
                      className="text-xs text-rose-600 dark:text-rose-400 hover:underline shrink-0"
                    >
                      Remove
                    </button>
                  </div>
                ))}
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              onChange({
                ...value,
                externalSecrets: [
                  ...externalSecrets,
                  {
                    name: '',
                    storeRef: { name: '', kind: 'ClusterSecretStore' },
                    data: [{ secretKey: '', key: '' }],
                  },
                ],
              })
            }
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 dark:text-primary-300 bg-primary-50 dark:bg-primary-900/30 rounded-lg hover:bg-primary-100 dark:hover:bg-primary-900/50 transition-colors"
          >
            + Add External Secret
          </button>
        </div>
      </CollapsibleSection>

      {/* Hindsight */}
      <CollapsibleSection
        title="Hindsight Memory"
        defaultOpen={Boolean(value.hindsight?.bank || value.hindsight?.turnSync)}
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-center">
          <div>
            <label htmlFor="project-hindsight-bank" className={labelClass}>
              Memory Bank
            </label>
            <input
              type="text"
              id="project-hindsight-bank"
              maxLength={64}
              value={value.hindsight?.bank || ''}
              onChange={(e) =>
                onChange({
                  ...value,
                  hindsight: { ...value.hindsight, bank: e.target.value },
                })
              }
              placeholder="project-bank"
              className={inputClass}
            />
          </div>
          <div className="pt-4">
            <Checkbox
              id="project-hindsight-turnsync"
              checked={Boolean(value.hindsight?.turnSync)}
              onChange={(checked) =>
                onChange({
                  ...value,
                  hindsight: { ...value.hindsight, turnSync: checked },
                })
              }
              label="Enable per-turn recall/retain"
            />
          </div>
        </div>
      </CollapsibleSection>
    </div>
  );
};

export default ProjectSpecForm;
