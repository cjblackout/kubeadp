// Copyright Contributors to the kubeadp project
// The Messaging console: a policy table, the principal directory and the
// audit log, with Test Access and the rule form on top.

import React, { useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  a2aApi,
  type A2AAuditEntry,
  type A2ADirectoryEntry,
  type A2APolicyAction,
  type A2APolicyItem,
  type A2APolicyRule,
} from '../api/client';
import ConfirmDialog from '../components/ConfirmDialog';
import { DisplayName } from '../components/DisplayName';
import EmptyState, { MessagingIcon } from '../components/EmptyState';
import { ErrorState } from '../components/ErrorState';
import { TableSkeleton } from '../components/Skeleton';
import {
  ResourceTable,
  RowActionButton,
  EditActionIcon,
  DeleteActionIcon,
  type ResourceColumn,
} from '../components/ResourceTable';
import Select from '../components/Select';
import CopyButton from '../components/CopyButton';
import TimeAgo from '../components/TimeAgo';
import RuleDetail from '../components/messaging/RuleDetail';
import RuleForm, { type RuleFormInitial } from '../components/messaging/RuleForm';
import TestAccessPanel, { type TestAccessPrefill } from '../components/messaging/TestAccessPanel';
import {
  ActionChips,
  ConditionCell,
  EffectBadge,
  OriginCell,
  RuleName,
  SelectorChips,
  StateBadge,
  StatusCell,
  AnyChip,
  Chip,
} from '../components/messaging/chips';
import {
  ACTIONS,
  ACTION_IDS,
  AUDIT_RESULTS,
  isAllActions,
  isLineagePolicy,
  parseRuleRef,
  reasonLabel,
  auditResult,
  ruleOrigin,
  selectorValues,
  selectorToAttributes,
  entryToSelector,
  type SelAttribute,
} from '../components/messaging/model';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { formatFullTime } from '../utils/time';

const TABS = [
  { id: 'rules', label: 'Rules' },
  { id: 'principals', label: 'Principals' },
  { id: 'audit', label: 'Audit Log' },
] as const;
type TabId = (typeof TABS)[number]['id'];

/** Old tab ids still resolve to the matching tab. */
function resolveTab(raw: string | null): TabId {
  switch (raw) {
    case 'principals':
    case 'agents':
      return 'principals';
    case 'audit':
    case 'activity':
      return 'audit';
    default:
      return 'rules';
  }
}

const EFFECT_FILTERS = ['Allow', 'Deny'];
const ORIGIN_FILTERS = ['Custom', 'System'];
const STATE_FILTERS = ['Ready', 'Running', 'Not Ready', 'Queued', 'Failed'];

/** One rule row: a real rule or the fixed Default (default deny) row. */
type RuleRow =
  | { kind: 'rule'; policy: A2APolicyItem; index: number }
  | { kind: 'default' };

function originOf(policy: A2APolicyItem) {
  return ruleOrigin(policy).kind === 'custom' ? 'Custom' : 'System';
}

function ruleSearchText(row: RuleRow, policy: A2APolicyItem | undefined, rule: A2APolicyRule | undefined): string {
  if (!policy || !rule) return '';
  return [
    rule.name,
    `${policy.namespace}/${policy.name}`,
    rule.effect,
    ...selectorValues(rule.from),
    ...selectorValues(rule.to),
    ...(isAllActions(rule.actions) ? ['all'] : rule.actions ?? []),
    rule.when ?? '',
  ]
    .join(' ')
    .toLowerCase();
}

// displayNameFor returns the human readable name of a run's principal from the
// directory entries, or undefined when the run names no object or none has a
// display name. The object name is always shown too; the display name only
// augments it.
function displayNameFor(run?: { kind: string; name: string; namespace?: string }, entries?: Array<{ namespace: string; name: string; displayName?: string }>) {
  if (!run || !entries) return undefined;
  const match = entries.find((e) => e.name === run.name && e.namespace === run.namespace);
  if (match && match.displayName && match.displayName !== match.name) {
    return match.displayName;
  }
  return undefined;
}

function runRefCell(run?: { kind: string; name: string; namespace?: string }, agent?: string, displayName?: string) {
  return (
    <span className="block min-w-0">
      <span className="block truncate font-mono text-[13px] text-stone-900">
        {run ? <DisplayName name={run.name} displayName={displayName} /> : '—'}
      </span>
      {(agent || run?.kind) && (
        <span className="block truncate text-[11px] text-stone-500">
          {[run?.kind, agent].filter(Boolean).join(' · ')}
        </span>
      )}
    </span>
  );
}

export default function AgentMessagingPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [params, setParams] = useSearchParams();
  const tab: TabId = resolveTab(params.get('tab'));

  const setParam = (key: string, value: string | null) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };
  const showTab = (id: TabId) => setParam('tab', id === 'rules' ? null : id);

  // The rule form (create or edit) and the delete confirmation.
  const [form, setForm] = useState<{
    initial: RuleFormInitial;
    namespace: string;
    edit?: { policy: A2APolicyItem; index: number };
  } | null>(null);
  const [testAccess, setTestAccess] = useState<TestAccessPrefill | null>(null);
  const [toDelete, setToDelete] = useState<{ policy: A2APolicyItem; index: number } | null>(null);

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
    enabled: tab === 'audit',
  });

  // Filters live in the URL so links and the browser history work.
  const search = params.get('search') || '';
  const fEffect = params.get('effect') || '';
  const fAction = params.get('action') || '';
  const fTeam = params.get('team') || '';
  const fOrigin = params.get('origin') || '';
  const fNs = params.get('ns') || '';
  const fRule = params.get('rule') || '';
  const fResult = params.get('result') || '';
  const fPrincipal = params.get('principal') || '';
  const fType = params.get('type') || '';
  const fState = params.get('state') || '';
  const showJobRules = params.get('jobrules') === '1';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const pageSize = Number(params.get('pagesize')) || 50;

  const lineageCount = policies.filter(isLineagePolicy).length;

  // ---- Rules ----------------------------------------------------------
  const rulesRows = useMemo<RuleRow[]>(() => {
    const rows: RuleRow[] = [];
    for (const policy of policies) {
      if (!showJobRules && isLineagePolicy(policy)) continue;
      policy.spec.rules.forEach((_, index) => {
        rows.push({ kind: 'rule', policy, index });
      });
    }
    return rows;
  }, [policies, showJobRules]);

  const filteredRules = useMemo(() => {
    const q = search.trim().toLowerCase();
    return rulesRows.filter((row) => {
      if (row.kind !== 'rule') return false;
      const { policy, index } = row;
      const rule = policy.spec.rules[index];
      if (fEffect && rule.effect !== fEffect) return false;
      if (fAction && !(isAllActions(rule.actions) || (rule.actions ?? []).includes(fAction as A2APolicyAction)))
        return false;
      if (fTeam) {
        const origin = ruleOrigin(policy);
        const named =
          selectorValues(rule.from).some((v) => v === `team: ${fTeam}`) ||
          selectorValues(rule.to).some((v) => v === `team: ${fTeam}`) ||
          (origin.kind === 'team' && origin.name === fTeam);
        if (!named) return false;
      }
      if (fOrigin && originOf(policy) !== fOrigin) return false;
      if (isAllNamespaces && fNs && policy.namespace !== fNs) return false;
      if (q && !ruleSearchText(row, policy, rule).includes(q)) return false;
      return true;
    });
  }, [rulesRows, search, fEffect, fAction, fTeam, fOrigin, fNs, isAllNamespaces]);

  const ruleColumns = useMemo<ResourceColumn<RuleRow>[]>(() => {
    const nameCol: ResourceColumn<RuleRow> = {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      sortValue: (row) => (row.kind === 'rule' ? row.policy.spec.rules[row.index].name : null),
      render: (row) => {
        if (row.kind !== 'rule') {
          return (
            <span className="block min-w-0">
              <span className="block font-mono text-[13px] font-medium text-stone-900">Default</span>
              <span className="block text-[11px] text-stone-500">default deny</span>
            </span>
          );
        }
        return <RuleName policy={row.policy} rule={row.policy.spec.rules[row.index]} />;
      },
    };
    const cols: ResourceColumn<RuleRow>[] = [
      nameCol,
      {
        key: 'effect',
        label: 'Effect',
        mobileRole: 'state',
        sortValue: (row) => (row.kind === 'rule' ? row.policy.spec.rules[row.index].effect : 'Deny'),
        render: (row) => {
          const effect = row.kind === 'rule' ? row.policy.spec.rules[row.index].effect : 'Deny';
          return <EffectBadge effect={effect} />;
        },
      },
      {
        key: 'source',
        label: 'Source',
        mobileLabel: 'From',
        render: (row) =>
          row.kind === 'rule' ? <SelectorChips selector={row.policy.spec.rules[row.index].from} /> : <AnyChip />,
      },
      {
        key: 'destination',
        label: 'Destination',
        mobileLabel: 'To',
        hideBelow: 'lg',
        render: (row) =>
          row.kind === 'rule' ? <SelectorChips selector={row.policy.spec.rules[row.index].to} /> : <AnyChip />,
      },
      {
        key: 'actions',
        label: 'Actions',
        mobileLabel: 'Actions',
        render: (row) =>
          row.kind === 'rule' ? <ActionChips actions={row.policy.spec.rules[row.index].actions} /> : <Chip text="All" />,
      },
      {
        key: 'condition',
        label: 'Condition',
        mobileRole: 'hidden',
        hideBelow: 'xl',
        render: (row) =>
          row.kind === 'rule' ? <ConditionCell value={row.policy.spec.rules[row.index].when} /> : <span className="text-stone-400">—</span>,
      },
      {
        key: 'origin',
        label: 'Origin',
        mobileRole: 'hidden',
        hideBelow: 'lg',
        render: (row) =>
          row.kind === 'rule' ? <OriginCell policy={row.policy} /> : <span className="text-[13px] text-stone-700">System</span>,
      },
      {
        key: 'status',
        label: 'Status',
        mobileLabel: 'Status',
        hideBelow: 'md',
        render: (row) =>
          row.kind === 'rule' ? (
            <StatusCell policy={row.policy} rule={row.policy.spec.rules[row.index]} />
          ) : (
            <span className="font-medium text-stone-500">Active</span>
          ),
      },
    ];
    return cols;
  }, []);

  const rulesTotal = filteredRules.length + 1; // + the fixed Default row
  const rulesPages = Math.max(1, Math.ceil(rulesTotal / pageSize));
  const rulesPage = Math.min(page, rulesPages);
  const [rulesStart, rulesEnd] = useMemo(() => {
    const start = (rulesPage - 1) * pageSize;
    const sliced = filteredRules.slice(start, start + pageSize);
    // The Default row is the last row of the last page and never filtered away.
    const includeDefault = start + pageSize >= rulesTotal;
    return [sliced, includeDefault] as const;
  }, [filteredRules, rulesPage, pageSize, rulesTotal]);

  const displayRules: RuleRow[] = rulesEnd ? [...rulesStart, { kind: 'default' }] : rulesStart;

  const save = async (rule: A2APolicyRule, target: string) => {
    if (form?.edit) {
      const { policy, index } = form.edit;
      const rules = policy.spec.rules.map((r, i) => (i === index ? rule : r));
      if (rules.length) {
        // The generation guards against a concurrent edit: a stale value is
        // refused with 409 and the message is shown by the form.
        await a2aApi.updatePolicy(policy.namespace, policy.name, {
          generation: policy.generation,
          labels: policy.labels,
          spec: { rules },
        });
      } else {
        await a2aApi.deletePolicy(policy.namespace, policy.name);
      }
    } else {
      await a2aApi.createPolicy(target, { name: rule.name, spec: { rules: [rule] } });
    }
    await queryClient.invalidateQueries({ queryKey: ['a2a-policies'] });
    addToast(`Rule ${rule.name} saved`, 'success');
  };

  const openEdit = (policy: A2APolicyItem, index: number) => {
    const rule = policy.spec.rules[index];
    setForm({
      namespace: policy.namespace,
      edit: { policy, index },
      initial: ruleFormInitial(rule),
    });
  };

  const remove = async ({ policy, index }: { policy: A2APolicyItem; index: number }) => {
    setToDelete(null);
    try {
      const rules = policy.spec.rules.filter((_, i) => i !== index);
      if (rules.length) {
        await a2aApi.updatePolicy(policy.namespace, policy.name, {
          generation: policy.generation,
          labels: policy.labels,
          spec: { rules },
        });
      } else {
        await a2aApi.deletePolicy(policy.namespace, policy.name);
      }
      await queryClient.invalidateQueries({ queryKey: ['a2a-policies'] });
      addToast(`Rule ${policy.spec.rules[index].name} deleted`, 'success');
    } catch (e) {
      addToast(e instanceof Error ? e.message : 'The rule could not be deleted', 'error');
    }
  };

  const openCreate = (prefill?: { from?: string; to?: string; deniedActions?: string[] }) => {
    const ns = isAllNamespaces ? namespaces[0] || 'default' : namespace;
    let initial: RuleFormInitial = emptyRuleForm();
    if (prefill?.from || prefill?.to) {
      const from = directory.data?.entries.find((e) => `${e.namespace}/${e.name}` === prefill.from);
      const to = directory.data?.entries.find((e) => `${e.namespace}/${e.name}` === prefill.to);
      initial = {
        ...emptyRuleForm(),
        name: suggestRuleName(from?.agent || from?.name, to?.agent || to?.name),
        from: selectorToAttributes(entryToSelector(from)),
        to: selectorToAttributes(entryToSelector(to)),
        actions: (prefill.deniedActions ?? []).filter((a) => ACTION_IDS.includes(a)) as A2APolicyAction[],
      };
    }
    setForm({ namespace: ns, initial });
  };

  // ---- Principals -----------------------------------------------------
  const principals = directory.data?.entries || [];
  const filteredPrincipals = useMemo(() => {
    const q = search.trim().toLowerCase();
    return principals.filter((e) => {
      const type = e.kind ?? (e.agent ? 'agent' : undefined);
      if (fType && type !== fType) return false;
      if (fTeam && e.team !== fTeam) return false;
      if (fState) {
        const label = stateLabel(e.state);
        if (label !== fState) return false;
      }
      if (fPrincipal) {
        const s = fPrincipal.toLowerCase();
        if (!e.name.toLowerCase().includes(s) && !e.displayName?.toLowerCase().includes(s) && !e.agent?.toLowerCase().includes(s) && !e.team?.toLowerCase().includes(s))
          return false;
      }
      if (q && !`${e.name} ${e.displayName ?? ''} ${e.agent ?? ''} ${e.team ?? ''} ${(e.hosts ?? []).join(' ')}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [principals, search, fType, fTeam, fState, fPrincipal]);

  const principalColumns = useMemo<ResourceColumn<A2ADirectoryEntry>[]>(
    () => [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (e) => e.name,
        render: (e) => {
          const type = e.kind ?? (e.agent ? 'agent' : undefined);
          const to =
            type === 'job' ? `/jobs/${e.namespace}/${encodeURIComponent(e.name)}` : type === 'session' ? `/sessions/${e.namespace}/${encodeURIComponent(e.name)}` : `/agents/${e.namespace}/${encodeURIComponent(e.agent || e.name)}`;
          return (
            <span className="block min-w-0">
              <Link to={to} className="block truncate font-mono text-[13px] text-stone-900 hover:text-primary-600 hover:underline">
                <DisplayName name={e.name} displayName={e.displayName} />
              </Link>
              {e.agent && e.agent !== e.name && (
                <span className="block truncate font-mono text-[11px] text-stone-500">{e.agent}</span>
              )}
            </span>
          );
        },
      },
      { key: 'type', label: 'Type', mobileRole: 'meta', mobileLabel: 'Type', sortValue: (e) => e.kind ?? '', render: (e) => (e.kind ?? (e.agent ? 'agent' : '—')) },
      { key: 'agent', label: 'Agent', hideBelow: 'lg', mobileRole: 'hidden', render: (e) => <span className="text-[13px] text-stone-700">{e.agent || '—'}</span> },
      {
        key: 'team',
        label: 'Team',
        mobileRole: 'meta',
        mobileLabel: 'Team',
        sortValue: (e) => e.team ?? '',
        render: (e) =>
          e.team ? (
            <Link to={`/teams/${e.namespace}/${encodeURIComponent(e.team)}`} className="text-[13px] text-primary-600 hover:underline">
              {e.team}
            </Link>
          ) : (
            <span className="text-stone-400">—</span>
          ),
      },
      { key: 'hosts', label: 'Hosts', hideBelow: 'lg', mobileRole: 'hidden', render: (e) => <span className="text-[13px] text-stone-700">{(e.hosts ?? []).join(', ') || '—'}</span> },
      { key: 'engine', label: 'Engine', hideBelow: 'xl', mobileRole: 'hidden', render: (e) => <span className="text-[13px] text-stone-700">{e.engine || '—'}</span> },
      { key: 'sa', label: 'Service Account', hideBelow: 'xl', mobileRole: 'hidden', render: (e) => <span className="font-mono text-[12px] text-stone-700">{e.serviceAccountName || '—'}</span> },
      { key: 'state', label: 'State', mobileRole: 'state', sortValue: (e) => e.state ?? '', render: (e) => <StateBadge state={e.state} /> },
    ],
    []
  );

  // ---- Audit ----------------------------------------------------------
  const auditData = audit.data;
  const filteredAudit = useMemo(() => {
    const rows = auditData?.rows || [];
    const q = search.trim().toLowerCase();
    const rq = fRule.trim().toLowerCase();
    return rows.filter((e) => {
      const result = auditResult(e);
      if (fResult && result !== fResult) return false;
      if (fPrincipal) {
        const s = fPrincipal.toLowerCase();
        if (!e.fromAgentId.toLowerCase().includes(s) && !e.toAgentId.toLowerCase().includes(s)) return false;
      }
      if (rq && !(e.rule ?? '').toLowerCase().includes(rq)) return false;
      if (q) {
        const text = `${e.fromAgentId} ${e.toAgentId} ${e.fromRun?.name ?? ''} ${displayNameFor(e.fromRun, principals) ?? ''} ${e.toRun?.name ?? ''} ${displayNameFor(e.toRun, principals) ?? ''} ${e.messageId} ${e.channel ?? ''} ${reasonLabel(e.reason)} ${e.rule ?? ''}`.toLowerCase();
        if (!text.includes(q)) return false;
      }
      return true;
    });
  }, [auditData, search, fResult, fPrincipal, fRule, principals]);

  const auditColumns = useMemo<ResourceColumn<A2AAuditEntry>[]>(
    () => [
      {
        key: 'time',
        label: 'Time',
        mobileRole: 'meta',
        mobileLabel: 'Time',
        render: (e) => (
          <span className="text-[13px] text-stone-700" title={formatFullTime(new Date(e.timestamp * 1000))}>
            <TimeAgo date={new Date(e.timestamp * 1000)} />
          </span>
        ),
      },
      {
        key: 'source',
        label: 'Source',
        mobileLabel: 'From',
        mobileRole: 'name',
        sortValue: (e) => e.fromAgentId,
        render: (e) =>
          runRefCell(e.fromRun, e.fromRun?.agent, displayNameFor(e.fromRun, principals)),
      },
      {
        key: 'destination',
        label: 'Destination',
        mobileLabel: 'To',
        render: (e) => runRefCell(e.toRun, e.toRun?.agent, displayNameFor(e.toRun, principals)),
      },
      { key: 'result', label: 'Result', mobileRole: 'state', sortValue: (e) => auditResult(e), render: (e) => <span className="text-[13px] font-medium text-stone-800">{auditResult(e)}</span> },
      { key: 'reason', label: 'Reason', hideBelow: 'lg', render: (e) => <span className="text-[13px] text-stone-700">{reasonLabel(e.reason)}</span> },
      {
        key: 'rule',
        label: 'Rule',
        hideBelow: 'lg',
        render: (e) => {
          if (!e.rule) return <span className="text-stone-400">—</span>;
          const ref = parseRuleRef(e.rule);
          const searchFor = ref ? ref.rule : e.rule;
          return (
            <Link
              to={`/messaging?tab=rules&search=${encodeURIComponent(searchFor)}`}
              className="font-mono text-[12px] text-primary-600 hover:underline"
              title={e.rule}
            >
              <span className="block max-w-[140px] truncate">{e.rule}</span>
            </Link>
          );
        },
      },
      { key: 'channel', label: 'Channel', hideBelow: 'xl', mobileRole: 'hidden', render: (e) => <span className="font-mono text-[12px] text-stone-700">{e.channel || '—'}</span> },
      { key: 'size', label: 'Size', hideBelow: 'xl', align: 'right', mobileRole: 'hidden', render: (e) => <span className="font-mono text-[12px] text-stone-700">{e.messageSize ?? '—'}</span> },
      {
        key: 'messageId',
        label: 'Message ID',
        hideBelow: 'xl',
        render: (e) => (
          <span className="inline-flex items-center gap-1">
            <span className="max-w-[120px] truncate font-mono text-[12px] text-stone-700" title={e.messageId}>
              {e.messageId}
            </span>
            <CopyButton text={e.messageId} />
          </span>
        ),
      },
    ],
    [principals]
  );

  const rulesLoading = ruleQueries.some((q) => q.isLoading);
  const rulesError = ruleQueries.find((q) => q.error);
  const principalsLoading = directory.isLoading;
  const auditLoading = audit.isLoading;

  const hasAnyFilters = Boolean(search || fEffect || fAction || fTeam || fOrigin || fNs || fRule || fResult || fPrincipal || fType || fState);
  const clearFilters = () => {
    const next = new URLSearchParams(params);
    for (const k of ['search', 'effect', 'action', 'team', 'origin', 'ns', 'rule', 'result', 'principal', 'type', 'state', 'page']) next.delete(k);
    setParams(next, { replace: true });
  };

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="font-display text-2xl font-bold text-stone-900">Messaging</h1>
          <p className="mt-1 text-sm text-stone-500">Access policies for traffic between agents, sessions and jobs.</p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setTestAccess({})}
            className="rounded-lg border border-stone-200 bg-white px-4 py-2 text-sm font-medium text-stone-700 shadow-sm hover:bg-stone-50"
          >
            Test Access
          </button>
          <button
            type="button"
            onClick={() => openCreate()}
            className="rounded-lg bg-primary-600 px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-primary-700"
          >
            Create Rule
          </button>
        </div>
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

      {tab === 'rules' && (
        <div className="space-y-3">
          <Toolbar>
            <SearchInput value={search} onChange={(v) => setParam('search', v || null)} placeholder="Search name or selector" />
            <Select size="sm" aria-label="Effect" placeholder="Effect" options={EFFECT_FILTERS.map((e) => ({ value: e, label: e }))} value={fEffect} onChange={(v) => setParam('effect', v || null)} className="w-28" />
            <Select size="sm" aria-label="Action" placeholder="Action" options={ACTIONS.map((a) => ({ value: a.id, label: a.id }))} value={fAction} onChange={(v) => setParam('action', v || null)} className="w-32" />
            <Select size="sm" aria-label="Team" placeholder="Team" options={teamOptions(ruleTeams(policies))} value={fTeam} onChange={(v) => setParam('team', v || null)} className="w-32" />
            <Select size="sm" aria-label="Origin" placeholder="Origin" options={ORIGIN_FILTERS.map((o) => ({ value: o, label: o }))} value={fOrigin} onChange={(v) => setParam('origin', v || null)} className="w-28" />
            {isAllNamespaces && (
              <Select size="sm" aria-label="Namespace" placeholder="Namespace" options={namespaces.map((n) => ({ value: n, label: n }))} value={fNs} onChange={(v) => setParam('ns', v || null)} className="w-32" />
            )}
            {hasAnyFilters && (
              <button type="button" onClick={clearFilters} className="text-xs font-medium text-primary-600 hover:underline">
                Clear
              </button>
            )}
            {lineageCount > 0 && (
              <label className="flex items-center gap-1.5 text-sm text-stone-700">
                <input type="checkbox" className="rounded border-stone-300 text-primary-600 focus:ring-primary-500" checked={showJobRules} onChange={() => setParam('jobrules', showJobRules ? null : '1')} />
                <span>Show Job Rules ({lineageCount})</span>
              </label>
            )}
          </Toolbar>
          <p className="text-sm text-stone-500">Deny rules take precedence over allow rules. Traffic without a matching allow rule is denied.</p>
          {rulesError ? (
            <ErrorState error={rulesError.error} resource="rules" onRetry={() => ruleQueries.forEach((q) => void q.refetch())} />
          ) : (
            <ResourceTable
              rows={displayRules}
              columns={ruleColumns}
              getRowKey={(row) => (row.kind === 'default' ? '__default__' : `${row.policy.namespace}/${row.policy.name}/${row.index}`)}
              isLoading={rulesLoading}
              emptyState={
                <EmptyState icon={<MessagingIcon />} title="No Rules" description="Create a rule to allow traffic. Everything not allowed is denied." />
              }
              serverSort
              rowActions={(row) =>
                row.kind === 'rule' && originOf(row.policy) === 'Custom' ? (
                  <>
                    <RowActionButton title="Edit rule" onClick={() => openEdit(row.policy, row.index)}>
                      <EditActionIcon />
                    </RowActionButton>
                    <RowActionButton title="Delete rule" variant="danger" onClick={() => setToDelete({ policy: row.policy, index: row.index })}>
                      <DeleteActionIcon />
                    </RowActionButton>
                  </>
                ) : null
              }
              renderExpanded={(row) =>
                row.kind === 'rule' ? <RuleDetail policy={row.policy} rule={row.policy.spec.rules[row.index]} /> : null
              }
              isExpandable={(row) => row.kind === 'rule'}
              ariaLabel="Rules"
              pagination={{
                page: rulesPage,
                pageSize,
                totalCount: rulesTotal,
                hasMore: rulesPage < rulesPages,
                onPageChange: (p) => setParam('page', p === 1 ? null : String(p)),
                onPageSizeChange: (size) => setParam('pagesize', size === 50 ? null : String(size)),
                pageSizeOptions: [50, 100, 250],
              }}
            />
          )}
        </div>
      )}

      {tab === 'principals' && (
        <div className="space-y-3">
          <Toolbar>
            <SearchInput value={search} onChange={(v) => setParam('search', v || null)} placeholder="Search principals" />
            <Select size="sm" aria-label="Type" placeholder="Type" options={['agent', 'session', 'job'].map((t) => ({ value: t, label: t }))} value={fType} onChange={(v) => setParam('type', v || null)} className="w-32" />
            <Select size="sm" aria-label="Team" placeholder="Team" options={teamOptions(principals.map((e) => e.team).filter(Boolean) as string[])} value={fTeam} onChange={(v) => setParam('team', v || null)} className="w-32" />
            <Select size="sm" aria-label="State" placeholder="State" options={STATE_FILTERS.map((s) => ({ value: s, label: s }))} value={fState} onChange={(v) => setParam('state', v || null)} className="w-32" />
            {hasAnyFilters && (
              <button type="button" onClick={clearFilters} className="text-xs font-medium text-primary-600 hover:underline">
                Clear
              </button>
            )}
          </Toolbar>
          {directory.error ? (
            <ErrorState error={directory.error as Error} resource="principals" onRetry={() => void directory.refetch()} />
          ) : (
            <ResourceTable
              rows={filteredPrincipals}
              columns={principalColumns}
              getRowKey={(e) => `${e.namespace}/${e.name}`}
              isLoading={principalsLoading}
              emptyState={<EmptyState icon={<MessagingIcon />} title="No Principals" description="Active agents, sessions and jobs appear here." />}
              serverSort
              rowActions={(e) => (
                <RowActionButton title="Test Access" onClick={() => setTestAccess({ from: `${e.namespace}/${e.name}` })}>
                  <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M9 11l3 3L22 4" />
                    <path d="M21 12v7a2 2 0 01-2 2H5a2 2 0 01-2-2V5a2 2 0 012-2h11" />
                  </svg>
                </RowActionButton>
              )}
              ariaLabel="Principals"
            />
          )}
        </div>
      )}

      {tab === 'audit' && (
        <div className="space-y-3">
          <Toolbar>
            <SearchInput value={search} onChange={(v) => setParam('search', v || null)} placeholder="Search entries" />
            <Select size="sm" aria-label="Result" placeholder="Result" options={AUDIT_RESULTS.map((r) => ({ value: r, label: r }))} value={fResult} onChange={(v) => setParam('result', v || null)} className="w-32" />
            <SearchInput value={fPrincipal} onChange={(v) => setParam('principal', v || null)} placeholder="Source or Destination" className="w-52" />
            <SearchInput value={fRule} onChange={(v) => setParam('rule', v || null)} placeholder="Rule" className="w-48" />
            {hasAnyFilters && (
              <button type="button" onClick={clearFilters} className="text-xs font-medium text-primary-600 hover:underline">
                Clear
              </button>
            )}
          </Toolbar>
          {auditData && !auditData.enabled ? (
            <EmptyState
              icon={<MessagingIcon />}
              title="Audit Logging Disabled"
              description="Enable it in the configuration to record message metadata."
              action={{ label: 'Open Configuration', to: '/config' }}
            />
          ) : auditData && auditData.rows.length > 0 ? (
            <div className="space-y-2">
              {auditData.truncated && (
                <p className="text-xs text-stone-500">
                  Showing the latest {auditData.rows.length} of {auditData.total} entries.
                </p>
              )}
              <ResourceTable
                rows={filteredAudit}
                columns={auditColumns}
                getRowKey={(e) => `${e.timestamp}-${e.messageId}`}
                emptyState={
                  <EmptyState icon={<MessagingIcon />} title="No Entries" description="No audit entries match the filters." />
                }
                serverSort
                ariaLabel="Audit Log"
              />
            </div>
          ) : (
            <EmptyState icon={<MessagingIcon />} title="No Entries" description="No audit entries recorded." />
          )}
        </div>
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
      {testAccess && (
        <TestAccessPanel
          entries={principals}
          defaultNamespace={isAllNamespaces ? namespaces[0] || 'default' : namespace}
          prefill={testAccess}
          onClose={() => setTestAccess(null)}
          onCreateRule={(p) => {
            setTestAccess(null);
            openCreate(p);
          }}
        />
      )}
      <ConfirmDialog
        open={!!toDelete}
        title="Delete Rule"
        message={
          toDelete
            ? `Delete the rule "${toDelete.policy.spec.rules[toDelete.index].name}" from ${toDelete.policy.namespace}/${toDelete.policy.name}?`
            : ''
        }
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => toDelete && void remove(toDelete)}
        onCancel={() => setToDelete(null)}
      />
    </div>
  );
}

function ruleFormInitial(rule: A2APolicyRule): RuleFormInitial {
  return {
    name: rule.name,
    effect: rule.effect,
    from: selectorToAttributes(rule.from),
    to: selectorToAttributes(rule.to),
    actions: rule.actions ?? [],
    when: rule.when ?? '',
    ttl: rule.ttl ?? '',
  };
}

function emptyRuleForm(): RuleFormInitial {
  return { name: '', effect: 'Allow', from: [], to: [], actions: [], when: '', ttl: '' };
}

function suggestRuleName(from?: string, to?: string): string {
  if (!from || !to) return '';
  return `${from}-to-${to}`.slice(0, 63).replace(/-+$/, '');
}

function stateLabel(state?: string): string {
  const map: Record<string, string> = {
    ready: 'Ready',
    running: 'Running',
    active: 'Running',
    notready: 'Not Ready',
    pending: 'Queued',
    queued: 'Queued',
    failed: 'Failed',
  };
  return state ? map[state] ?? state : '';
}

function teamOptions(list: string[]): { value: string; label: string }[] {
  return Array.from(new Set(list.filter(Boolean))).sort().map((t) => ({ value: t, label: t }));
}

/** Team names that appear in any rule selector or as the owner of a policy. */
function ruleTeams(policies: A2APolicyItem[]): string[] {
  const set = new Set<string>();
  for (const p of policies) {
    const origin = ruleOrigin(p);
    if (origin.kind === 'team') set.add(origin.name);
    for (const r of p.spec.rules) {
      for (const v of [...selectorValues(r.from), ...selectorValues(r.to)]) {
        if (v.startsWith('team: ')) set.add(v.slice('team: '.length));
      }
    }
  }
  return Array.from(set);
}

function Toolbar({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      {children}
    </div>
  );
}

function SearchInput({
  value,
  onChange,
  placeholder,
  className,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
  className?: string;
}) {
  return (
    <div className={`relative ${className ?? 'w-56'}`}>
      <svg
        className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-stone-400"
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="2"
        aria-hidden="true"
      >
        <circle cx="11" cy="11" r="8" />
        <path d="M21 21l-4.35-4.35" strokeLinecap="round" />
      </svg>
      <input
        className="block w-full rounded-lg border border-stone-200 bg-white py-2 pl-8 pr-3 text-sm text-stone-800 shadow-sm placeholder:text-stone-400 focus:border-primary-500 focus:ring-primary-500"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        aria-label={placeholder}
      />
    </div>
  );
}
