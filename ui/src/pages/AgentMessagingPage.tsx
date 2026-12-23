// Copyright Contributors to the kubeadp project

import React, { useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  a2aApi,
  type A2ADirectoryEntry,
  type A2APolicyItem,
  type A2APolicyRule,
} from '../api/client';
import ActivityList from '../components/messaging/ActivityList';
import RuleForm from '../components/messaging/RuleForm';
import RuleList from '../components/messaging/RuleList';
import WhoCanTalk from '../components/messaging/WhoCanTalk';
import { agentSide, emptyRule, ruleToForm, type RuleFormState } from '../components/messaging/form';
import { ruleSentence } from '../components/messaging/text';
import ConfirmDialog from '../components/ConfirmDialog';
import { ErrorState } from '../components/ErrorState';
import { TableSkeleton } from '../components/Skeleton';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';

const TABS = [
  { id: 'agents', label: 'Who Can Talk' },
  { id: 'rules', label: 'Rules' },
  { id: 'activity', label: 'Activity' },
] as const;
type TabId = (typeof TABS)[number]['id'];

interface RuleRef {
  policy: A2APolicyItem;
  index: number;
}

/** Shows `children` once the queries have answered, else their loading or error state. */
function Loaded({
  queries,
  resource,
  children,
}: {
  queries: Array<{ isLoading: boolean; error: unknown; refetch: () => unknown }>;
  resource: string;
  children: () => React.ReactNode;
}) {
  const failed = queries.find((q) => q.error);
  if (failed) {
    return (
      <ErrorState error={failed.error} resource={resource} onRetry={() => queries.forEach((q) => void q.refetch())} />
    );
  }
  if (queries.some((q) => q.isLoading)) return <TableSkeleton rows={4} cols={3} />;
  return <>{children()}</>;
}

export default function AgentMessagingPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [params, setParams] = useSearchParams();
  const tab: TabId = TABS.find((t) => t.id === params.get('tab'))?.id || 'agents';
  const [form, setForm] = useState<{ initial: RuleFormState; namespace: string; edit?: RuleRef } | null>(null);
  const [toDelete, setToDelete] = useState<RuleRef | null>(null);

  const directory = useQuery({
    queryKey: ['a2a-directory', namespace],
    queryFn: () => a2aApi.getDirectory(isAllNamespaces ? undefined : namespace),
  });
  const allNamespaces = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: isAllNamespaces,
  });
  const namespaces = isAllNamespaces ? allNamespaces.data?.namespaces || [] : [namespace];
  const policyQueries = useQueries({
    queries: namespaces.map((ns) => ({
      queryKey: ['a2a-policies', ns],
      queryFn: () => a2aApi.listPolicies(ns),
    })),
  });
  const policies = policyQueries.flatMap((q) => q.data?.items || []);
  const ruleQueries = [...(isAllNamespaces ? [allNamespaces] : []), ...policyQueries];
  const audit = useQuery({
    queryKey: ['a2a-audit', namespace],
    queryFn: () => a2aApi.getAudit(isAllNamespaces ? undefined : namespace, 200),
    enabled: tab === 'activity',
  });

  const showTab = (id: TabId) => setParams(id === 'agents' ? {} : { tab: id }, { replace: true });

  const addRule = (from?: A2ADirectoryEntry, to?: A2ADirectoryEntry) =>
    setForm({
      namespace: from?.namespace || (isAllNamespaces ? namespaces[0] || 'default' : namespace),
      initial: {
        ...emptyRule,
        ...(from && to
          ? {
              name: `${from.agent || from.name}-to-${to.agent || to.name}`.slice(0, 63).replace(/-+$/, ''),
              from: agentSide(from.agent || from.name),
              to: agentSide(to.agent || to.name),
            }
          : {}),
      },
    });

  // Replaces the rules of one stored object; without rules there is nothing left to keep.
  const store = async (policy: A2APolicyItem, rules: A2APolicyRule[]) => {
    if (rules.length) {
      await a2aApi.updatePolicy(policy.namespace, policy.name, { labels: policy.labels, spec: { rules } });
    } else {
      await a2aApi.deletePolicy(policy.namespace, policy.name);
    }
    await queryClient.invalidateQueries({ queryKey: ['a2a-policies'] });
  };

  const save = async (rule: A2APolicyRule, target: string) => {
    if (form?.edit) {
      const { policy, index } = form.edit;
      await store(policy, policy.spec.rules.map((r, i) => (i === index ? rule : r)));
    } else {
      await a2aApi.createPolicy(target, { name: rule.name, spec: { rules: [rule] } });
      await queryClient.invalidateQueries({ queryKey: ['a2a-policies'] });
    }
    addToast(`Rule ${rule.name} saved`, 'success');
  };

  const remove = async ({ policy, index }: RuleRef) => {
    setToDelete(null);
    try {
      await store(policy, policy.spec.rules.filter((_, i) => i !== index));
      addToast(`Rule ${policy.spec.rules[index].name} deleted`, 'success');
    } catch (e) {
      addToast(e instanceof Error ? e.message : 'The rule could not be deleted', 'error');
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="font-display text-2xl font-bold text-stone-900">Agent Messaging</h1>
          <p className="mt-1 text-sm text-stone-500">
            See which agents can message each other, what was sent, and what was refused.
          </p>
        </div>
        <button
          type="button"
          onClick={() => addRule()}
          className="rounded-lg bg-primary-600 px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-primary-700"
        >
          Add Rule
        </button>
      </div>

      <div className="tabbar">
        <nav className="tabbar-nav" aria-label="Tabs">
          {TABS.map((t) => (
            <button
              key={t.id}
              type="button"
              onClick={() => showTab(t.id)}
              className={`tab ${tab === t.id ? 'tab-active' : ''}`}
              aria-current={tab === t.id ? 'page' : undefined}
            >
              {t.label}
            </button>
          ))}
        </nav>
      </div>

      {tab === 'agents' && (
        <Loaded queries={[directory, ...ruleQueries]} resource="agents">
          {() => <WhoCanTalk directory={directory.data?.entries || []} policies={policies} onAddRule={addRule} />}
        </Loaded>
      )}
      {tab === 'rules' && (
        <Loaded queries={ruleQueries} resource="rules">
          {() => (
            <RuleList
              policies={policies}
              onEdit={(policy, index) =>
                setForm({
                  namespace: policy.namespace,
                  initial: ruleToForm(policy.spec.rules[index]),
                  edit: { policy, index },
                })
              }
              onDelete={(policy, index) => setToDelete({ policy, index })}
            />
          )}
        </Loaded>
      )}
      {tab === 'activity' && (
        <Loaded queries={[audit]} resource="activity">
          {() => audit.data && <ActivityList audit={audit.data} onShowRules={() => showTab('rules')} />}
        </Loaded>
      )}

      {form && (
        <RuleForm
          mode={form.edit ? 'edit' : 'create'}
          namespace={form.namespace}
          namespaces={namespaces}
          initial={form.initial}
          onClose={() => setForm(null)}
          onSave={save}
        />
      )}
      <ConfirmDialog
        open={!!toDelete}
        title="Delete Rule"
        message={
          toDelete ? `Delete this rule? "${ruleSentence(toDelete.policy.spec.rules[toDelete.index])}"` : ''
        }
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => toDelete && void remove(toDelete)}
        onCancel={() => setToDelete(null)}
      />
    </div>
  );
}
