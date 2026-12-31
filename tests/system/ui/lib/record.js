'use strict';

// Surface records for the release coverage gate (tests/system/coverage.py).
//
// The journey runner (tests/system/runner/run.py) writes one record per
// passing case; the console suite writes them here. A record lists the
// product surfaces the case USED and a passing case records that use, so
// "covered" means "a passing case exercised it and proved the result".
//
// The console's surfaces are its pages (coverage kind "dashboard"). Every
// pathname a case visits is normalized to the route pattern of the universe
// in tests/coverage/surfaces.py (dashboard_pages | sidebar_entries, 41
// entries) using the same algorithm as tests/system/runner/record.py
// _match_route: the segment count must match and every literal segment must
// be equal (":param" segments match anything); the best match has the most
// literal segments. A pathname that matches no specific pattern falls to
// the app's "/*" catch-all route.

const DASHBOARD_UNIVERSE = [
  '/',
  '/*',
  '/a2a',
  '/agents',
  '/agents/:namespace/:name',
  '/agents/:namespace/:name/edit',
  '/agents/create',
  '/config',
  '/cronjobs',
  '/cronjobs/:namespace/:name',
  '/cronjobs/:namespace/:name/edit',
  '/cronjobs/create',
  '/jobs',
  '/jobs/:namespace/:name',
  '/jobs/create',
  '/logs',
  '/messaging',
  '/projects',
  '/projects/:namespace/:name',
  '/projects/:namespace/:name/edit',
  '/projects/create',
  '/roles',
  '/roles/:namespace/:name',
  '/roles/:namespace/:name/edit',
  '/roles/cluster/:name',
  '/roles/cluster/:name/edit',
  '/roles/create',
  '/s/:token',
  '/service-accounts',
  '/sessions',
  '/sessions/:namespace/:name',
  '/sessions/:namespace/:name/edit',
  '/sessions/create',
  '/teams',
  '/teams/:namespace/:group',
  '/teams/:namespace/:group/edit',
  '/teams/create',
  '/templates',
  '/templates/:namespace/:name',
  '/templates/:namespace/:name/edit',
  '/templates/create',
];

function segs(path) {
  return path.split('/').filter((s) => s.length > 0);
}

// Normalize one concrete pathname to a universe route pattern.
function matchDashboardRoute(pathname) {
  let p = pathname || '/';
  const qi = p.indexOf('?');
  if (qi >= 0) p = p.slice(0, qi);
  const hi = p.indexOf('#');
  if (hi >= 0) p = p.slice(0, hi);
  if (p === '/') return '/';
  const mparts = segs(p);
  let best = null;
  let bestScore = -1;
  for (const pat of DASHBOARD_UNIVERSE) {
    if (pat === '/' || pat === '/*') continue; // handled below
    const parts = segs(pat);
    if (parts.length !== mparts.length) continue;
    let score = 0;
    let ok = true;
    for (let i = 0; i < parts.length; i += 1) {
      if (parts[i].startsWith(':')) continue;
      if (parts[i] !== mparts[i]) {
        ok = false;
        break;
      }
      score += 1;
    }
    if (ok && score > bestScore) {
      best = pat;
      bestScore = score;
    }
  }
  return best || '/*';
}

// Normalize a set of visited pathnames to the set of universe routes they
// cover. Returns {matched, unmatched}: matched is the deduplicated route set
// (what goes into the record's covered.dashboard), unmatched are concrete
// pathnames outside the universe (visible in the record, ignored by the gate).
function normalizeDashboardRoutes(pathnames) {
  const matched = new Set();
  const unmatched = new Set();
  for (const raw of pathnames) {
    let p = String(raw || '/');
    const qi = p.indexOf('?');
    if (qi >= 0) p = p.slice(0, qi);
    const hi = p.indexOf('#');
    if (hi >= 0) p = p.slice(0, hi);
    const route = matchDashboardRoute(p);
    if (route === '/*' && p !== '/') {
      // No specific pattern claimed this path: the app renders it through
      // its catch-all route (covered), but list the concrete path too so a
      // route the universe lost is visible instead of silently absorbed.
      unmatched.add(p);
    }
    matched.add(route);
  }
  return {
    matched: [...matched].sort(),
    unmatched: [...unmatched].sort(),
  };
}

module.exports = { DASHBOARD_UNIVERSE, matchDashboardRoute, normalizeDashboardRoutes };
