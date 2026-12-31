import React, { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { retryUnlessClientError, type JobFileEntry } from '../api/client';

interface FilesViewerProps {
  /** The run whose folder is shown. */
  kind: 'jobs' | 'agentsessions';
  namespace: string;
  name: string;
  project?: string;
  worktree?: string;
}

export default function FilesViewer({ kind, namespace, name, project, worktree }: FilesViewerProps) {
  const [selectedFile, setSelectedFile] = useState<string | null>(null);
  // The directory being listed, relative to the folder of the run ('' is the root).
  const [dir, setDir] = useState('');

  // Reset directory and selection when switching runs so a previous run's
  // subdirectory never leaks into the next one.
  useEffect(() => {
    setDir('');
    setSelectedFile(null);
  }, [kind, namespace, name]);

  const { data: files, isLoading: filesLoading, error: filesError, refetch: refetchFiles } = useQuery({
    retry: retryUnlessClientError,
    queryKey: ['runFiles', kind, namespace, name, dir],
    queryFn: () => api.getRunFiles(kind, namespace, name, dir || undefined),
  });

  const join = (entry: JobFileEntry) => (dir ? `${dir}/${entry.name}` : entry.name);
  const parent = dir.includes('/') ? dir.slice(0, dir.lastIndexOf('/')) : '';
  // Directories first, then files, each alphabetically.
  const sorted = [...(files ?? [])].sort((a, b) =>
    a.type === b.type ? a.name.localeCompare(b.name) : a.type === 'd' ? -1 : b.type === 'd' ? 1 : 0,
  );

  const { data: fileContent, isLoading: contentLoading } = useQuery({
    queryKey: ['runFile', kind, namespace, name, selectedFile],
    queryFn: () => (selectedFile ? api.getRunFile(kind, namespace, name, selectedFile) : null),
    enabled: !!selectedFile,
  });

  return (
    <div className="flex flex-col sm:flex-row border border-stone-200 rounded-xl overflow-hidden bg-white h-[560px] sm:h-[450px]">
      {/* File List */}
      <div className="w-full sm:w-1/3 max-h-40 sm:max-h-none border-b sm:border-b-0 sm:border-r border-stone-200 overflow-y-auto p-3 bg-stone-50">
        <h4 className="text-xs font-semibold text-stone-500 mb-1">Files</h4>
        {(project || worktree) && (
          <div className="mb-2 text-[11px] font-mono text-stone-500 space-y-0.5">
            {project && (
              <div className="truncate" title={project}>
                Project: <span className="text-stone-700 font-medium">{project}</span>
              </div>
            )}
            {worktree && (
              <div className="truncate" title={worktree}>
                Root: <span className="text-stone-700">{worktree}</span>
              </div>
            )}
          </div>
        )}
        {dir && (
          <div className="flex items-center gap-2 mb-2 text-xs font-mono text-stone-500">
            <button onClick={() => setDir(parent)} className="underline" aria-label="Up one directory">..</button>
            <span className="truncate" title={dir}>/{dir}</span>
          </div>
        )}
        {filesLoading && <div className="text-xs text-stone-400">Loading files</div>}
        {!!filesError && (
          <div className="text-xs text-red-600">
            {(filesError as Error).message}{' '}
            <button onClick={() => refetchFiles()} className="underline">Retry</button>
          </div>
        )}
        {files && files.length === 0 && <div className="text-xs text-stone-400">No files found</div>}
        <ul className="space-y-1">
          {sorted.map((entry) => {
            const path = join(entry);
            const isDir = entry.type === 'd';
            return (
              <li key={path}>
                <button
                  onClick={() => (isDir ? setDir(path) : setSelectedFile(path))}
                  className={`w-full text-left px-2 py-1.5 text-xs font-mono rounded-md truncate transition-colors ${
                    selectedFile === path
                      ? 'bg-primary-50 text-primary-700 font-semibold'
                      : 'text-stone-700 hover:bg-stone-200/60'
                  }`}
                  title={path}
                >
                  {entry.name}
                  {isDir ? '/' : ''}
                </button>
              </li>
            );
          })}
        </ul>
      </div>

      {/* File Viewer */}
      <div className="always-dark w-full sm:w-2/3 flex flex-col flex-1 min-h-0 sm:h-full bg-stone-900 text-stone-100 overflow-hidden">
        <div className="px-4 py-2 bg-stone-950 border-b border-stone-800 text-xs font-mono text-stone-400 flex items-center justify-between gap-3">
          <span>{selectedFile || 'Select a file to view'}</span>
        </div>
        <div className="flex-1 overflow-auto p-4 font-mono text-xs leading-relaxed">
          {contentLoading && <div className="text-stone-500">Loading content</div>}
          {!selectedFile && <div className="text-stone-500">No file selected.</div>}
          {selectedFile && !contentLoading && (
            <pre className="whitespace-pre">{fileContent || '(empty file)'}</pre>
          )}
        </div>
      </div>
    </div>
  );
}
