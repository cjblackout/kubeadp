// Copyright Contributors to the kubeadp project

// Shared building blocks for the generic detail page. A kind describes its
// overview as DATA (sections, facts, item lists, code) and never writes the
// repeated class lists itself; only genuinely special content is a component.

import React from 'react';

export type DetailFacts = {
  label: string;
  value: React.ReactNode;
  span?: number;
}[];

export function Section({
  title,
  actions,
  children,
}: {
  title: string;
  actions?: React.ReactNode;
  children?: React.ReactNode;
}) {
  if (children == null || children === false) return null;
  return (
    <section className="bg-stone-50 rounded-xl p-5 border border-stone-100">
      <div className="flex items-center justify-between mb-3">
        <h3 className="font-display text-sm font-semibold text-stone-800">{title}</h3>
        {actions}
      </div>
      {children}
    </section>
  );
}

export function Facts({ rows }: { rows: DetailFacts }) {
  return (
    <dl className="grid grid-cols-2 gap-x-6 gap-y-4">
      {rows.map((r) => (
        <div key={r.label} className={r.span === 2 ? 'col-span-2' : undefined}>
          <dt className="text-xs text-stone-400">{r.label}</dt>
          <dd className="mt-1 text-sm text-stone-700 break-words">{r.value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function ItemList({
  items,
}: {
  items: { name: React.ReactNode; tags?: React.ReactNode[]; text?: React.ReactNode }[];
}) {
  if (items.length === 0) return null;
  return (
    <ul className="space-y-2">
      {items.map((it, i) => (
        <li key={i} className="flex flex-wrap items-center gap-2 rounded-lg bg-white border border-stone-100 px-3 py-2">
          <span className="text-sm font-medium text-stone-800 break-all">{it.name}</span>
          {it.tags?.map((t, j) => (
            <span key={j} className="text-xs text-stone-500">
              {t}
            </span>
          ))}
          {it.text != null && <span className="text-xs text-stone-400 break-all">{it.text}</span>}
        </li>
      ))}
    </ul>
  );
}

export function CodeBlock({ code }: { code: string }) {
  return (
    <pre className="mt-2 overflow-x-auto rounded-lg bg-stone-900 p-3 font-mono text-xs text-emerald-300">
      {code}
    </pre>
  );
}
