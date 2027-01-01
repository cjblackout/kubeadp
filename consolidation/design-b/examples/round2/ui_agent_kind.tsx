// Design B (Round 2) — THIN EDGES Console Agent Detail & Form Description
//
// Replaced files (script-counted exclusive lines):
//   ui/src/pages/AgentDetailPage.tsx          1,208L  [TARGET]
//   ui/src/components/AgentForm.tsx             477L  [TARGET]
//   ui/src/components/AgentWorkerTabs.tsx       765L  [ONLY]
//   ui/src/components/QuotaPanel.tsx            646L  [ONLY]
//   ui/src/components/TerminalPanel.tsx         249L  [ONLY]
//   ui/src/components/AgentTemplateCard.tsx      60L  [ONLY]
//   ui/src/components/AgentPodLogsViewer.tsx     57L  [ONLY]
//   TOTAL exclusive lines:                    3,462L
//
// Central rule: ONE `AGENT_KIND_SPEC` describes list columns, detail tabs,
// header actions, and form sections. Generic `ResourceDetailPage<T>` and
// `SchemaForm<T>` (existing FormShell + /api/v1/schemas/{kind}) render the
// chrome. ONLY truly agent-specific views (QuotaPanel, AgentWorkerTabs,
// TerminalPanel) remain custom components — THIN EDGES does NOT pretend to
// eliminate domain widgets.

import React from 'react';
import api, { Agent } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import AgentStatusBadge from '../components/AgentStatusBadge';
import ConditionsSection from '../components/ConditionsSection';
import AgentJobsTable from '../components/AgentJobsTable';
import SessionDrawer from '../components/SessionDrawer';
import RawYamlPanel from '../components/RawYamlPanel';
import QuotaPanel from '../components/QuotaPanel';
import AgentWorkerTabs from '../components/AgentWorkerTabs';
import TerminalPanel from '../components/TerminalPanel';
import AgentPodLogsViewer from '../components/AgentPodLogsViewer';
import AgentTemplateCard from '../components/AgentTemplateCard';
import AccessTab from '../components/AccessTab';
import MessagingCard from '../components/messaging/MessagingCard';
import { HOSTS } from '../components/AgentForm';
import type { DetailSpec, FormSectionDef } from '../components/ResourceKindView';

// 1. Form description (replaces hand-wired layout in AgentForm.tsx 477L;
//    individual field widgets still read /api/v1/schemas/agents).
export const AGENT_FORM_SECTIONS: FormSectionDef[] = [
  {
    id: 'identity',
    title: 'Identity',
    required: ['name', 'teamRef', 'projects', 'workspaceDir'],
    fields: ['name', 'namespace', 'displayName', 'teamRef', 'templateRef', 'projects'],
  },
  {
    id: 'runtime',
    title: 'Runtime & Engine',
    required: ['engine', 'hosts'],
    fields: ['engine', 'hosts', 'kubeadpImage', 'workspaceDir', 'port', 'extraPorts'],
    advanced: ['config', 'plugins', 'caBundle', 'proxy', 'imagePullSecrets', 'suspend', 'standby'],
  },
  {
    id: 'storage',
    title: 'Persistence',
    fields: ['persistence.sessions', 'persistence.workspace'],
    advanced: ['persistence.storageClassName'],
  },
  {
    id: 'worker',
    title: 'Jobs & Limits',
    fields: ['maxConcurrentJobs', 'quota'],
    advanced: ['worker.gcMaxAgeDays', 'worker.stallPolicy', 'worker.defaultEffort', 'worker.maxRuntime', 'worker.compaction', 'worker.hindsight'],
  },
  {
    id: 'sessions',
    title: 'Sessions & Messaging',
    fields: ['sessions.instructions'],
    advanced: ['sessions.a2a', 'sessions.preview', 'sessions.supervisor'],
  },
  {
    id: 'pod',
    title: 'Pod & Credentials',
    fields: ['credentials'],
    advanced: ['podSpec.resources', 'podSpec.env', 'podSpec.volumes', 'podSpec.securityContext', 'podSpec.scheduling'],
  },
];

// 2. Detail + Actions description (replaces AgentDetailPage.tsx 1,208L chrome).
export const AGENT_DETAIL_SPEC: DetailSpec<Agent> = {
  kind: 'Agent',
  plural: 'Agents',
  basePath: '/agents',
  queryKey: 'agent',
  fetchOne: (ns, name) => api.getAgent(ns, name),
  fetchYaml: (ns, name) => api.getAgentYaml(ns, name),
  deleteOne: (ns, name) => api.deleteAgent(ns, name),
  getTitle: (a) => a.displayName || a.name,
  getSubtitle: (a) => a.name,
  renderBadge: (a) => <AgentStatusBadge agent={a} />,

  headerActions: (agent, ctx) => [
    {
      label: agent.spec.suspend ? 'Resume' : 'Suspend',
      onClick: () => (agent.spec.suspend ? api.resumeAgent(agent.namespace, agent.name) : api.suspendAgent(agent.namespace, agent.name)),
      confirm: agent.spec.suspend ? undefined : `Suspend agent "${agent.name}"? Queued jobs stay queued.`,
      visible: true,
    },
    {
      label: 'Update Now',
      onClick: () => api.updateAgentNow(agent.namespace, agent.name),
      visible: Boolean(agent.status?.updatePending),
    },
    {
      label: 'Edit',
      to: `/agents/${agent.namespace}/${agent.name}/edit`,
      visible: true,
    },
    {
      label: 'Delete',
      variant: 'danger',
      confirm: `Delete agent "${agent.name}"? This cannot be undone.`,
      onClick: async () => {
        await api.deleteAgent(agent.namespace, agent.name);
        ctx.navigate('/agents');
      },
      visible: true,
    },
  ],

  tabs: (agent) => [
    {
      id: 'overview',
      label: 'Overview',
      render: () => (
        <div className="space-y-6">
          {agent.spec.templateRef && <AgentTemplateCard agent={agent} />}
          <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
            <StatusBadge phase={agent.spec.engine || 'default'} tone="neutral" />
            <StatusBadge phase={(agent.status?.hosts || agent.spec.hosts || HOSTS).join(', ')} tone="neutral" />
            <StatusBadge phase={agent.status?.worker?.bootId || '—'} tone="neutral" />
            <StatusBadge phase={agent.status?.url || '—'} tone="neutral" />
          </div>
          <ConditionsSection conditions={agent.status?.conditions || []} />
          {agent.spec.teamRef && <MessagingCard namespace={agent.namespace} team={agent.spec.teamRef.name} />}
        </div>
      ),
    },
    {
      id: 'jobs',
      label: 'Jobs',
      visible: (agent.status?.hosts || agent.spec.hosts || HOSTS).includes('jobs'),
      render: () => <AgentJobsTable namespace={agent.namespace} agentName={agent.name} />,
    },
    {
      id: 'sessions',
      label: 'Sessions',
      visible: (agent.status?.hosts || agent.spec.hosts || HOSTS).includes('sessions'),
      render: () => <SessionDrawer namespace={agent.namespace} agentName={agent.name} />,
    },
    {
      id: 'worker',
      label: 'Worker',
      render: () => <AgentWorkerTabs agent={agent} />,
    },
    {
      id: 'quota',
      label: 'Quota',
      render: () => <QuotaPanel agent={agent} />,
    },
    {
      id: 'terminal',
      label: 'Terminal',
      render: () => <TerminalPanel namespace={agent.namespace} name={agent.name} />,
    },
    {
      id: 'logs',
      label: 'Logs',
      render: () => <AgentPodLogsViewer namespace={agent.namespace} agentName={agent.name} />,
    },
    {
      id: 'access',
      label: 'Access',
      render: () => <AccessTab ownerKind="Agent" namespace={agent.namespace} name={agent.name} />,
    },
    {
      id: 'yaml',
      label: 'YAML',
      render: () => <RawYamlPanel load={() => api.getAgentYaml(agent.namespace, agent.name)} />,
    },
  ],
};

// Note on what stays custom (NOT eliminated by THIN EDGES):
//   - AgentWorkerTabs.tsx (765L) — interactive OAuth/device-code auth flows,
//     models/projects/gc/init/repair tabs.
//   - QuotaPanel.tsx (646L) — provider window bars, burn-rate pacing, refresh.
//   - TerminalPanel.tsx (249L) — xterm.js WebSocket lifecycle.
//   - AgentTemplateCard.tsx (60L) + AgentPodLogsViewer.tsx (57L).
//   TOTAL remaining custom widgets = 1,777L; replaced shell/form = 1,685L -> ~190L spec + ~180L shared ResourceKindView.
