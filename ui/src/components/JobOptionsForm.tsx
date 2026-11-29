import React from 'react';

/** Worker job options shared by the Task and CronTask create forms. */
export interface JobOptions {
  project: string;
  gitRef: string;
  model: string;
  effort: string;
  plan: boolean;
  mode: string;
  sandbox: '' | 'true' | 'false';
  addDirs: string;
  printTimeout: string;
  proxy: string;
  jobset: string;
  hindsight: '' | 'true' | 'false';
  hindsightBank: string;
  fromPatch: string;
}

export const emptyJobOptions: JobOptions = {
  project: '',
  gitRef: '',
  model: '',
  effort: '',
  plan: false,
  mode: '',
  sandbox: '',
  addDirs: '',
  printTimeout: '',
  proxy: '',
  jobset: '',
  hindsight: '',
  hindsightBank: '',
  fromPatch: '',
};

/** Converts the form state into the request fields (only non-empty values). */
export function jobOptionsToRequest(o: JobOptions) {
  const req: {
    project?: string;
    gitRef?: string;
    model?: string;
    effort?: string;
    plan?: boolean;
    mode?: string;
    sandbox?: boolean;
    addDirs?: string[];
    printTimeout?: string;
    proxy?: string;
    jobset?: string;
    hindsight?: { enabled?: boolean; bank?: string };
    fromPatch?: string;
  } = {};
  if (o.project) req.project = o.project;
  if (o.gitRef) req.gitRef = o.gitRef;
  if (o.model) req.model = o.model;
  if (o.effort) req.effort = o.effort;
  if (o.plan) req.plan = true;
  if (o.mode) req.mode = o.mode;
  if (o.sandbox) req.sandbox = o.sandbox === 'true';
  const dirs = o.addDirs.split(',').map((d) => d.trim()).filter(Boolean);
  if (dirs.length) req.addDirs = dirs;
  if (o.printTimeout) req.printTimeout = o.printTimeout;
  if (o.proxy) req.proxy = o.proxy;
  if (o.jobset) req.jobset = o.jobset;
  if (o.hindsight || o.hindsightBank) {
    req.hindsight = { enabled: o.hindsight ? o.hindsight === 'true' : undefined, bank: o.hindsightBank || undefined };
  }
  if (o.fromPatch.trim()) req.fromPatch = o.fromPatch;
  return req;
}

const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700 font-mono';

interface Props {
  value: JobOptions;
  onChange: (next: JobOptions) => void;
}

export default function JobOptionsForm({ value, onChange }: Props) {
  const set = <K extends keyof JobOptions>(key: K, v: JobOptions[K]) => onChange({ ...value, [key]: v });

  const text = (key: keyof JobOptions, label: string, placeholder: string) => (
    <div>
      <label className={labelClass} htmlFor={`job-${key}`}>{label}</label>
      <input
        id={`job-${key}`}
        type="text"
        value={value[key] as string}
        onChange={(e) => set(key, e.target.value as never)}
        placeholder={placeholder}
        className={inputClass}
      />
    </div>
  );

  const tri = (key: 'sandbox' | 'hindsight', label: string) => (
    <div>
      <label className={labelClass} htmlFor={`job-${key}`}>{label}</label>
      <select
        id={`job-${key}`}
        value={value[key]}
        onChange={(e) => set(key, e.target.value as '' | 'true' | 'false')}
        className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-sm text-stone-700"
      >
        <option value="">Default</option>
        <option value="true">On</option>
        <option value="false">Off</option>
      </select>
    </div>
  );

  return (
    <div className="border-t border-stone-100 pt-5 space-y-4">
      <h3 className="text-xs font-display font-semibold text-stone-600 uppercase tracking-wider">Execution Options</h3>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        {text('project', 'Project', 'e.g. backend, frontend')}
        {text('gitRef', 'Git Ref / Base Branch', 'e.g. main, feat/api')}
        {text('model', 'Model Override', 'e.g. claude-3-5-sonnet, gemini-2.0-flash')}
        {text('effort', 'Effort Level', 'e.g. low, medium, high')}
        {text('mode', 'Mode', 'e.g. default, ask')}
        {tri('sandbox', 'Sandbox')}
        {text('addDirs', 'Additional Directories', 'comma-separated absolute paths')}
        {text('printTimeout', 'Print Timeout', 'e.g. 30s, 5m')}
        {text('proxy', 'Proxy', 'http://proxy:3128')}
        {text('jobset', 'Jobset', 'jobset id to join')}
        {tri('hindsight', 'Hindsight Memory')}
        {text('hindsightBank', 'Hindsight Bank', 'bank id (default: project)')}
      </div>
      <div>
        <label className={labelClass} htmlFor="job-fromPatch">Seed Patch (applied to the worktree before the job)</label>
        <textarea
          id="job-fromPatch"
          value={value.fromPatch}
          onChange={(e) => set('fromPatch', e.target.value)}
          rows={4}
          placeholder="git diff / format-patch text (optional)"
          className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm text-xs text-stone-700 font-mono"
        />
      </div>
      <label className="flex items-center gap-2 text-xs font-medium text-stone-700 cursor-pointer">
        <input
          type="checkbox"
          checked={value.plan}
          onChange={(e) => set('plan', e.target.checked)}
          className="rounded border-stone-300 text-primary-600 focus:ring-primary-500"
        />
        Plan Mode (read-only plan before execution)
      </label>
    </div>
  );
}
