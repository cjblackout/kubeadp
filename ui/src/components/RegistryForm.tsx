import React, { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Registry } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';

interface ImageEntry {
  name: string;
  image: string;
  description: string;
}

interface SkillEntry {
  name: string;
  repository: string;
  ref: string;
  path: string;
  description: string;
}

interface PluginEntry {
  name: string;
  package: string;
  description: string;
}

export interface RegistryFormProps {
  mode: 'create' | 'edit';
  initial?: Registry;
  namespace?: string;
  onSuccess: (reg: Registry) => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 dark:text-stone-200 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50 dark:bg-stone-800/60 text-sm text-stone-500 dark:text-stone-400 font-mono cursor-not-allowed';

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

  const [selectedNamespace, setSelectedNamespace] = useState(
    initial?.namespace || propNamespace || (isAllNamespaces ? 'default' : globalNamespace || 'default'),
  );
  const [name, setName] = useState(initial?.name || '');
  const [images, setImages] = useState<ImageEntry[]>(() =>
    (initial?.images || []).map((img) => ({
      name: img.name,
      image: img.image,
      description: img.metadata?.description || '',
    })),
  );
  const [skills, setSkills] = useState<SkillEntry[]>(() =>
    (initial?.skills || []).map((s) => ({
      name: s.name,
      repository: s.repository || '',
      ref: s.ref || '',
      path: s.path || '',
      description: s.description || '',
    })),
  );
  const [plugins, setPlugins] = useState<PluginEntry[]>(() =>
    (initial?.plugins || []).map((p) => ({
      name: p.name,
      package: p.package,
      description: p.description || '',
    })),
  );
  const [showValidation, setShowValidation] = useState(false);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit && isAllNamespaces,
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);

  const mutation = useMutation({
    mutationFn: (payload: Record<string, unknown>) =>
      isEdit && initial
        ? api.updateRegistry(initial.namespace, initial.name, payload)
        : api.createRegistry(selectedNamespace, payload),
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
    return e;
  }, [isEdit, selectedNamespace, name]);

  const changes = useMemo(() => {
    if (!isEdit || !initial) return [];
    const list: string[] = [];
    if (images.length !== (initial.images?.length || 0)) {
      list.push(`images: ${initial.images?.length || 0} -> ${images.length}`);
    }
    if (skills.length !== (initial.skills?.length || 0)) {
      list.push(`skills: ${initial.skills?.length || 0} -> ${skills.length}`);
    }
    if (plugins.length !== (initial.plugins?.length || 0)) {
      list.push(`plugins: ${initial.plugins?.length || 0} -> ${plugins.length}`);
    }
    return list;
  }, [isEdit, initial, images, skills, plugins]);

  const isDirty = isEdit
    ? changes.length > 0
    : Boolean(name || images.length > 0 || skills.length > 0 || plugins.length > 0);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;

    const payload: Record<string, unknown> = {
      name: isEdit && initial ? initial.name : name.trim(),
      images: images
        .filter((i) => i.name.trim() && i.image.trim())
        .map((i) => ({
          name: i.name.trim(),
          image: i.image.trim(),
          ...(i.description.trim() ? { metadata: { description: i.description.trim() } } : {}),
        })),
      skills: skills
        .filter((s) => s.name.trim() && s.repository.trim())
        .map((s) => ({
          name: s.name.trim(),
          repository: s.repository.trim(),
          ...(s.ref.trim() ? { ref: s.ref.trim() } : {}),
          ...(s.path.trim() ? { path: s.path.trim() } : {}),
          ...(s.description.trim() ? { description: s.description.trim() } : {}),
        })),
      plugins: plugins
        .filter((p) => p.name.trim() && p.package.trim())
        .map((p) => ({
          name: p.name.trim(),
          package: p.package.trim(),
          ...(p.description.trim() ? { description: p.description.trim() } : {}),
        })),
    };

    mutation.mutate(payload);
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
                <input
                  type="text"
                  id="name"
                  value={name}
                  readOnly
                  disabled
                  className={readOnlyClass}
                />
                <p className="mt-1 text-xs text-stone-400 dark:text-stone-500">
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
      id: 'section-images',
      title: 'Images',
      description: 'Container images available in this registry catalog.',
      badge: images.length > 0 ? <span className="text-xs text-stone-400">{images.length}</span> : undefined,
      render: () => (
        <div className="space-y-3">
          {images.map((img, idx) => (
            <div
              key={idx}
              className="grid grid-cols-1 sm:grid-cols-3 gap-2 p-3 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50/50 dark:bg-stone-800/40"
            >
              <input
                type="text"
                value={img.name}
                onChange={(e) =>
                  setImages((prev) =>
                    prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                  )
                }
                placeholder="Image name"
                className={inputClass}
              />
              <input
                type="text"
                value={img.image}
                onChange={(e) =>
                  setImages((prev) =>
                    prev.map((item, i) => (i === idx ? { ...item, image: e.target.value } : item)),
                  )
                }
                placeholder="ghcr.io/example/kubeadp-agent:latest"
                className={monoInputClass}
              />
              <div className="flex gap-2">
                <input
                  type="text"
                  value={img.description}
                  onChange={(e) =>
                    setImages((prev) =>
                      prev.map((item, i) =>
                        i === idx ? { ...item, description: e.target.value } : item,
                      ),
                    )
                  }
                  placeholder="Description (optional)"
                  className={inputClass}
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
            onClick={() => setImages((prev) => [...prev, { name: '', image: '', description: '' }])}
            className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 dark:border-stone-700 text-stone-700 dark:text-stone-200 hover:bg-stone-50 dark:hover:bg-stone-800"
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
              className="grid grid-cols-1 sm:grid-cols-4 gap-2 p-3 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50/50 dark:bg-stone-800/40"
            >
              <input
                type="text"
                value={skill.name}
                onChange={(e) =>
                  setSkills((prev) =>
                    prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                  )
                }
                placeholder="Skill name"
                className={inputClass}
              />
              <input
                type="text"
                value={skill.repository}
                onChange={(e) =>
                  setSkills((prev) =>
                    prev.map((item, i) =>
                      i === idx ? { ...item, repository: e.target.value } : item,
                    ),
                  )
                }
                placeholder="https://example.org/org/skills.git"
                className={monoInputClass}
              />
              <input
                type="text"
                value={skill.ref}
                onChange={(e) =>
                  setSkills((prev) =>
                    prev.map((item, i) => (i === idx ? { ...item, ref: e.target.value } : item)),
                  )
                }
                placeholder="Ref (e.g. main)"
                className={monoInputClass}
              />
              <div className="flex gap-2">
                <input
                  type="text"
                  value={skill.path}
                  onChange={(e) =>
                    setSkills((prev) =>
                      prev.map((item, i) => (i === idx ? { ...item, path: e.target.value } : item)),
                    )
                  }
                  placeholder="Path (optional)"
                  className={monoInputClass}
                />
                <button
                  type="button"
                  onClick={() => setSkills((prev) => prev.filter((_, i) => i !== idx))}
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
              setSkills((prev) => [
                ...prev,
                { name: '', repository: '', ref: '', path: '', description: '' },
              ])
            }
            className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 dark:border-stone-700 text-stone-700 dark:text-stone-200 hover:bg-stone-50 dark:hover:bg-stone-800"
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
              className="grid grid-cols-1 sm:grid-cols-3 gap-2 p-3 rounded-lg border border-stone-200 dark:border-stone-700 bg-stone-50/50 dark:bg-stone-800/40"
            >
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
                    prev.map((item, i) =>
                      i === idx ? { ...item, package: e.target.value } : item,
                    ),
                  )
                }
                placeholder="@scope/plugin@1.0.0"
                className={monoInputClass}
              />
              <div className="flex gap-2">
                <input
                  type="text"
                  value={plugin.description}
                  onChange={(e) =>
                    setPlugins((prev) =>
                      prev.map((item, i) =>
                        i === idx ? { ...item, description: e.target.value } : item,
                      ),
                    )
                  }
                  placeholder="Description (optional)"
                  className={inputClass}
                />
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
              setPlugins((prev) => [...prev, { name: '', package: '', description: '' }])
            }
            className="px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 dark:border-stone-700 text-stone-700 dark:text-stone-200 hover:bg-stone-50 dark:hover:bg-stone-800"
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
