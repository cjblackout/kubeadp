import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  Registry,
  RegistryImageSpec,
  RegistryPluginSpec,
  RegistryRawSpec,
  RegistrySkillSpec,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';
import { specPatch, text } from '../forms/spec';

export interface RegistryFormProps {
  mode: 'create' | 'edit';
  initial?: Registry;
  namespace?: string;
  onSuccess: (reg: Registry) => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-stone-50 text-sm text-stone-500 font-mono cursor-not-allowed';

// Comma-separated text <-> string list, dropping blanks.
const csv = (value: string): string[] =>
  value
    .split(',')
    .map((v) => v.trim())
    .filter(Boolean);

// "ENV, OTHER: description" -> [{env, description?}]. The first ":" in each item
// splits the env name from its optional description.
const parseCreds = (value: string): Array<{ env: string; description?: string }> =>
  value
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean)
    .map((p) => {
      const idx = p.indexOf(':');
      if (idx === -1) return { env: p };
      return { env: p.slice(0, idx).trim(), description: p.slice(idx + 1).trim() || undefined };
    });

const joinCreds = (items: Array<{ env: string; description?: string }>): string =>
  items.map((c) => (c.description ? `${c.env}: ${c.description}` : c.env)).join(', ');

// Image/skill/plugin rows are stored in display form; buildSpec maps them back
// to the CRD spec, omitting blank optional fields so an unchanged save is a no-op.
interface ImageRow {
  name: string;
  image: string;
  secretName: string;
  description: string;
  category: string;
  tags: string;
  tools: string;
  baseImage: string;
  maintainer: string;
}
interface SkillRow {
  name: string;
  repository: string;
  ref: string;
  path: string;
  names: string;
  depth: string;
  recurseSubmodules: boolean;
  secretName: string;
  description: string;
  tags: string;
  creds: string;
}
interface PluginRow {
  name: string;
  package: string;
  target: string;
  description: string;
  tags: string;
  creds: string;
}

const seedImage = (i: RegistryImageSpec): ImageRow => ({
  name: i.name,
  image: i.image,
  secretName: i.secretRef?.name || '',
  description: i.metadata?.description || '',
  category: i.metadata?.category || '',
  tags: (i.metadata?.tags || []).join(', '),
  tools: (i.metadata?.tools || []).join(', '),
  baseImage: i.metadata?.baseImage || '',
  maintainer: i.metadata?.maintainer || '',
});
const seedSkill = (s: RegistrySkillSpec): SkillRow => ({
  name: s.name,
  repository: s.git?.repository || '',
  ref: s.git?.ref || '',
  path: s.git?.path || '',
  names: (s.git?.names || []).join(', '),
  depth: s.git?.depth !== undefined ? String(s.git.depth) : '',
  recurseSubmodules: Boolean(s.git?.recurseSubmodules),
  secretName: s.git?.secretRef?.name || '',
  description: s.metadata?.description || '',
  tags: (s.metadata?.tags || []).join(', '),
  creds: joinCreds(s.metadata?.requiredCredentials || []),
});
const seedPlugin = (p: RegistryPluginSpec): PluginRow => ({
  name: p.name,
  package: p.plugin.name,
  target: p.plugin.target || 'server',
  description: p.metadata?.description || '',
  tags: (p.metadata?.tags || []).join(', '),
  creds: joinCreds(p.metadata?.requiredCredentials || []),
});

export default function RegistryForm({
  mode,
  initial,
  namespace: propNamespace,
  onSuccess,
  onCancel,
}: RegistryFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';
  const stored = useMemo<RegistryRawSpec>(() => (initial?.rawSpec ?? {}), [initial]);

  const [selectedNamespace, setSelectedNamespace] = useState(
    initial?.namespace || propNamespace || (isAllNamespaces ? 'default' : globalNamespace || 'default'),
  );
  const [name, setName] = useState(initial?.name || '');
  const [checkInterval, setCheckInterval] = useState(stored.checkInterval || '');
  const [npmRegistryURL, setNpmRegistryURL] = useState(stored.npmRegistryURL || '');
  const [images, setImages] = useState<ImageRow[]>(() => (stored.images || []).map(seedImage));
  const [skills, setSkills] = useState<SkillRow[]>(() => (stored.skills || []).map(seedSkill));
  const [plugins, setPlugins] = useState<PluginRow[]>(() => (stored.plugins || []).map(seedPlugin));
  const [showValidation, setShowValidation] = useState(false);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit && isAllNamespaces,
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);

  // Rebuild the CRD spec from the form. Blank optional fields are omitted so the
  // result matches what was stored when the user changes nothing, which is what
  // makes an unchanged save an empty PATCH.
  const storedImages = stored.images || [];
  const storedSkills = stored.skills || [];
  const storedPlugins = stored.plugins || [];
  const buildSpec = (): RegistryRawSpec => {
    const spec: RegistryRawSpec = { ...stored };
    const ci = text(checkInterval);
    if (ci) spec.checkInterval = ci;
    else delete spec.checkInterval;
    const npm = text(npmRegistryURL);
    if (npm) spec.npmRegistryURL = npm;
    else delete spec.npmRegistryURL;

    const builtImages = images
      .filter((i) => i.name.trim() && i.image.trim())
      .map((i) => {
        const meta: Record<string, unknown> = {};
        const d = text(i.description);
        if (d) meta.description = d;
        const c = text(i.category);
        if (c) meta.category = c;
        const tags = csv(i.tags);
        if (tags.length) meta.tags = tags;
        const tools = csv(i.tools);
        if (tools.length) meta.tools = tools;
        const b = text(i.baseImage);
        if (b) meta.baseImage = b;
        const m = text(i.maintainer);
        if (m) meta.maintainer = m;
        return {
          name: i.name.trim(),
          image: i.image.trim(),
          ...(text(i.secretName) ? { secretRef: { name: i.secretName.trim() } } : {}),
          ...(Object.keys(meta).length ? { metadata: meta } : {}),
        };
      });
    if (builtImages.length || 'images' in stored) spec.images = builtImages;
    else delete spec.images;

    const builtSkills: RegistrySkillSpec[] = skills
      .filter((s) => s.name.trim())
      .map((s) => {
        const git: NonNullable<RegistrySkillSpec['git']> = { repository: s.repository.trim() };
        const r = text(s.ref);
        if (r) git.ref = r;
        const p = text(s.path);
        if (p) git.path = p;
        const names = csv(s.names);
        if (names.length) git.names = names;
        if (s.depth.trim() !== '') git.depth = Number(s.depth);
        if (s.recurseSubmodules) git.recurseSubmodules = true;
        const sec = text(s.secretName);
        if (sec) git.secretRef = { name: sec };
        const meta: NonNullable<RegistrySkillSpec['metadata']> = {};
        const d = text(s.description);
        if (d) meta.description = d;
        const tags = csv(s.tags);
        if (tags.length) meta.tags = tags;
        const creds = parseCreds(s.creds);
        if (creds.length) meta.requiredCredentials = creds;
        return {
          name: s.name.trim(),
          git,
          ...(Object.keys(meta).length ? { metadata: meta } : {}),
        };
      });
    if (builtSkills.length || 'skills' in stored) spec.skills = builtSkills;
    else delete spec.skills;

    const builtPlugins: RegistryPluginSpec[] = plugins
      .filter((p) => p.name.trim() && p.package.trim())
      .map((p, idx) => {
        const meta: NonNullable<RegistryPluginSpec['metadata']> = {};
        const d = text(p.description);
        if (d) meta.description = d;
        const tags = csv(p.tags);
        if (tags.length) meta.tags = tags;
        const creds = parseCreds(p.creds);
        if (creds.length) meta.requiredCredentials = creds;
        // Match the stored entry by name (then position) to carry the fields the
        // form does not show: target (when it was not defaulted) and options
        // (runtime config the catalog ignores).
        const storedPlugin = storedPlugins.find((sp) => sp.name === p.name.trim()) ?? storedPlugins[idx];
        const plugin: NonNullable<RegistryPluginSpec['plugin']> = { name: p.package.trim() };
        if (storedPlugin?.plugin.target !== undefined) plugin.target = p.target;
        if (storedPlugin?.plugin.options !== undefined) plugin.options = storedPlugin.plugin.options;
        return {
          name: p.name.trim(),
          plugin,
          ...(Object.keys(meta).length ? { metadata: meta } : {}),
        };
      });
    if (builtPlugins.length || 'plugins' in stored) spec.plugins = builtPlugins;
    else delete spec.plugins;

    return spec;
  };

  const [original] = useState(() => buildSpec());
  const patch = useMemo(() => specPatch(original, buildSpec()), [buildSpec]);

  const mutation = useMutation({
    mutationFn: () =>
      isEdit && initial
        ? api.patchRegistry(initial.namespace, initial.name, {
            generation: initial.generation,
            spec: patch,
          })
        : api.createRegistry(selectedNamespace, { name: name.trim(), ...buildSpec() }),
    onSuccess: (reg) => {
      queryClient.invalidateQueries({ queryKey: ['registries'] });
      queryClient.invalidateQueries({ queryKey: ['registry', reg.namespace, reg.name] });
      addToast(
        isEdit
          ? `Registry "${reg.name}" updated successfully`
          : `Registry "${reg.name}" created successfully`,
        'success',
      );
      onSuccess(reg);
    },
    onError: (err: Error) => {
      addToast(`Failed to ${isEdit ? 'update' : 'create'} registry: ${err.message}`, 'error');
    },
  });

  const errors = useMemo(() => {
    const e: Record<string, string> = {};
    if (!isEdit && !selectedNamespace) e.namespace = 'Namespace is required';
    if (!isEdit && !name.trim()) e.name = 'Registry name is required';
    images.forEach((i, idx) => {
      if ((i.name.trim() && !i.image.trim()) || (!i.name.trim() && i.image.trim()))
        e[`image-${idx}`] = 'Image needs both a name and a reference';
    });
    skills.forEach((s, idx) => {
      if (s.name.trim() && !s.repository.trim())
        e[`skill-${idx}`] = 'Skill needs a repository URL';
    });
    plugins.forEach((p, idx) => {
      if ((p.name.trim() && !p.package.trim()) || (!p.name.trim() && p.package.trim()))
        e[`plugin-${idx}`] = 'Plugin needs both a name and a package';
    });
    return e;
  }, [isEdit, selectedNamespace, name, images, skills, plugins]);

  const changes = useMemo(
    () => (isEdit ? Object.keys(patch).map((k) => `${k} updated`) : []),
    [isEdit, patch],
  );

  const isDirty = isEdit
    ? changes.length > 0
    : Boolean(name || images.length > 0 || skills.length > 0 || plugins.length || checkInterval || npmRegistryURL);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    mutation.mutate();
  };

  const validationSummary = showValidation ? Object.values(errors) : [];

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity',
      description: 'Registry name and namespace.',
      hasError: showValidation && Boolean(errors.name || errors.namespace),
      render: () => (
        <div className="space-y-4">
          {!isEdit && (
            <div className="max-w-md">
              <label htmlFor="namespace" className={labelClass}>
                Namespace *
              </label>
              <Select
                id="namespace"
                value={selectedNamespace}
                onChange={setSelectedNamespace}
                options={Array.from(new Set([...namespaces, selectedNamespace || 'default']))
                  .sort()
                  .map((ns) => ({ value: ns, label: ns }))}
                placeholder="Select namespace..."
                required
              />
            </div>
          )}

          <div className="max-w-md">
            <label htmlFor="name" className={labelClass}>
              Name {!isEdit && '*'}
            </label>
            {isEdit ? (
              <>
                <input type="text" id="name" value={name} readOnly disabled className={readOnlyClass} />
                <p className="mt-1 text-xs text-stone-400">
                  Immutable after creation.
                </p>
              </>
            ) : (
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => {
                  const sanitized = e.target.value
                    .toLowerCase()
                    .replace(/\s+/g, '-')
                    .replace(/[^a-z0-9\-.]/g, '');
                  setName(sanitized);
                }}
                required
                placeholder="team-catalog"
                className={inputClass}
              />
            )}
          </div>
        </div>
      ),
    },
    {
      id: 'section-settings',
      title: 'Catalog Settings',
      description: 'How often assets are re-validated and where plugins are resolved from.',
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label className={labelClass}>Check Interval</label>
            <input
              type="text"
              value={checkInterval}
              onChange={(e) => setCheckInterval(e.target.value)}
              placeholder="10m"
              className={monoInputClass}
            />
            <p className="text-xs text-stone-400 mt-1">
              How often the catalog re-checks that assets are available.
            </p>
          </div>
          <div>
            <label className={labelClass}>NPM Registry URL</label>
            <input
              type="text"
              value={npmRegistryURL}
              onChange={(e) => setNpmRegistryURL(e.target.value)}
              placeholder="https://npm.company.com/"
              className={monoInputClass}
            />
            <p className="text-xs text-stone-400 mt-1">
              Private npm registry used to resolve plugin availability.
            </p>
          </div>
        </div>
      ),
    },
    {
      id: 'section-images',
      title: 'Images',
      description: 'Container images available in this registry catalog.',
      badge: images.length > 0 ? <span className="text-xs text-stone-400">{images.length}</span> : undefined,
      render: () => (
        <div className="space-y-3">
          {images.map((img, idx) => (
            <div
              key={idx}
              className="grid grid-cols-1 sm:grid-cols-2 gap-2 p-3 rounded-lg border border-stone-200 bg-stone-50/50"
            >
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={img.name}
                  onChange={(e) =>
                    setImages((prev) => prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)))
                  }
                  placeholder="Image name"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={img.image}
                  onChange={(e) =>
                    setImages((prev) => prev.map((item, i) => (i === idx ? { ...item, image: e.target.value } : item)))
                  }
                  placeholder="ghcr.io/example/kubeadp-agent:latest"
                  className={monoInputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={img.secretName}
                  onChange={(e) =>
                    setImages((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, secretName: e.target.value } : item)),
                    )
                  }
                  placeholder="Registry credential Secret (optional)"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={img.description}
                  onChange={(e) =>
                    setImages((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, description: e.target.value } : item)),
                    )
                  }
                  placeholder="Description (optional)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={img.category}
                  onChange={(e) =>
                    setImages((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, category: e.target.value } : item)),
                    )
                  }
                  placeholder="Category (e.g. backend)"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={img.maintainer}
                  onChange={(e) =>
                    setImages((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, maintainer: e.target.value } : item)),
                    )
                  }
                  placeholder="Maintainer (e.g. team@company.com)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={img.tags}
                  onChange={(e) =>
                    setImages((prev) => prev.map((item, i) => (i === idx ? { ...item, tags: e.target.value } : item)))
                  }
                  placeholder="Tags, comma separated (golang, backend)"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={img.tools}
                  onChange={(e) =>
                    setImages((prev) => prev.map((item, i) => (i === idx ? { ...item, tools: e.target.value } : item)))
                  }
                  placeholder="Tools, comma separated (go, gopls)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={img.baseImage}
                  onChange={(e) =>
                    setImages((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, baseImage: e.target.value } : item)),
                    )
                  }
                  placeholder="Base image (e.g. ubuntu:24.04)"
                  className={monoInputClass}
                />
                <button
                  type="button"
                  onClick={() => setImages((prev) => prev.filter((_, i) => i !== idx))}
                  className="px-2.5 py-1.5 text-xs text-red-600 hover:bg-red-50 dark:hover:bg-red-900/20 rounded-lg"
                >
                  Remove
                </button>
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              setImages((prev) => [
                ...prev,
                {
                  name: '',
                  image: '',
                  secretName: '',
                  description: '',
                  category: '',
                  tags: '',
                  tools: '',
                  baseImage: '',
                  maintainer: '',
                },
              ])
            }
            className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 text-stone-700 hover:bg-stone-50"
          >
            + Add Image
          </button>
        </div>
      ),
    },
    {
      id: 'section-skills',
      title: 'Skills',
      description: 'Git-backed SKILL.md entries in this catalog.',
      badge: skills.length > 0 ? <span className="text-xs text-stone-400">{skills.length}</span> : undefined,
      render: () => (
        <div className="space-y-3">
          {skills.map((skill, idx) => (
            <div
              key={idx}
              className="grid grid-cols-1 sm:grid-cols-2 gap-2 p-3 rounded-lg border border-stone-200 bg-stone-50/50"
            >
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={skill.name}
                  onChange={(e) =>
                    setSkills((prev) => prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)))
                  }
                  placeholder="Skill name"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={skill.repository}
                  onChange={(e) =>
                    setSkills((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, repository: e.target.value } : item)),
                    )
                  }
                  placeholder="https://example.org/org/skills.git"
                  className={monoInputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-3 gap-2">
                <input
                  type="text"
                  value={skill.ref}
                  onChange={(e) =>
                    setSkills((prev) => prev.map((item, i) => (i === idx ? { ...item, ref: e.target.value } : item)))
                  }
                  placeholder="Ref (e.g. main)"
                  className={monoInputClass}
                />
                <input
                  type="text"
                  value={skill.path}
                  onChange={(e) =>
                    setSkills((prev) => prev.map((item, i) => (i === idx ? { ...item, path: e.target.value } : item)))
                  }
                  placeholder="Path (optional)"
                  className={monoInputClass}
                />
                <input
                  type="number"
                  value={skill.depth}
                  onChange={(e) =>
                    setSkills((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, depth: e.target.value } : item)),
                    )
                  }
                  placeholder="Depth (1 = shallow)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={skill.names}
                  onChange={(e) =>
                    setSkills((prev) => prev.map((item, i) => (i === idx ? { ...item, names: e.target.value } : item)))
                  }
                  placeholder="Skill directories, comma separated (optional)"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={skill.secretName}
                  onChange={(e) =>
                    setSkills((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, secretName: e.target.value } : item)),
                    )
                  }
                  placeholder="Git credential Secret (optional)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={skill.description}
                  onChange={(e) =>
                    setSkills((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, description: e.target.value } : item)),
                    )
                  }
                  placeholder="Description (optional)"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={skill.tags}
                  onChange={(e) =>
                    setSkills((prev) => prev.map((item, i) => (i === idx ? { ...item, tags: e.target.value } : item)))
                  }
                  placeholder="Tags, comma separated (optional)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-3 gap-2">
                <div className="sm:col-span-2">
                  <input
                    type="text"
                    value={skill.creds}
                    onChange={(e) =>
                      setSkills((prev) => prev.map((item, i) => (i === idx ? { ...item, creds: e.target.value } : item)))
                    }
                    placeholder="Required env vars, comma separated (API_TOKEN, OTHER: description)"
                    className={inputClass}
                  />
                </div>
                <div className="flex items-center gap-2">
                  <label className="text-xs text-stone-500 whitespace-nowrap">Submodules</label>
                  <input
                    type="checkbox"
                    checked={skill.recurseSubmodules}
                    onChange={(e) =>
                      setSkills((prev) =>
                        prev.map((item, i) =>
                          i === idx ? { ...item, recurseSubmodules: e.target.checked } : item,
                        ),
                      )
                    }
                  />
                </div>
              </div>
              <button
                type="button"
                onClick={() => setSkills((prev) => prev.filter((_, i) => i !== idx))}
                className="px-2.5 py-1.5 text-xs text-red-600 hover:bg-red-50 dark:hover:bg-red-900/20 rounded-lg self-start"
              >
                Remove
              </button>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              setSkills((prev) => [
                ...prev,
                {
                  name: '',
                  repository: '',
                  ref: '',
                  path: '',
                  names: '',
                  depth: '',
                  recurseSubmodules: false,
                  secretName: '',
                  description: '',
                  tags: '',
                  creds: '',
                },
              ])
            }
            className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 text-stone-700 hover:bg-stone-50"
          >
            + Add Skill
          </button>
        </div>
      ),
    },
    {
      id: 'section-plugins',
      title: 'Plugins',
      description: 'npm plugins available for agent assembly.',
      badge: plugins.length > 0 ? <span className="text-xs text-stone-400">{plugins.length}</span> : undefined,
      render: () => (
        <div className="space-y-3">
          {plugins.map((plugin, idx) => (
            <div
              key={idx}
              className="grid grid-cols-1 sm:grid-cols-2 gap-2 p-3 rounded-lg border border-stone-200 bg-stone-50/50"
            >
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-3 gap-2">
                <input
                  type="text"
                  value={plugin.name}
                  onChange={(e) =>
                    setPlugins((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                    )
                  }
                  placeholder="Plugin name"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={plugin.package}
                  onChange={(e) =>
                    setPlugins((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, package: e.target.value } : item)),
                    )
                  }
                  placeholder="@scope/plugin@1.0.0"
                  className={monoInputClass}
                />
                <Select
                  value={plugin.target}
                  onChange={(t) =>
                    setPlugins((prev) => prev.map((item, i) => (i === idx ? { ...item, target: t } : item)))
                  }
                  options={[
                    { value: 'server', label: 'Server' },
                    { value: 'tui', label: 'TUI' },
                  ]}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-2">
                <input
                  type="text"
                  value={plugin.description}
                  onChange={(e) =>
                    setPlugins((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, description: e.target.value } : item)),
                    )
                  }
                  placeholder="Description (optional)"
                  className={inputClass}
                />
                <input
                  type="text"
                  value={plugin.tags}
                  onChange={(e) =>
                    setPlugins((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, tags: e.target.value } : item)),
                    )
                  }
                  placeholder="Tags, comma separated (optional)"
                  className={inputClass}
                />
              </div>
              <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-3 gap-2">
                <div className="sm:col-span-2">
                  <input
                    type="text"
                    value={plugin.creds}
                    onChange={(e) =>
                      setPlugins((prev) =>
                        prev.map((item, i) => (i === idx ? { ...item, creds: e.target.value } : item)),
                      )
                    }
                    placeholder="Required env vars, comma separated (API_TOKEN: The token)"
                    className={inputClass}
                  />
                </div>
                <button
                  type="button"
                  onClick={() => setPlugins((prev) => prev.filter((_, i) => i !== idx))}
                  className="px-2.5 py-1.5 text-xs text-red-600 hover:bg-red-50 dark:hover:bg-red-900/20 rounded-lg"
                >
                  Remove
                </button>
              </div>
            </div>
          ))}
          <button
            type="button"
            onClick={() =>
              setPlugins((prev) => [
                ...prev,
                { name: '', package: '', target: 'server', description: '', tags: '', creds: '' },
              ])
            }
            className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 text-stone-700 hover:bg-stone-50"
          >
            + Add Plugin
          </button>
        </div>
      ),
    },
  ];

  const breadcrumbs =
    isEdit && initial
      ? [
          { label: 'Registries', to: '/registries' },
          { label: initial.namespace, isNamespace: true },
          { label: initial.name, to: `/registries/${initial.namespace}/${initial.name}` },
          { label: 'Edit' },
        ]
      : [
          { label: 'Registries', to: '/registries' },
          { label: 'New Registry' },
        ];

  return (
    <FormShell
      kind="registry"
      mode={mode}
      title={isEdit && initial ? `Edit ${initial.name}` : 'New Registry'}
      subtitle="Define images, skills, and plugins available for agent assembly."
      breadcrumbs={breadcrumbs}
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel={isEdit ? 'Save Changes' : 'Create Registry'}
      isSubmitting={mutation.isPending}
      isDirty={isDirty}
      changes={changes}
      validationSummary={validationSummary}
    />
  );
}
