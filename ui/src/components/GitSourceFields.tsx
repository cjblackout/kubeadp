import type { SpecFields } from '../forms/specFields';

const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

/** Address, revision and sign-in of a Git repository at `at`. */
export function gitSourceFields(f: SpecFields, at: string, placeholder: string) {
  return (
    <>
      {f.code({ path: `${at}.repository`, label: 'Repository', required: true, placeholder, className: 'sm:col-span-2' })}
      {f.code({ path: `${at}.ref`, label: 'Branch, Tag or Commit', hint: 'Empty: the default branch.', placeholder: 'main' })}
      {f.reference({ path: `${at}.secretRef.name`, label: 'Sign-In', hint: 'Secret with username and password. For private repositories.', kind: 'secret' })}
    </>
  );
}

/** Rarely needed clone settings of a Git repository at `at`. */
export function gitCloneFields(f: SpecFields, at: string, pathHint: string) {
  return (
    <>
      {f.code({ path: `${at}.path`, label: 'Folder', hint: pathHint, placeholder: 'docs/guides' })}
      {f.number({ path: `${at}.depth`, label: 'Commits to Clone', hint: 'Empty or 0: the whole history.', min: 0 })}
      <div className="sm:col-span-2">{f.check({ path: `${at}.recurseSubmodules`, label: 'Clone Submodules' })}</div>
    </>
  );
}

/** How often a repository on an agent is brought up to date. */
export function gitSyncFields(f: SpecFields, at: string) {
  return (
    <div className={grid}>
      {f.check({ path: `${at}.sync.enabled`, label: 'Keep Up to Date', hint: 'Otherwise it is refreshed once a day.' })}
      {Boolean(f.get(`${at}.sync.enabled`)) &&
        f.duration({ path: `${at}.sync.interval`, label: 'Every', hint: 'At least 30 seconds.', default: '5m' })}
    </div>
  );
}

const GIT_KEYS = ['path', 'depth', 'recurseSubmodules', 'sync'];
export const gitRareCount = (f: SpecFields, at: string, keys = GIT_KEYS) => f.count(...keys.map((k) => `${at}.${k}`));
