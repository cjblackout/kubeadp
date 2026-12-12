import { useState, useEffect, useCallback } from 'react';
import RawButton from '../components/RawButton';
import Checkbox from '../components/Checkbox';
import { formatStatus } from '../lib/conditions';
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
import { useNamespace, formatNamespaceLabel } from '../contexts/NamespaceContext';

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
  const { namespace, isAllNamespaces } = useNamespace();
  const effectiveNs = isAllNamespaces ? undefined : namespace || undefined;
  const policyNs = isAllNamespaces ? 'default' : namespace || 'default';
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
      const res = await a2aApi.getDirectory(effectiveNs);
      setDirectory(res.entries || []);
    } catch (err: unknown) {
      setDirError(err instanceof Error ? err.message : 'Failed to load A2A directory');
    } finally {
      setDirLoading(false);
    }
  }, [effectiveNs]);

  const loadPolicies = useCallback(async () => {
    setPolLoading(true);
    setPolError(null);
    try {
      const res = await a2aApi.listPolicies(policyNs);
      setPolicies(res.items || []);
    } catch (err: unknown) {
      setPolError(err instanceof Error ? err.message : 'Failed to load A2APolicies');
    } finally {
      setPolLoading(false);
    }
  }, [policyNs]);

  const loadAudit = useCallback(async () => {
    setAuditLoading(true);
    setAuditError(null);
    try {
      const res = await a2aApi.getAudit(effectiveNs, 100);
      setAuditRows(res.rows || []);
      setAuditTotal(res.total || 0);
    } catch (err: unknown) {
      setAuditError(err instanceof Error ? err.message : 'Failed to load A2A audit');
    } finally {
      setAuditLoading(false);
    }
  }, [effectiveNs]);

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
    const ns = policyNs;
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

  const handleDeletePolicy = async (name: string, targetNs?: string) => {
    const ns = targetNs || policyNs;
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
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">
            A2A Mesh
          </h2>
          <p className="mt-1 text-sm text-stone-500">
            Agent-to-agent directory, authorization policies, and audit log.
          </p>
        </div>
      </div>

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Tabs */}
        <div className="tabbar">
          <nav className="tabbar-nav" aria-label="A2A tabs">
            <button
              type="button"
              onClick={() => setActiveTab('directory')}
              className={`tab ${activeTab === 'directory' ? 'tab-active' : 'tab-idle'}`}
            >
              Directory
            </button>
            <button
              type="button"
              onClick={() => setActiveTab('policies')}
              className={`tab ${activeTab === 'policies' ? 'tab-active' : 'tab-idle'}`}
            >
              Policies
            </button>
            <button
              type="button"
              onClick={() => setActiveTab('audit')}
              className={`tab ${activeTab === 'audit' ? 'tab-active' : 'tab-idle'}`}
            >
              Audit
            </button>
          </nav>
        </div>

        {/* Directory Tab */}
        {activeTab === 'directory' && (
          <div className="p-6">
            <div className="flex items-center justify-between mb-4">
              <h3 className="font-display text-sm font-semibold text-stone-800">
                Mesh Directory ({directory.length})
              </h3>
              <button
                type="button"
                onClick={loadDirectory}
                disabled={dirLoading}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors disabled:opacity-50"
              >
                Refresh
              </button>
            </div>
            {dirError && (
              <div className="mb-4 p-3 rounded-lg bg-red-50 border border-red-200 text-red-700 text-sm">
                {dirError}
              </div>
            )}
            {directory.length === 0 && !dirLoading ? (
              <p className="text-sm text-stone-500">
                No A2A principals found in the directory.
              </p>
            ) : (
              <div className="overflow-x-auto">
                <table className="min-w-full divide-y divide-stone-100 text-sm">
                  <thead>
                    <tr className="text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                      <th className="py-2.5 pr-4">Principal</th>
                      <th className="py-2.5 pr-4">Namespace</th>
                      <th className="py-2.5 pr-4">Kind / Role</th>
                      <th className="py-2.5 pr-4">Team</th>
                      <th className="py-2.5 pr-4">Status</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-stone-100">
                    {directory.map((entry, idx) => (
                      <tr
                        key={entry.id || `${entry.namespace}-${entry.agent_id}-${idx}`}
                        className="hover:bg-stone-50 transition-colors"
                      >
                        <td className="py-3 pr-4 font-medium text-stone-800">
                          {entry.agent_id}
                        </td>
                        <td className="py-3 pr-4 font-mono text-xs text-stone-500">
                          {formatNamespaceLabel(entry.namespace)}
                        </td>
                        <td className="py-3 pr-4 text-stone-600">
                          {entry.principal_kind || 'agent'}
                          {entry.role ? ` (${entry.role})` : ''}
                        </td>
                        <td className="py-3 pr-4 font-mono text-xs text-stone-600">
                          {entry.team || '-'}
                        </td>
                        <td className="py-3 pr-4 text-stone-600">
                          {formatStatus(entry.status || 'active')}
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
          <div className="p-6">
            <div className="flex items-center justify-between mb-4">
              <h3 className="font-display text-sm font-semibold text-stone-800">
                A2APolicies ({policies.length})
              </h3>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={loadPolicies}
                  disabled={polLoading}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors disabled:opacity-50"
                >
                  Refresh
                </button>
                <button
                  type="button"
                  onClick={openCreateModal}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 text-xs font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 transition-colors shadow-sm"
                >
                  Create Policy
                </button>
              </div>
            </div>
            {polError && (
              <div className="mb-4 p-3 rounded-lg bg-red-50 border border-red-200 text-red-700 text-sm">
                {polError}
              </div>
            )}
            {policies.length === 0 && !polLoading ? (
              <p className="text-sm text-stone-500">
                No A2APolicies in {isAllNamespaces ? formatNamespaceLabel(namespace) : `namespace ${policyNs}`}.
              </p>
            ) : (
              <div className="overflow-x-auto">
                <table className="min-w-full divide-y divide-stone-100 text-sm">
                  <thead>
                    <tr className="text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                      <th className="py-2.5 pr-4">Name</th>
                      <th className="py-2.5 pr-4">Status</th>
                      <th className="py-2.5 pr-4">Rules</th>
                      <th className="py-2.5 pr-4">Revision</th>
                      <th className="py-2.5 pr-4 text-right">Actions</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-stone-100">
                    {policies.map((pol) => (
                      <tr key={pol.name} className="hover:bg-stone-50 transition-colors">
                        <td className="py-3 pr-4 font-medium text-stone-800">
                          {pol.name}
                          {pol.error && (
                            <div className="text-xs text-red-600 mt-0.5">
                              {pol.error}
                            </div>
                          )}
                        </td>
                        <td className="py-3 pr-4">
                          {pol.ready ? (
                            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium bg-emerald-50 text-emerald-700">
                              Ready
                            </span>
                          ) : (
                            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-xs font-medium bg-amber-50 text-amber-700">
                              Not Ready
                            </span>
                          )}
                        </td>
                        <td className="py-3 pr-4 font-mono text-xs text-stone-600">
                          {pol.spec.rules?.length || 0}
                        </td>
                        <td className="py-3 pr-4 font-mono text-xs text-stone-600">
                          {pol.bundleRevision ?? '-'}
                        </td>
                        <td className="py-3 pr-4 text-right space-x-2">
                          <RawButton
                            queryKey={['a2apolicy', pol.namespace || policyNs, pol.name]}
                            loadYaml={() =>
                              resourceToYaml({
                                apiVersion: 'kubeadp.io/v1alpha1',
                                kind: 'A2APolicy',
                                metadata: {
                                  name: pol.name,
                                  namespace: pol.namespace || policyNs,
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
                            subtitle={`${pol.namespace || policyNs}/${pol.name}`}
                            listenHash={false}
                            className="inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors"
                          />
                          <button
                            type="button"
                            onClick={() => openEditModal(pol)}
                            className="inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors"
                          >
                            Edit
                          </button>
                          <button
                            type="button"
                            onClick={() => handleDeletePolicy(pol.name, pol.namespace)}
                            className="inline-flex items-center gap-1 px-2.5 py-1 text-xs font-medium rounded-lg text-rose-700 bg-rose-50 hover:bg-rose-100 transition-colors"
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
          <div className="p-6">
            <div className="flex items-center justify-between mb-4">
              <h3 className="font-display text-sm font-semibold text-stone-800">
                A2A Audit ({auditTotal})
              </h3>
              <button
                type="button"
                onClick={loadAudit}
                disabled={auditLoading}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors disabled:opacity-50"
              >
                Refresh
              </button>
            </div>
            {auditError && (
              <div className="mb-4 p-3 rounded-lg bg-red-50 border border-red-200 text-red-700 text-sm">
                {auditError}
              </div>
            )}
            {auditRows.length === 0 && !auditLoading ? (
              <div className="rounded-xl bg-stone-50 border border-stone-100 p-6 text-center">
                <p className="text-sm font-medium text-stone-800">
                  Audit is off
                </p>
                <p className="mt-1 text-xs text-stone-500">
                  A2A audit is off by default. No audit events have been recorded.
                </p>
              </div>
            ) : (
              <div className="overflow-x-auto">
                <table className="min-w-full divide-y divide-stone-100 text-sm">
                  <thead>
                    <tr className="text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">
                      <th className="py-2.5 pr-4">Time</th>
                      <th className="py-2.5 pr-4">From</th>
                      <th className="py-2.5 pr-4">To</th>
                      <th className="py-2.5 pr-4">Action</th>
                      <th className="py-2.5 pr-4">Outcome</th>
                      <th className="py-2.5 pr-4">Reason</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-stone-100">
                    {auditRows.map((row, idx) => (
                      <tr key={`${row.timestamp}-${idx}`} className="hover:bg-stone-50 transition-colors">
                        <td className="py-3 pr-4 font-mono text-xs text-stone-500">
                          {new Date(row.timestamp * 1000).toISOString()}
                        </td>
                        <td className="py-3 pr-4 font-medium text-stone-800">
                          {row.from_agent_id || '-'}
                        </td>
                        <td className="py-3 pr-4 font-medium text-stone-800">
                          {row.to_agent_id || '-'}
                        </td>
                        <td className="py-3 pr-4 font-mono text-xs text-stone-600">
                          {row.action || '-'}
                        </td>
                        <td className="py-3 pr-4 text-stone-600">
                          {formatStatus(row.outcome)}
                        </td>
                        <td className="py-3 pr-4 text-stone-500">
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
      </div>

      {/* Create / Edit Policy Modal */}
      {modalOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 backdrop-blur-[1px] p-4">
          <div className="bg-white rounded-xl border-0 shadow-modal max-w-2xl w-full max-h-[90vh] overflow-y-auto p-6">
            <h3 className="font-display text-lg font-semibold text-stone-900 mb-4">
              {editingPolicy ? `Edit A2APolicy: ${editingPolicy.name}` : 'Create A2APolicy'}
            </h3>
            {formError && (
              <div className="mb-4 p-3 rounded-lg bg-red-50 border border-red-200 text-red-700 text-sm">
                {formError}
              </div>
            )}
            <form onSubmit={handleSavePolicy} className="space-y-4">
              {!editingPolicy && (
                <div>
                  <label className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5">
                    Policy Name
                  </label>
                  <input
                    type="text"
                    value={policyName}
                    onChange={(e) => setPolicyName(e.target.value)}
                    placeholder="allow-team-chat"
                    className="block w-full rounded-lg border border-stone-200 bg-white px-3 py-2 text-sm text-stone-800 placeholder:text-stone-400 shadow-sm focus:border-primary-500 focus:ring-primary-500"
                    required
                  />
                </div>
              )}

              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <span className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">
                    Rules
                  </span>
                  <button
                    type="button"
                    onClick={() => setRules((prev) => [...prev, emptyRule()])}
                    className="text-xs font-medium text-primary-600 hover:underline"
                  >
                    + Add rule
                  </button>
                </div>
                {rules.map((rule, idx) => (
                  <div
                    key={idx}
                    className="rounded-xl border border-stone-200 bg-stone-50 p-4 space-y-3"
                  >
                    <div className="grid grid-cols-2 gap-3">
                      <div>
                        <label className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1">
                          Rule Name
                        </label>
                        <input
                          type="text"
                          value={rule.name}
                          onChange={(e) => updateRule(idx, { name: e.target.value })}
                          className="block w-full rounded-lg border border-stone-200 bg-white px-2.5 py-1.5 text-sm text-stone-800 shadow-sm focus:border-primary-500 focus:ring-primary-500"
                          required
                        />
                      </div>
                      <div>
                        <label className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1">
                          Effect
                        </label>
                        <select
                          value={rule.effect}
                          onChange={(e) =>
                            updateRule(idx, { effect: e.target.value as A2APolicyEffect })
                          }
                          className="block w-full rounded-lg border border-stone-200 bg-white px-2.5 py-1.5 text-sm text-stone-800 shadow-sm focus:border-primary-500 focus:ring-primary-500"
                        >
                          <option value="Allow">Allow</option>
                          <option value="Deny">Deny</option>
                        </select>
                      </div>
                    </div>
                    <div className="grid grid-cols-2 gap-3">
                      <div>
                        <label className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1">
                          From Team (optional)
                        </label>
                        <input
                          type="text"
                          value={rule.from?.team || ''}
                          onChange={(e) =>
                            updateRule(idx, { from: { ...rule.from, team: e.target.value } })
                          }
                          className="block w-full rounded-lg border border-stone-200 bg-white px-2.5 py-1.5 text-sm text-stone-800 shadow-sm focus:border-primary-500 focus:ring-primary-500"
                        />
                      </div>
                      <div>
                        <label className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1">
                          To Team (optional)
                        </label>
                        <input
                          type="text"
                          value={rule.to?.team || ''}
                          onChange={(e) =>
                            updateRule(idx, { to: { ...rule.to, team: e.target.value } })
                          }
                          className="block w-full rounded-lg border border-stone-200 bg-white px-2.5 py-1.5 text-sm text-stone-800 shadow-sm focus:border-primary-500 focus:ring-primary-500"
                        />
                      </div>
                    </div>
                    <div>
                      <span className="block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5">
                        Actions
                      </span>
                      <div className="flex flex-wrap gap-2.5">
                        {ALL_ACTIONS.map((act) => (
                          <Checkbox
                            key={act}
                            checked={(rule.actions || []).includes(act)}
                            onChange={() => toggleRuleAction(idx, act)}
                            label={<span className="text-xs font-normal">{act}</span>}
                          />
                        ))}
                      </div>
                    </div>
                  </div>
                ))}
              </div>

              <div className="flex justify-end gap-2 pt-3 border-t border-stone-100">
                <button
                  type="button"
                  onClick={() => setModalOpen(false)}
                  className="px-4 py-2 text-sm font-medium rounded-lg border border-stone-200 bg-white text-stone-700 hover:bg-stone-50 transition-colors"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 transition-colors"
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
