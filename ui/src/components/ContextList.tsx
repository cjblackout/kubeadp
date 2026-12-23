import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  type ContextContentResponse,
  type ContextInfo,
  type ProjectEntry,
} from '../api/client';
import { Markdown } from './Markdown';
import CopyButton from './CopyButton';
import { ResourceTable, type ResourceColumn } from './ResourceTable';

/**
 * ContextList is the shared, read-only view of an Agent, Agent Template,
 * Project, Job, Cron Job or Agent Session's contexts. Rows expand to show the
 * source (or, for Text and ConfigMap contexts, the content, loaded on demand).
 * Worker Git repositories can be merged into the Git context rows they belong
 * to (Branch, Commit, Path, Jobs); a repository without a matching context gets
 * its own row with origin "Workspace".
 */

export interface ContextListProps {
  /** Context rows to show. May be undefined when the resource has no contexts
   * of its own but worker projects should still be listed. */
  contexts?: ContextInfo[];
  title?: string;
  /** Loads the content of one context (by its id) on demand. When omitted, only
   * inline text is shown and no on-demand load happens. */
  loadContent?: (id: string) => Promise<ContextContentResponse>;
  /** Git repositories tracked by a worker; merged into the matching Git context
   * rows. A repository without a match becomes its own "Workspace" row. */
  workerProjects?: ProjectEntry[];
  className?: string;
}

interface ContextRow {
  key: string;
  item: ContextInfo;
  worker?: ProjectEntry;
  synthetic?: boolean;
}

interface ContentState {
  loading: boolean;
  error?: string;
  data?: ContextContentResponse;
}

/** Normalizes a Git repository URL for matching (host + path, no protocol,
 * trailing slash or .git). */
function normalizeRepo(url?: string): string {
  if (!url) return '';
  let s = url.trim();
  try {
    const u = new URL(s);
    s = `${u.hostname.replace(/^www\./, '')}${u.pathname}`;
  } catch {
    s = s.replace(/^https?:\/\//, '').replace(/^www\./, '');
  }
  return s.replace(/\.git$/i, '').replace(/\/+$/, '').toLowerCase();
}

/** Returns a browsable web URL for a Git repository when the host is known
 * (GitHub, GitLab, Bitbucket); otherwise null. */
export function gitWebUrl(repo?: string, ref?: string, path?: string): string | null {
  if (!repo) return null;
  let u: URL;
  try {
    u = new URL(repo);
  } catch {
    return null;
  }
  const host = u.hostname.replace(/^www\./, '').toLowerCase();
  const cleanPath = (p?: string) => (p ? p.replace(/^\/+|\/+$/g, '') : '');
  const repoPath = u.pathname.replace(/^\//, '').replace(/\.git$/i, '');
  const tail = [ref, cleanPath(path)].filter((x): x is string => !!x).map(encodeURIComponent).join('/');
  if (host === 'github.com') {
    return `https://github.com/${repoPath}${tail ? `/tree/${tail}` : ''}`;
  }
  if (host === 'gitlab.com') {
    return `https://gitlab.com/${repoPath}${tail ? `/-/tree/${tail}` : ''}`;
  }
  if (host === 'bitbucket.org') {
    return `https://bitbucket.org/${repoPath}${tail ? `/src/${tail}` : ''}`;
  }
  return null;
}

function isMarkdown(name?: string): boolean {
  return !!name && /\.(md|markdown)$/i.test(name);
}

function originLabel(origin?: string): string {
  if (!origin) return 'Own';
  return origin.charAt(0).toUpperCase() + origin.slice(1);
}

function SyncBadge({ item }: { item: ContextInfo }) {
  const sync = item.git?.sync;
  if (!sync || !sync.enabled) return null;
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className="text-[11px] px-1.5 py-0.5 rounded bg-emerald-50 text-emerald-600 border border-emerald-200 font-medium">
        {sync.policy || 'HotReload'}
      </span>
      {sync.interval && <span className="text-[11px] text-stone-400">{sync.interval}</span>}
    </span>
  );
}

function SourceCell({ item }: { item: ContextInfo }) {
  switch (item.type) {
    case 'Git':
    case 'Skill': {
      const src = item.git || item.skill;
      const web = item.type === 'Git' ? gitWebUrl(src?.repository, src?.ref, src?.path) : null;
      const repo = src?.repository || '—';
      return web ? (
        <a
          href={web}
          target="_blank"
          rel="noreferrer noopener"
          className="font-mono text-xs text-primary-600 hover:underline break-all"
          title={repo}
        >
          {repo}
        </a>
      ) : (
        <span className="font-mono text-xs text-stone-600 break-all">{repo}</span>
      );
    }
    case 'URL': {
      const src = item.url?.source || '—';
      return (
        <span className="font-mono text-xs text-stone-600 break-all" title={src}>
          {src}
        </span>
      );
    }
    case 'ConfigMap':
      return (
        <span className="font-mono text-xs text-stone-600">
          {item.configMap?.name || '—'}
          {item.configMap?.key ? `:${item.configMap.key}` : ''}
        </span>
      );
    case 'Text':
      return <span className="text-xs text-stone-500">Inline text</span>;
    case 'Runtime':
      return <span className="text-xs text-stone-500">Platform runtime</span>;
    default:
      return <span className="text-xs text-stone-500">—</span>;
  }
}

/** Monospace text with line numbers, matching the existing file viewer. */
function LineNumberedText({ text }: { text: string }) {
  const lines = text.length ? text.split('\n') : [''];
  return (
    <div className="overflow-x-auto rounded-lg border border-stone-200 bg-stone-950 text-stone-200 font-mono text-xs leading-5">
      {lines.map((line, i) => (
        <div key={i} className="flex hover:bg-stone-900/50">
          <span className="text-stone-700 select-none w-10 text-right pr-3 flex-shrink-0">{i + 1}</span>
          <span className="whitespace-pre">{line}</span>
        </div>
      ))}
    </div>
  );
}

/** A text body with a Rendered | Source switch (for Markdown) and a Copy button. */
function ContentBlock({ label, text, isMd }: { label: string; text: string; isMd: boolean }) {
  const [mode, setMode] = useState<'rendered' | 'source'>(isMd ? 'rendered' : 'source');
  const asMarkdown = isMd && mode === 'rendered';
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        {isMd ? (
          <div className="inline-flex rounded-lg border border-stone-200 overflow-hidden">
            <button
              type="button"
              onClick={() => setMode('rendered')}
              aria-pressed={asMarkdown}
              className={`px-2.5 py-1 text-[11px] font-medium transition-colors ${
                asMarkdown ? 'bg-primary-600 text-white' : 'bg-white text-stone-600 hover:bg-stone-50'
              }`}
            >
              Rendered
            </button>
            <button
              type="button"
              onClick={() => setMode('source')}
              aria-pressed={!asMarkdown}
              className={`px-2.5 py-1 text-[11px] font-medium transition-colors ${
                !asMarkdown ? 'bg-primary-600 text-white' : 'bg-white text-stone-600 hover:bg-stone-50'
              }`}
            >
              Source
            </button>
          </div>
        ) : (
          <span className="text-[11px] text-stone-400 font-mono">{label}</span>
        )}
        <CopyButton text={text} className="px-2 py-1 rounded-md text-[11px] font-medium text-stone-500 hover:text-stone-700 hover:bg-stone-100" />
      </div>
      {asMarkdown ? (
        <div className="rounded-lg border border-stone-200 bg-stone-950 text-stone-200 p-3 text-xs">
          <Markdown>{text}</Markdown>
        </div>
      ) : (
        <LineNumberedText text={text} />
      )}
    </div>
  );
}

function TruncatedNote() {
  return <p className="text-[11px] text-amber-600">Truncated at 1 MiB</p>;
}

function BinaryNote({ size }: { size?: number }) {
  return <p className="text-xs text-stone-400">Binary{size != null ? `, ${size} bytes` : ''}</p>;
}

/** The expanded panel of a context row. Mounted only while the row is expanded,
 * so the on-demand content load starts here. */
function ContextExpandedBody({
  row,
  content,
  onExpand,
}: {
  row: ContextRow;
  content?: ContentState;
  onExpand: (row: ContextRow) => void;
}) {
  const { item, worker } = row;
  const [filePick, setFilePick] = useState<string | undefined>(undefined);

  const onExpandRef = useRef(onExpand);
  onExpandRef.current = onExpand;
  const rowRef = useRef(row);
  rowRef.current = row;
  useEffect(() => {
    onExpandRef.current(rowRef.current);
  }, [row.key]);

  const data = content?.data;
  const trunc = data?.truncated ? <TruncatedNote /> : null;

  let body: React.ReactNode;
  if (content?.loading) {
    body = <p className="text-xs text-stone-400">Loading…</p>;
  } else if (content?.error) {
    body = <p className="text-xs text-red-600">{content.error}</p>;
  } else if (item.type === 'Git' || item.type === 'Skill') {
    const src = item.git || item.skill;
    const web = gitWebUrl(src?.repository, src?.ref, src?.path);
    body = (
      <div className="space-y-2">
        <div className="text-xs text-stone-600">
          <span className="font-medium text-stone-500">Repository: </span>
          {web ? (
            <a href={web} target="_blank" rel="noreferrer noopener" className="text-primary-600 hover:underline font-mono">
              {src?.repository}
            </a>
          ) : (
            <span className="font-mono">{src?.repository}</span>
          )}
        </div>
        {item.type === 'Git' ? (
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 text-xs">
            <div>
              <span className="font-medium text-stone-500">Branch: </span>
              <span className="font-mono text-stone-700">{worker?.branch || src?.ref || '—'}</span>
            </div>
            <div>
              <span className="font-medium text-stone-500">Commit: </span>
              <span className="font-mono text-stone-700">{worker?.head ? worker.head.slice(0, 8) : '—'}</span>
            </div>
            <div>
              <span className="font-medium text-stone-500">Path: </span>
              <span className="font-mono text-stone-700">{worker?.path || item.mountPath || src?.path || '—'}</span>
            </div>
            <div>
              <span className="font-medium text-stone-500">Jobs: </span>
              <span className="font-mono text-stone-700">{worker?.jobs_count ?? '—'}</span>
            </div>
          </div>
        ) : (
          src?.path && (
            <div className="text-xs text-stone-600">
              <span className="font-medium text-stone-500">Path: </span>
              <span className="font-mono text-stone-700">{src.path}</span>
            </div>
          )
        )}
      </div>
    );
  } else if (item.type === 'URL') {
    body = (
      <div className="text-xs text-stone-600">
        <span className="font-medium text-stone-500">Address: </span>
        <a
          href={item.url?.source}
          target="_blank"
          rel="noreferrer noopener"
          className="text-primary-600 hover:underline font-mono break-all"
        >
          {item.url?.source}
        </a>
      </div>
    );
  } else if (item.type === 'ConfigMap') {
    if (!data) {
      body = <span className="text-xs text-stone-400">—</span>;
    } else if (data.binary) {
      body = (
        <div className="space-y-1">
          {trunc}
          <BinaryNote size={data.size} />
        </div>
      );
    } else if (data.files && data.files.length > 1) {
      const files = data.files;
      const picked = filePick && files.some((f) => f.name === filePick) ? filePick : files[0].name;
      const current = files.find((f) => f.name === picked) || files[0];
      body = (
        <div className="space-y-2">
          {trunc}
          <div className="flex flex-wrap gap-1.5">
            {files.map((f) => (
              <button
                key={f.name}
                type="button"
                onClick={() => setFilePick(f.name)}
                className={`px-2 py-0.5 rounded text-[11px] font-mono border transition-colors ${
                  f.name === picked
                    ? 'bg-primary-600 text-white border-primary-600'
                    : 'bg-white text-stone-600 border-stone-200 hover:bg-stone-50'
                }`}
              >
                {f.name}
              </button>
            ))}
          </div>
          {current.binary ? (
            <BinaryNote size={current.size} />
          ) : (
            <ContentBlock label={current.name} text={current.content} isMd={isMarkdown(current.name)} />
          )}
        </div>
      );
    } else {
      const single = data.files && data.files.length === 1 ? data.files[0] : null;
      const label = single ? single.name : item.configMap?.key || 'content';
      const text = single ? single.content : data.content || '';
      body = (
        <div className="space-y-1">
          {trunc}
          {single && single.binary ? (
            <BinaryNote size={single.size} />
          ) : (
            <ContentBlock label={label} text={text} isMd={isMarkdown(label)} />
          )}
        </div>
      );
    }
  } else if (item.type === 'Runtime') {
    body = <span className="text-xs text-stone-400">—</span>;
  } else {
    // Text: inline text, or loaded on demand.
    const text = item.text ?? data?.content ?? '';
    body = text ? (
      <div className="space-y-1">
        {trunc}
        <ContentBlock label="text" text={text} isMd />
      </div>
    ) : (
      <span className="text-xs text-stone-400">—</span>
    );
  }

  return (
    <div className="space-y-2">
      {item.description && <p className="text-xs text-stone-500">{item.description}</p>}
      {body}
    </div>
  );
}

export default function ContextList({
  contexts,
  title = 'Contexts',
  loadContent,
  workerProjects,
  className = '',
}: ContextListProps) {
  const [content, setContent] = useState<Record<string, ContentState>>({});
  const requested = useRef<Set<string>>(new Set());

  const rows: ContextRow[] = useMemo(() => {
    const out: ContextRow[] = [];
    const matched = new Set<string>();
    (contexts ?? []).forEach((item, idx) => {
      let worker: ProjectEntry | undefined;
      if (item.type === 'Git' && item.git?.repository) {
        const repo = normalizeRepo(item.git.repository);
        worker = workerProjects?.find((w) => normalizeRepo(w.source) === repo);
        if (worker) matched.add(worker.name);
      }
      out.push({ key: item.id || `row-${idx}`, item, worker });
    });
    for (const w of workerProjects || []) {
      if (matched.has(w.name)) continue;
      out.push({
        key: `workspace-${w.name}`,
        synthetic: true,
        worker: w,
        item: {
          name: w.name,
          type: 'Git',
          mountPath: w.path,
          origin: 'Workspace',
          git: w.source ? { repository: w.source } : undefined,
        },
      });
    }
    return out;
  }, [contexts, workerProjects]);

  const ensureLoaded = useCallback(
    (row: ContextRow) => {
      const { item } = row;
      if (!loadContent || !item.id) return;
      const needFetch = item.type === 'ConfigMap' || (item.type === 'Text' && !item.text);
      if (!needFetch) return;
      if (requested.current.has(row.key)) return;
      requested.current.add(row.key);
      setContent((p) => ({ ...p, [row.key]: { loading: true } }));
      loadContent(item.id)
        .then((res) => setContent((p) => ({ ...p, [row.key]: { loading: false, data: res } })))
        .catch((err: unknown) =>
          setContent((p) => ({
            ...p,
            [row.key]: { loading: false, error: err instanceof Error ? err.message : 'Failed to load content' },
          })),
        );
    },
    [loadContent],
  );

  if (rows.length === 0) return null;

  const columns: ResourceColumn<ContextRow>[] = [
    {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      render: (row) => <span className="font-medium text-stone-800">{row.item.name || row.item.id || row.key}</span>,
    },
    {
      key: 'type',
      label: 'Type',
      mobileRole: 'state',
      render: (row) => (
        <span className="text-[11px] px-2 py-0.5 rounded-md bg-red-50 text-red-600 border border-red-200 font-medium">
          {row.item.type}
        </span>
      ),
    },
    {
      key: 'source',
      label: 'Source',
      mobileRole: 'meta',
      mobileLabel: 'Source',
      render: (row) => <SourceCell item={row.item} />,
    },
    {
      key: 'mount',
      label: 'Mount Path',
      mobileRole: 'meta',
      mobileLabel: 'Mount',
      render: (row) => (
        <span className="font-mono text-xs text-stone-500 break-all">{row.item.mountPath || '—'}</span>
      ),
    },
    {
      key: 'origin',
      label: 'Origin',
      mobileRole: 'meta',
      mobileLabel: 'Origin',
      render: (row) => <span className="text-xs text-stone-500">{originLabel(row.item.origin)}</span>,
    },
    {
      key: 'sync',
      label: 'Sync',
      mobileRole: 'hidden',
      render: (row) => <SyncBadge item={row.item} />,
    },
  ];

  return (
    <div className={className}>
      {title ? (
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
          {title} ({rows.length})
        </h3>
      ) : null}
      <ResourceTable<ContextRow>
        rows={rows}
        columns={columns}
        getRowKey={(row) => row.key}
        emptyState={<p className="text-sm text-stone-400">No contexts.</p>}
        ariaLabel={`${title} list`}
        isExpandable={(row) => !row.synthetic || !!row.worker}
        renderExpanded={(row) => (
          <ContextExpandedBody row={row} content={content[row.key]} onExpand={ensureLoaded} />
        )}
      />
    </div>
  );
}
