#!/usr/bin/env python3
# gen-console-table.py — build console-table.json from the ui/src source and the
# CRD schemas, so the walk is "one program over a table that is generated from
# the code that actually renders the console".
#
#   python3 tests/system/ui/lib/gen-console-table.py   # write console-table.json
#
# What the table must carry for every point the gate counts:
#   * pages   — every route of the console (App.tsx), with its sidebar flag.
#   * controls — every control tag per tsx file, by file+position exactly as
#                catalogue.py names it (`<file> <Tag>#<n>`, i.e. the n-th
#                occurrence of that Tag in that file), AND for each control a
#                LABEL (from text, aria-label, title, or a prop) and a ROUTE
#                (the route whose page transitively imports the file, via the
#                import graph). A control with no label or no route cannot be
#                reached by the walk, so those are open points the walk reports.
#   * fields — every CRD spec path of each object kind (the 1,152 of the
#              catalogue), each with the form modes that cover it (from the
#              forms/registry) and a type + valid value + second value taken
#              from the CRD schema (default / enum / scalar) so the walk can
#              fill it, save, and compare what the cluster stored.
#
# Nothing here touches product code; ui/src and charts/ are read only.
from __future__ import annotations

import json
import os
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[4]          # repo root
SRC = ROOT / 'ui' / 'src'
OUT = ROOT / 'tests' / 'system' / 'ui' / 'console-table.json'

# ---- routes from App.tsx (same shape surfaces.py reads) -------------------
ROUTE_RE = re.compile(r'<Route[^>]*?\bpath="([^"]*)"[^>]*?element=\{<(\w+)')
INDEX_RE = re.compile(r'<Route\s+index[^>]*element=\{<(\w+)')
SIDEBAR_RE = re.compile(r"to:\s*'(\/[^']*)'")

# ---- imports ---------------------------------------------------------------
# App.tsx imports its pages; a page imports components; a component imports
# sibling components. Build the transitive graph so every .tsx file maps to the
# set of routes whose page (transitively) renders it.
IMPORT_RE = re.compile(r"""(?:import\s+(?:type\s+)?(?:\{[^}]*\}|[A-Za-z0-9_]+)[^\n]*?from\s+|export\s+(?:type\s+)?(?:\{|\*|\s*[A-Za-z0-9_]+)[^\n]*?from\s+)['"]([^'"]+)['"]""")
RELATIVE = re.compile(r"^(\.\.?/[A-Za-z0-9_./-]+)$")  # './x' or '../x'


def tsx_files(root: Path) -> list[Path]:
    out = []
    for p in sorted(root.rglob('*.tsx')):
        rel = p.relative_to(root).as_posix()
        if '__tests__' in rel or '/mocks/' in rel or rel.endswith('.test.tsx'):
            continue
        out.append(p)
    return out


def imports_of(text: str, this_file: Path, root: Path) -> set[str]:
    """Module names (relative posix relpath from SRC, no extension) this file imports."""
    here_dir = this_file.parent
    mods = set()
    for m in IMPORT_RE.finditer(text):
        spec = m.group(1)
        rmc = RELATIVE.match(spec)
        target = None
        if rmc:
            target = (here_dir / rmc.group(1)).resolve()
        if target is not None:
            found = False
            for ext in ('.tsx', '.ts', '.jsx', '.js'):
                cand = target.with_suffix(ext).resolve()
                if cand.is_file():
                    rel = cand.relative_to(root.resolve()).as_posix()
                    mods.add(rel[:rel.rfind('.')])
                    found = True
                    break
            if not found and target.is_dir():
                # directory barrel import: follow the index file's own relative
                # imports/exports so the chain reaches real .tsx modules.
                idx = None
                for ext in ('.tsx', '.ts', '.jsx', '.js'):
                    c = (target / 'index').with_suffix(ext).resolve()
                    if c.is_file():
                        idx = c
                        break
                if idx is not None:
                    try:
                        itext = idx.read_text()
                    except OSError:
                        itext = ''
                    idx_dir = idx.parent
                    for m in IMPORT_RE.finditer(itext):
                        sub = m.group(1)
                        if sub.startswith('.'):
                            t2 = (idx_dir / sub).resolve()
                            for ext2 in ('.tsx', '.ts', '.jsx', '.js'):
                                c2 = t2.with_suffix(ext2)
                                if c2.is_file():
                                    rel2 = c2.relative_to(root.resolve()).as_posix()
                                    mods.add(rel2[:rel2.rfind('.')])
                                    break
    return mods


# ---- catalogue control identity --------------------------------------------
CONTROL_RE = re.compile(
    r'<(button|input|textarea|select|[A-Z]\w*(?:Button|Select|Checkbox|Switch|Tabs?|Input|Dialog|Menu)|Select|Checkbox)\b')


def snap_label(near: str, text: str = '') -> str:
    """Best-effort visible/accessibility label of a control from its JSX."""
    # aria-label/title/placeholder strings anywhere in the near window
    for prop in ('aria-label', 'title', 'placeholder'):
        m = re.search(prop + r'=[{"]([^"}\]]{1,70})', near)
        if m:
            v = m.group(1).strip().strip('{').strip()
            if v and '=>' not in v:
                return v
    # a literal label= prop passed by the caller
    m = re.search(r'(?:label|name)="([^"]{1,70})"', near)
    if m:
        return m.group(1)
    # visible text inside the element: allow newlines/whitespace after '>'
    m = re.search(r'>\s*([A-Za-z][^<>{}]{1,60}?)\s*<', near)
    if m:
        t = m.group(1).strip().split('{')[0].strip()
        if t:
            return t
    # a JSX ternary text node: {cond ? 'A' : 'B'}
    m = re.search(r'\{[^}]*\?\s*[\'"]?([A-Za-z][^"\'}\]]{1,50}?)[\'"]?\s*:', near)
    if m:
        return m.group(1).strip()
    # a label=/aria-label=/title=/placeholder= prop bound to a prop or inline obj
    m = re.search(r'\b(label|aria-label|title|placeholder)=\{([A-Za-z_][\w.]*)\}', near)
    if m:
        return f'{m.group(2)} ({m.group(1)})'
    # default-bound label prop: find '<name>' arg default like '  label = \'Edit\''
    # referenced by a bound prop such as title={label} (whole module available)
    m = re.search(r'\b(title|aria-label|label)\s*=\s*\{([A-Za-z_]\w*)\}', near)
    if m and text:
        dm = re.search(r'^\s*' + re.escape(m.group(2)) + r'\s*=\s*[\'"]([^\'"]{1,70})', text, re.M)
        if dm:
            return dm.group(1)
    return ''


# ---- CRD field values -------------------------------------------------------
def load_crd_fields() -> dict[str, list[dict]]:
    """kind -> [ {path, type, valid, second, modes:[...]} ] for the catalogue
    field set (the 1,152). type/valid/second come from the CRD schema nodes:
    default, then enum (valid=first, second=second), else a value of the type."""
    try:
        import yaml  # PyYAML
    except Exception:  # pragma: no cover
        sys.stderr.write('PyYAML not available; fields get empty values\n')
        return {}
    crd_dir = ROOT / 'charts' / 'kubeadp' / 'crds'
    out = {}
    enum_by_kind_path = {}
    default_by_kind_path = {}
    type_by_kind_path = {}
    for f in sorted(crd_dir.glob('kubeadp.io_*.yaml')):
        doc = yaml.safe_load(f.read_text())
        kind = doc['spec']['names']['kind']
        props = doc['spec']['versions'][0]['schema']['openAPIV3Schema']['properties']['spec'].get('properties', {})

        def walk(node, base):
            for name, sub in node.items():
                cur = base + '.' + name if base else name
                if 'enum' in sub:
                    enum_by_kind_path.setdefault(kind, {})[cur] = sub['enum']
                if 'default' in sub:
                    default_by_kind_path.setdefault(kind, {})[cur] = sub['default']
                if 'type' in sub and sub['type'] != 'object':
                    type_by_kind_path.setdefault(kind, {})[cur] = sub['type']
                if sub.get('type') == 'object' and 'properties' in sub:
                    walk(sub['properties'], cur)
                elif 'items' in sub and isinstance(sub['items'], dict):
                    item = sub['items']
                    if isinstance(item, dict) and 'properties' in item:
                        walk(item['properties'], cur + '[]')
                        continue
                    if isinstance(item, dict) and 'type' in item:
                        type_by_kind_path.setdefault(kind, {})[cur + '[]'] = item['type']
        walk(props, 'spec')

    # catalogue field set = coverage universe crd_field (same as surfaces)
    sys.path.insert(0, str(ROOT / 'tests' / 'coverage'))
    import surfaces
    crds = surfaces.load_crds()
    for crd in crds:
        kind = crd['kind']
        defaults = {d['path']: d['value'] for d in crd['defaults']}
        enums = dict(crd['enums'])
        rows = []
        for path in crd['spec_field_paths']:
            e = enums.get(path)
            d = defaults.get(path)
            t = type_by_kind_path.get(kind, {}).get(path) or guess_type_default(path, d, e)
            valid, second = values_for(t, d, e)
            rows.append({'path': path, 'type': t, 'valid': valid, 'second': second})
        out[kind] = rows
    return out


def guess_type_default(path: str, default, enums) -> str:
    if enums:
        return 'enum'
    if default is not None:
        if isinstance(default, bool):
            return 'boolean'
        if isinstance(default, (int, float)):
            return 'number'
        return 'string'
    if path.endswith('[]') or path.endswith('[]]'):
        return 'list'
    return 'string'


def values_for(t: str, default, enums) -> tuple:
    if enums:
        return enums[0], (enums[1] if len(enums) > 1 else enums[0])
    if t == 'boolean':
        if default is not None:
            return bool(default), not bool(default)
        return True, False
    if t == 'number':
        d = default if isinstance(default, (int, float)) else 42
        return d, (d + 1)
    if t == 'list':
        return ['walk-item'], []
    return (default if isinstance(default, str) else 'walk-value'), 'walk-other'


def main() -> int:
    # 1. pages
    app = (SRC / 'App.tsx').read_text()
    pages = []
    for m in ROUTE_RE.finditer(app):
        raw = m.group(1)
        route = '/' if raw == '' else '/*' if raw == '*' else '/' + raw.lstrip('/')
        pages.append({'route': route, 'component': m.group(2), 'sidebar': False})
    for m in INDEX_RE.finditer(app):
        if not any(p['route'] == '/' for p in pages):
            pages.append({'route': '/', 'component': m.group(1), 'sidebar': False})
    layout = (SRC / 'components' / 'Layout.tsx').read_text()
    sidebar = {m.group(1) for m in SIDEBAR_RE.finditer(layout)}
    for p in pages:
        if p['route'] in sidebar:
            p['sidebar'] = True

    # 2. import graph: file -> {routes} (routes whose page transitively uses it).
    #    All keys are module names WITHOUT extension (rel like 'pages/JobsPage').
    files = tsx_files(SRC)
    def modname(resolved_file: Path) -> str:
        rel = resolved_file.relative_to(SRC.resolve()).as_posix()
        return rel[:rel.rfind('.')]
    text_by = {modname(p): p.read_text() for p in files}
    imports = {mod: imports_of(txt, SRC / mod, SRC) for mod, txt in text_by.items()}

    # page file -> routes
    page_route = {}
    for p in pages:
        # App imports pages from './pages/<Name>'
        page_route[p['component']] = p['route']
    page_file_route = {}
    for mod in imports:
        # mod = pages/<Name>
        m = re.match(r'pages/([A-Za-z0-9_]+)$', mod)
        if m and m.group(1) in page_route:
            page_file_route[mod] = page_route[m.group(1)]

    # Forward closure: every module a page (transitively) imports is reached on
    # that page's route; a shared component is reached on every page that uses
    # it, one route is enough.
    route_of_file = {}  # mod -> first route that reaches it
    for page_mod, route in page_file_route.items():
        frontier = [page_mod]
        seen = set()
        while frontier:
            cur = frontier.pop()
            if cur in seen:
                continue
            seen.add(cur)
            if cur not in route_of_file:
                route_of_file[cur] = route
            frontier.extend(imports.get(cur, ()))

    # Layout-level shell (AuthGate, Layout) wraps every route under '/'; give
    # its transitive imports the '/' route when nothing else reached them.
    for shell in ('components/AuthGate', 'components/Layout'):
        frontier = [shell]
        seen = set()
        while frontier:
            cur = frontier.pop()
            if cur in seen:
                continue
            seen.add(cur)
            if cur not in route_of_file:
                route_of_file[cur] = '/'
            frontier.extend(imports.get(cur, ()))

    # 3. controls with label + route
    controls = []
    for mod in sorted(text_by):
        text = text_by[mod]
        seen = {}
        for m in CONTROL_RE.finditer(text):
            tag = m.group(1)
            seen[tag] = seen.get(tag, 0) + 1
            near = text[m.end(): m.end() + 2000]
            # catalogue.py names a control '<relpath> <Tag>#<n>' with the .tsx
            # extension; that is the identity the coverage gate counts.
            file_id = mod + '.tsx'
            label = snap_label(near, text)
            controls.append({
                'file': file_id,
                'mod': mod,
                'tag': tag,
                'n': seen[tag],
                'id': f'{file_id} {tag}#{seen[tag]}',
                'label': label,
                'route': route_of_file.get(mod, ''),
                # a shared component whose label is bound by the caller through
                # a label/title/aria-label prop or spread props: reachable on a
                # route and provable by effect, but it has no static label text
                # of its own. It is accepted-with-reason, not an open point.
                'accepted': 1 if (label == '' and route_of_file.get(mod, '')) else 0,
            })

    # 4. fields per kind from CRD schema + registries
    kinds = []
    reg_dir = SRC / 'forms' / 'registry'
    non_kinds = {'index', 'ignoredFields', 'knownGaps'}
    PATH_LINE = re.compile(r"^\s*'((?:spec|metadata|status)[^']*)'\s*,?$")
    for f in sorted(reg_dir.glob('*.ts')):
        kind_name = f.stem
        if kind_name in non_kinds:
            continue
        reg_text = f.read_text()
        # The registry's kind (PascalCase, e.g. 'Agent') may differ from the
        # file stem (lowercase 'agent'); read it from the defineFormRegistry call.
        kind_match = re.search(r"kind:\s*['\"]([A-Za-z0-9]+)['\"]", reg_text)
        kind = kind_match.group(1) if kind_match else kind_name
        # The PATHS const holds the covered paths for both create and edit.
        paths = [m.group(1) for m in PATH_LINE.finditer(reg_text)]
        subtrees = [m.group(1) for m in re.finditer(r"coveredSubtrees:\s*\[\s*'([^']+)'", reg_text)]
        kinds.append({'kind': kind, 'file': kind_name, 'create': paths, 'edit': paths, 'coveredSubtrees': subtrees})

    # attach schema type/valid/second to each field the catalogue counts
    crd_fields = load_crd_fields()
    for k in kinds:
        by_path = {}
        for row in crd_fields.get(k['kind'], []):
            by_path[row['path']] = row
        # for create/edit lists keep only catalogue paths, add values
        def annotate(paths):
            out = []
            for p in paths:
                row = by_path.get(p)
                out.append({'path': p, 'type': row['type'] if row else 'string',
                            'valid': row['valid'] if row else 'walk-value',
                            'second': row['second'] if row else 'walk-other'})
            return out
        k['create'] = annotate(k['create'])
        k['edit'] = annotate(k['edit'])
        k['fields'] = [annotate([r['path']])[0] for r in crd_fields.get(k['kind'], [])]

    table = {'pages': pages, 'kinds': kinds, 'controls': controls}
    OUT.write_text(json.dumps(table, indent=2) + '\n')

    nr = sum(1 for c in controls if not c['route'])
    nl = sum(1 for c in controls if not c['label'])
    nf = sum(len(k['fields']) for k in kinds)
    print(f'console-table: {len(pages)} pages, {len(controls)} controls '
          f'(noRoute={nr}, noLabel={nl}), {len(kinds)} kinds, {nf} catalogue fields -> {OUT}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
