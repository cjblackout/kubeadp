// Copyright Contributors to the kubeadp project

import type React from 'react';
import { Link } from 'react-router-dom';
import { EngineLabel } from '../../components/EngineLabel';
import type { ResourceColumn } from '../../components/ResourceTable';
import StatusBadge from '../../components/StatusBadge';
import TimeAgo from '../../components/TimeAgo';

export const none = <span className="text-xs text-stone-400 font-mono">—</span>;

export const monoLink = (to: string, text: string) => (
  <Link to={to} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors">{text}</Link>
);

export const nsCol = <T,>(all: boolean, get: (row: T) => string, muted = false): ResourceColumn<T>[] =>
  all ? [{ key: 'namespace', label: 'Namespace', mobileLabel: 'Namespace', sortValue: get, render: (r) => <span className={`${muted ? 'text-stone-400' : 'text-stone-500'} text-xs font-mono`}>{get(r)}</span> }] : [];

export const ageCol = <T,>(get: (row: T) => string | undefined, key = 'age', sortable?: boolean): ResourceColumn<T> => ({
  key, label: 'Age', mobileLabel: 'Age', sortable,
  sortValue: (r) => { const d = get(r); return d ? new Date(d).getTime() : 0; },
  render: (r) => { const d = get(r); return <span className="text-xs text-stone-500">{d ? <TimeAgo age date={d} /> : '—'}</span>; },
});

export const dateCol = <T,>(key: string, label: string, get: (row: T) => string | undefined): ResourceColumn<T> => ({
  key, label, hideBelow: 'lg', mobileRole: 'hidden',
  sortValue: (r) => { const d = get(r); return d ? new Date(d).getTime() : 0; },
  render: (r) => { const d = get(r); return <span className="text-xs text-stone-500">{d ? <TimeAgo date={d} /> : '—'}</span>; },
});

export const countCol = <T,>(key: string, label: string, get: (row: T) => number, opts?: { hideBelow?: 'md' | 'lg'; mobileLabel?: string }): ResourceColumn<T> => ({
  key, label, mobileLabel: opts?.mobileLabel ?? label, hideBelow: opts?.hideBelow, align: 'right', sortValue: get,
  render: (r) => <span className="text-xs font-mono text-stone-600">{get(r)}</span>,
});

export const textCol = <T,>(key: string, label: string, get: (row: T) => string, opts?: { mono?: boolean; hideBelow?: 'md' | 'lg'; mobileLabel?: string; mobileRole?: 'hidden' }): ResourceColumn<T> => ({
  key, label, hideBelow: opts?.hideBelow, mobileLabel: opts?.mobileRole === 'hidden' ? undefined : (opts?.mobileLabel ?? label), mobileRole: opts?.mobileRole, sortValue: get,
  render: (r) => <span className={`text-xs ${opts?.mono ? 'font-mono ' : ''}text-stone-600`}>{get(r)}</span>,
});

export const nameCol = <T,>(to: (row: T) => string, content: (row: T) => React.ReactNode, sortValue: (row: T) => string): ResourceColumn<T> => ({
  key: 'name', label: 'Name', mobileRole: 'name', sortValue,
  render: (r) => <Link to={to(r)} className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors">{content(r)}</Link>,
});

export const linkCol = <T,>(key: string, label: string, get: (row: T) => string | undefined, to: (row: T, val: string) => string, opts?: { hideBelow?: 'md' | 'lg'; mobileRole?: 'hidden' }): ResourceColumn<T> => ({
  key, label, hideBelow: opts?.hideBelow, mobileLabel: opts?.mobileRole === 'hidden' ? undefined : label, mobileRole: opts?.mobileRole,
  sortValue: (r) => get(r) || '',
  render: (r) => { const v = get(r); return v ? monoLink(to(r, v), v) : none; },
});

export const engineCol = <T,>(get: (row: T) => string | undefined, key = 'engine', sortable?: (row: T) => string): ResourceColumn<T> => ({
  key, label: 'Engine', hideBelow: 'md', mobileLabel: sortable ? 'Engine' : undefined, mobileRole: sortable ? undefined : 'hidden', sortValue: sortable,
  render: (r) => { const e = get(r); return e ? <EngineLabel engine={e} className="text-xs font-mono text-stone-600" /> : none; },
});

export const stateCol = <T,>(get: (row: T) => { phase: string; tone?: 'ok' | 'warn' | 'error' | 'neutral' }): ResourceColumn<T> => ({
  key: 'state', label: 'State', mobileRole: 'state', sortValue: (r) => get(r).phase,
  render: (r) => { const s = get(r); return <StatusBadge phase={s.phase} tone={s.tone} />; },
});

export const projectCol = <T,>(getNs: (row: T) => string, getProject: (row: T) => string | undefined, getRepo: (row: T) => string | undefined, stack = false): ResourceColumn<T> => ({
  key: 'project', label: 'Project', mobileLabel: 'Project', hideBelow: 'md', sortValue: (r) => getProject(r) || '',
  render: (r) => {
    const project = getProject(r);
    if (!project) return none;
    const repo = getRepo(r);
    return (
      <div className={stack ? 'flex flex-col' : 'flex items-center gap-1.5 min-w-0'}>
        <Link to={`/projects/${getNs(r)}/${project}`} className="text-xs text-stone-500 hover:text-primary-600 font-mono transition-colors truncate">{project}</Link>
        {repo && repo !== project && <span className="text-[11px] text-stone-400 font-mono truncate max-w-[120px]" title={repo}>{repo}</span>}
      </div>
    );
  },
});
