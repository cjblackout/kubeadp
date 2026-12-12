import { useState, useEffect, useCallback } from 'react';
import RawButton from '../components/RawButton';
import { resourceToYaml } from '../lib/yaml';
import {
  a2aApi,
  A2ADirectoryEntry,
  A2APolicyItem,
  A2APolicyRule,
  A2APolicyEffect,
  A2APolicyAction,
  A2AAuditEntry,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';

type TabKey = 'directory' | 'policies' | 'audit';

const ALL_ACTIONS: A2APolicyAction[] = [
  'send',
  'reply',
  'read-task',
  'list',
  'interrupt',
  'jobs:start',
  'jobs:control',
];

function emptyRule(): A2APolicyRule {
  return {
    name: 'allow-send',
    effect: 'Allow',
    actions: ['send', 'reply'],
    from: { team: '' },
    to: { team: '' },
  };
}

export default function A2APage() {
  const { namespace } = useNamespace();
  const [activeTab, setActiveTab] = useState<TabKey>('directory');

  // Directory state
  const [directory, setDirectory] = useState<A2ADirectoryEntry[]>([]);
  const [dirLoading, setDirLoading] = useState(false);
  const [dirError, setDirError] = useState<string | null>(null);

  // Policies state
  const [policies, setPolicies] = useState<A2APolicyItem[]>([]);
  const [polLoading, setPolLoading] = useState(false);
  const [polError, setPolError] = useState<string | null>(null);

  // Create/Edit modal state
  const [modalOpen, setModalOpen] = useState(false);
  const [editingPolicy, setEditingPolicy] = useState<A2APolicyItem | null>(null);
  const [policyName, setPolicyName] = useState('');
  const [rules, setRules] = useState<A2APolicyRule[]>([emptyRule()]);
  const [saving, setSaving] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  // Audit state
  const [auditRows, setAuditRows] = useState<A2AAuditEntry[]>([]);
  const [auditTotal, setAuditTotal] = useState(0);
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditError, setAuditError] = useState<string | null>(null);

  const loadDirectory = useCallback(async () => {
    setDirLoading(true);
    setDirError(null);
    try {
      const res = await a2aApi.getDirectory(namespace || undefined);
      setDirectory(res.entries || []);
    } catch (err: unknown) {
      setDirError(err instanceof Error ? err.message : 'Failed to load A2A directory');
    } finally {
      setDirLoading(false);
    }
  }, [namespace]);

  const loadPolicies = useCallback(async () => {
    const ns = namespace || 'default';
    setPolLoading(true);
    setPolError(null);
    try {
      const res = await a2aApi.listPolicies(ns);
      setPolicies(res.items || []);
    } catch (err: unknown) {
      setPolError(err instanceof Error ? err.message : 'Failed to load A2APolicies');
    } finally {
      setPolLoading(false);
    }
  }, [namespace]);

  const loadAudit = useCallback(async () => {
    setAuditLoading(true);
    setAuditError(null);
    try {
      const res = await a2aApi.getAudit(namespace || undefined, 100);
      setAuditRows(res.rows || []);
      setAuditTotal(res.total || 0);
    } catch (err: unknown) {
      setAuditError(err instanceof Error ? err.message : 'Failed to load A2A audit');
    } finally {
      setAuditLoading(false);
    }
  }, [namespace]);

  useEffect(() => {
    if (activeTab === 'directory') {
      loadDirectory();
    } else if (activeTab === 'policies') {
      loadPolicies();
    } else {
      loadAudit();
    }
  }, [activeTab, loadDirectory, loadPolicies, loadAudit]);

  const openCreateModal = () => {
    setEditingPolicy(null);
    setPolicyName('');
    setRules([emptyRule()]);
    setFormError(null);
    setModalOpen(true);
  };

  const openEditModal = (policy: A2APolicyItem) => {
    setEditingPolicy(policy);
    setPolicyName(policy.name);
    setRules(policy.spec.rules?.length ? policy.spec.rules : [emptyRule()]);
    setFormError(null);
    setModalOpen(true);
  };

  const handleSavePolicy = async (e: React.FormEvent) => {
    e.preventDefault();
    const ns = namespace || 'default';
    if (!editingPolicy && !policyName.trim()) {
      setFormError('Policy name is required');
      return;
    }
    setSaving(true);
    setFormError(null);
    try {
      const hasSelector = (s?: A2APolicyRule['from']) =>
        Boolean(
          s &&
            (s.team ||
              s.agent ||
              s.role ||
              s.principalKind ||
              s.spiffe ||
              (s.labels && Object.keys(s.labels).length > 0))
        );
      const cleanedRules = rules.map((r) => {
        const cleanFrom = hasSelector(r.from) ? r.from : undefined;
        const cleanTo = hasSelector(r.to) ? r.to : undefined;
        return {
          ...r,
          from: cleanFrom,
          to: cleanTo,
          when: r.when?.trim() || undefined,
        };
      });

      if (editingPolicy) {
        await a2aApi.updatePolicy(editingPolicy.namespace || ns, editingPolicy.name, {
          spec: { rules: cleanedRules },
        });
      } else {
        await a2aApi.createPolicy(ns, {
          name: policyName.trim(),
          spec: { rules: cleanedRules },
        });
      }
      setModalOpen(false);
      await loadPolicies();
    } catch (err: unknown) {
      setFormError(err instanceof Error ? err.message : 'Failed to save policy');
    } finally {
      setSaving(false);
    }
  };

  const handleDeletePolicy = async (name: string, policyNs?: string) => {
    const ns = policyNs || namespace || 'default';
    try {
      await a2aApi.deletePolicy(ns, name);
      await loadPolicies();
    } catch (err: unknown) {
      setPolError(err instanceof Error ? err.message : 'Failed to delete policy');
    }
  };

  const updateRule = (idx: number, patch: Partial<A2APolicyRule>) => {
    setRules((prev) => prev.map((r, i) => (i === idx ? { ...r, ...patch } : r)));
  };

  const toggleRuleAction = (idx: number, action: A2APolicyAction) => {
    setRules((prev) =>
      prev.map((r, i) => {
        if (i !== idx) return r;
        const current = r.actions || [];
        const next = current.includes(action)
          ? current.filter((a) => a !== action)
          : [...current, action];
        return { ...r, actions: next };
      })
    );
  };

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-bold text-gray-900 dark:text-white flex items-center gap-2">
            A2A Mesh
          </h1>
          <p className="mt-1 text-sm text-gray-500 dark:text-gray-400">
            Agent-to-agent directory, authorization policies, and audit log.
          </p>
        </div>
      </div>

      {/* Tabs */}
      <div className="border-b border-gray-200 dark:border-gray-700">
        <nav className="-mb-px flex space-x-8" aria-label="A2A tabs">
          <button
            type="button"
            onClick={() => setActiveTab('directory')}
            className={`py-3 px-1 border-b-2 font-medium text-sm flex items-center gap-2 ${
              activeTab === 'directory'
                ? 'border-indigo-500 text-indigo-600 dark:text-indigo-400'
                : 'border-transparent text-gray-500 hover:text-gray-700 dark:text-gray-400'
            }`}
          >
            Directory
          </button>
          <button
            type="button"
            onClick={() => setActiveTab('policies')}
            className={`py-3 px-1 border-b-2 font-medium text-sm flex items-center gap-2 ${
              activeTab === 'policies'
                ? 'border-indigo-500 text-indigo-600 dark:text-indigo-400'
                : 'border-transparent text-gray-500 hover:text-gray-700 dark:text-gray-400'
            }`}
          >
            Policies
          </button>
          <button
            type="button"
            onClick={() => setActiveTab('audit')}
            className={`py-3 px-1 border-b-2 font-medium text-sm flex items-center gap-2 ${
              activeTab === 'audit'
                ? 'border-indigo-500 text-indigo-600 dark:text-indigo-400'
                : 'border-transparent text-gray-500 hover:text-gray-700 dark:text-gray-400'
            }`}
          >
            Audit
          </button>
        </nav>
      </div>

      {/* Directory Tab */}
      {activeTab === 'directory' && (
        <div className="bg-white dark:bg-gray-800 shadow rounded-lg p-6">
          <div className="flex items-center justify-between mb-4">
            <h2 className="text-lg font-medium text-gray-900 dark:text-white">
              Mesh Directory ({directory.length})
            </h2>
            <button
              type="button"
              onClick={loadDirectory}
              disabled={dirLoading}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-sm font-medium rounded-md border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-gray-700"
            >
              Refresh
            </button>
          </div>
          {dirError && (
            <div className="mb-4 p-3 rounded bg-red-50 dark:bg-red-900/20 text-red-700 dark:text-red-300 text-sm">
              {dirError}
            </div>
          )}
          {directory.length === 0 && !dirLoading ? (
            <p className="text-sm text-gray-500 dark:text-gray-400">
              No A2A principals found in the directory.
            </p>
          ) : (
            <div className="overflow-x-auto">
              <table className="min-w-full divide-y divide-gray-200 dark:divide-gray-700 text-sm">
                <thead>
                  <tr className="text-left text-gray-500 dark:text-gray-400">
                    <th className="py-2 pr-4 font-medium">Principal</th>
                    <th className="py-2 pr-4 font-medium">Namespace</th>
                    <th className="py-2 pr-4 font-medium">Kind / Role</th>
                    <th className="py-2 pr-4 font-medium">Team</th>
                    <th className="py-2 pr-4 font-medium">Status</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-gray-200 dark:divide-gray-700">
                  {directory.map((entry, idx) => (
                    <tr key={entry.id || `${entry.namespace}-${entry.agent_id}-${idx}`}>
                      <td className="py-2.5 pr-4 font-medium text-gray-900 dark:text-white">
                        {entry.agent_id}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {entry.namespace}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {entry.principal_kind || 'agent'}
                        {entry.role ? ` (${entry.role})` : ''}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {entry.team || '-'}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {entry.status || 'active'}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* Policies Tab */}
      {activeTab === 'policies' && (
        <div className="bg-white dark:bg-gray-800 shadow rounded-lg p-6">
          <div className="flex items-center justify-between mb-4">
            <h2 className="text-lg font-medium text-gray-900 dark:text-white">
              A2APolicies ({policies.length})
            </h2>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={loadPolicies}
                disabled={polLoading}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-sm font-medium rounded-md border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-gray-700"
              >
                Refresh
              </button>
              <button
                type="button"
                onClick={openCreateModal}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-sm font-medium rounded-md bg-indigo-600 text-white hover:bg-indigo-700"
              >
                Create Policy
              </button>
            </div>
          </div>
          {polError && (
            <div className="mb-4 p-3 rounded bg-red-50 dark:bg-red-900/20 text-red-700 dark:text-red-300 text-sm">
              {polError}
            </div>
          )}
          {policies.length === 0 && !polLoading ? (
            <p className="text-sm text-gray-500 dark:text-gray-400">
              No A2APolicies in namespace {namespace || 'default'}.
            </p>
          ) : (
            <div className="overflow-x-auto">
              <table className="min-w-full divide-y divide-gray-200 dark:divide-gray-700 text-sm">
                <thead>
                  <tr className="text-left text-gray-500 dark:text-gray-400">
                    <th className="py-2 pr-4 font-medium">Name</th>
                    <th className="py-2 pr-4 font-medium">Status</th>
                    <th className="py-2 pr-4 font-medium">Rules</th>
                    <th className="py-2 pr-4 font-medium">Revision</th>
                    <th className="py-2 pr-4 font-medium text-right">Actions</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-gray-200 dark:divide-gray-700">
                  {policies.map((pol) => (
                    <tr key={pol.name}>
                      <td className="py-2.5 pr-4 font-medium text-gray-900 dark:text-white">
                        {pol.name}
                        {pol.error && (
                          <div className="text-xs text-red-600 dark:text-red-400 mt-0.5">
                            {pol.error}
                          </div>
                        )}
                      </td>
                      <td className="py-2.5 pr-4">
                        {pol.ready ? (
                          <span className="inline-flex items-center gap-1 text-green-700 dark:text-green-400">
                            Ready
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1 text-amber-700 dark:text-amber-400">
                            Not Ready
                          </span>
                        )}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {pol.spec.rules?.length || 0}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {pol.bundleRevision ?? '-'}
                      </td>
                      <td className="py-2.5 pr-4 text-right space-x-2">
                        <RawButton
                          queryKey={['a2apolicy', pol.namespace || namespace || 'default', pol.name]}
                          loadYaml={() =>
                            resourceToYaml({
                              apiVersion: 'kubeadp.io/v1alpha1',
                              kind: 'A2APolicy',
                              metadata: {
                                name: pol.name,
                                namespace: pol.namespace || namespace || 'default',
                              },
                              spec: pol.spec,
                              status: {
                                ready: pol.ready,
                                ...(pol.bundleRevision !== undefined ? { bundleRevision: pol.bundleRevision } : {}),
                                ...(pol.error ? { error: pol.error } : {}),
                              },
                            })
                          }
                          resource="A2APolicy"
                          subtitle={`${pol.namespace || namespace || 'default'}/${pol.name}`}
                          listenHash={false}
                          className="inline-flex items-center gap-1 px-2 py-1 text-xs font-medium rounded border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-gray-700"
                        />
                        <button
                          type="button"
                          onClick={() => openEditModal(pol)}
                          className="inline-flex items-center gap-1 px-2 py-1 text-xs font-medium rounded border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-gray-700"
                        >
                          Edit
                        </button>
                        <button
                          type="button"
                          onClick={() => handleDeletePolicy(pol.name, pol.namespace)}
                          className="inline-flex items-center gap-1 px-2 py-1 text-xs font-medium rounded border border-red-300 dark:border-red-700 text-red-700 dark:text-red-300 hover:bg-red-50 dark:hover:bg-red-900/20"
                        >
                          Delete
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* Audit Tab */}
      {activeTab === 'audit' && (
        <div className="bg-white dark:bg-gray-800 shadow rounded-lg p-6">
          <div className="flex items-center justify-between mb-4">
            <h2 className="text-lg font-medium text-gray-900 dark:text-white">
              A2A Audit ({auditTotal})
            </h2>
            <button
              type="button"
              onClick={loadAudit}
              disabled={auditLoading}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-sm font-medium rounded-md border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-200 hover:bg-gray-50 dark:hover:bg-gray-700"
            >
              Refresh
            </button>
          </div>
          {auditError && (
            <div className="mb-4 p-3 rounded bg-red-50 dark:bg-red-900/20 text-red-700 dark:text-red-300 text-sm">
              {auditError}
            </div>
          )}
          {auditRows.length === 0 && !auditLoading ? (
            <div className="rounded-md bg-gray-50 dark:bg-gray-900/40 border border-gray-200 dark:border-gray-700 p-6 text-center">
              <p className="text-sm font-medium text-gray-900 dark:text-white">
                Audit is off
              </p>
              <p className="mt-1 text-sm text-gray-500 dark:text-gray-400">
                A2A audit is off by default. No audit events have been recorded.
              </p>
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="min-w-full divide-y divide-gray-200 dark:divide-gray-700 text-sm">
                <thead>
                  <tr className="text-left text-gray-500 dark:text-gray-400">
                    <th className="py-2 pr-4 font-medium">Time</th>
                    <th className="py-2 pr-4 font-medium">From</th>
                    <th className="py-2 pr-4 font-medium">To</th>
                    <th className="py-2 pr-4 font-medium">Action</th>
                    <th className="py-2 pr-4 font-medium">Outcome</th>
                    <th className="py-2 pr-4 font-medium">Reason</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-gray-200 dark:divide-gray-700">
                  {auditRows.map((row, idx) => (
                    <tr key={`${row.timestamp}-${idx}`}>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {new Date(row.timestamp * 1000).toISOString()}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-900 dark:text-white">
                        {row.from_agent_id || '-'}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-900 dark:text-white">
                        {row.to_agent_id || '-'}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {row.action || '-'}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {row.outcome}
                      </td>
                      <td className="py-2.5 pr-4 text-gray-600 dark:text-gray-300">
                        {row.reason || '-'}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* Create / Edit Policy Modal */}
      {modalOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
          <div className="bg-white dark:bg-gray-800 rounded-lg shadow-xl max-w-2xl w-full max-h-[90vh] overflow-y-auto p-6">
            <h3 className="text-lg font-medium text-gray-900 dark:text-white mb-4">
              {editingPolicy ? `Edit A2APolicy: ${editingPolicy.name}` : 'Create A2APolicy'}
            </h3>
            {formError && (
              <div className="mb-4 p-3 rounded bg-red-50 dark:bg-red-900/20 text-red-700 dark:text-red-300 text-sm">
                {formError}
              </div>
            )}
            <form onSubmit={handleSavePolicy} className="space-y-4">
              {!editingPolicy && (
                <div>
                  <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">
                    Policy Name
                  </label>
                  <input
                    type="text"
                    value={policyName}
                    onChange={(e) => setPolicyName(e.target.value)}
                    placeholder="allow-team-chat"
                    className="mt-1 block w-full rounded-md border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-900 px-3 py-2 text-sm text-gray-900 dark:text-white"
                    required
                  />
                </div>
              )}

              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <span className="text-sm font-medium text-gray-700 dark:text-gray-300">
                    Rules
                  </span>
                  <button
                    type="button"
                    onClick={() => setRules((prev) => [...prev, emptyRule()])}
                    className="text-xs text-indigo-600 dark:text-indigo-400 hover:underline"
                  >
                    + Add rule
                  </button>
                </div>
                {rules.map((rule, idx) => (
                  <div
                    key={idx}
                    className="border border-gray-200 dark:border-gray-700 rounded-md p-3 space-y-3"
                  >
                    <div className="grid grid-cols-2 gap-3">
                      <div>
                        <label className="block text-xs font-medium text-gray-600 dark:text-gray-400">
                          Rule Name
                        </label>
                        <input
                          type="text"
                          value={rule.name}
                          onChange={(e) => updateRule(idx, { name: e.target.value })}
                          className="mt-1 block w-full rounded border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-900 px-2 py-1 text-sm"
                          required
                        />
                      </div>
                      <div>
                        <label className="block text-xs font-medium text-gray-600 dark:text-gray-400">
                          Effect
                        </label>
                        <select
                          value={rule.effect}
                          onChange={(e) =>
                            updateRule(idx, { effect: e.target.value as A2APolicyEffect })
                          }
                          className="mt-1 block w-full rounded border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-900 px-2 py-1 text-sm"
                        >
                          <option value="Allow">Allow</option>
                          <option value="Deny">Deny</option>
                        </select>
                      </div>
                    </div>
                    <div className="grid grid-cols-2 gap-3">
                      <div>
                        <label className="block text-xs font-medium text-gray-600 dark:text-gray-400">
                          From Team (optional)
                        </label>
                        <input
                          type="text"
                          value={rule.from?.team || ''}
                          onChange={(e) =>
                            updateRule(idx, { from: { ...rule.from, team: e.target.value } })
                          }
                          className="mt-1 block w-full rounded border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-900 px-2 py-1 text-sm"
                        />
                      </div>
                      <div>
                        <label className="block text-xs font-medium text-gray-600 dark:text-gray-400">
                          To Team (optional)
                        </label>
                        <input
                          type="text"
                          value={rule.to?.team || ''}
                          onChange={(e) =>
                            updateRule(idx, { to: { ...rule.to, team: e.target.value } })
                          }
                          className="mt-1 block w-full rounded border border-gray-300 dark:border-gray-600 bg-white dark:bg-gray-900 px-2 py-1 text-sm"
                        />
                      </div>
                    </div>
                    <div>
                      <span className="block text-xs font-medium text-gray-600 dark:text-gray-400 mb-1">
                        Actions
                      </span>
                      <div className="flex flex-wrap gap-2">
                        {ALL_ACTIONS.map((act) => (
                          <label key={act} className="inline-flex items-center gap-1 text-xs">
                            <input
                              type="checkbox"
                              checked={(rule.actions || []).includes(act)}
                              onChange={() => toggleRuleAction(idx, act)}
                            />
                            {act}
                          </label>
                        ))}
                      </div>
                    </div>
                  </div>
                ))}
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setModalOpen(false)}
                  className="px-4 py-2 text-sm font-medium rounded-md border border-gray-300 dark:border-gray-600 text-gray-700 dark:text-gray-200"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="px-4 py-2 text-sm font-medium rounded-md bg-indigo-600 text-white hover:bg-indigo-700 disabled:opacity-50"
                >
                  {saving ? 'Saving...' : 'Save Policy'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
