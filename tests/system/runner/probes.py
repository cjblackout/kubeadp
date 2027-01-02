"""Shell probe helpers for commands executed inside job or agent pods.

The agent container image ships ``node`` but NOT ``python3``. Every probe
that parses ``OPENCODE_CONFIG_CONTENT`` or searches for per-run files
materialised by ``src/kubeadp-agent/src/core/run_settings.rs`` must go
through these helpers so it uses ``node`` and never scans ``/``.
"""
from __future__ import annotations

import json


def _node_env_lookup(js_expr: str) -> str:
    """Return a shell command substitution reading OPENCODE_CONFIG_CONTENT via node."""
    script = (
        "try{"
        "const c=JSON.parse(process.env.OPENCODE_CONFIG_CONTENT||'{}');"
        "%s"
        "}catch{}" % js_expr
    )
    return "node -e %s 2>/dev/null" % json.dumps(script)


def find_skill_dir_sh(skill_name: str, engine: str = "opencode",
                      var: str = "P") -> str:
    """POSIX shell fragment assigning the fetched skill directory to ``var``.

    Uses the way ``run_settings.rs`` exposes skills for each engine:
    - opencode: ``OPENCODE_CONFIG_CONTENT`` ``skills.paths[]`` (parsed with ``node``)
    - claude-code: ``${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}/*/creds/settings/plugin-skills/skills/<name>``
    - antigravity: ``$HOME/.gemini/skills/<name>``
    Falls back to a scoped ``find`` under ``${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}``
    and ``$HOME/.gemini`` (never ``/``).
    """
    name_js = json.dumps("/" + skill_name)
    name_sh = json.dumps(skill_name)
    if engine == "opencode":
        lookup = _node_env_lookup(
            "const ps=(c.skills&&c.skills.paths)||[];"
            "const hit=ps.find(p=>typeof p==='string'&&p.endsWith(%s));"
            "if(hit)process.stdout.write(hit);" % name_js
        )
        return (
            '%s=$(%s); '
            'if [ -z "$%s" ]; then '
            '%s=$(find "${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}" '
            '-type d -name %s -path "*/skills/*" 2>/dev/null | head -1); '
            'fi' % (var, lookup, var, var, name_sh)
        )
    if engine == "antigravity":
        return (
            '%s=""; '
            'if [ -d "$HOME/.gemini/skills/%s" ]; then '
            '%s="$HOME/.gemini/skills/%s"; '
            'else '
            '%s=$(find "${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}" '
            '-type d -name %s -path "*/skills/*" 2>/dev/null | head -1); '
            'fi' % (var, skill_name, var, skill_name, var, name_sh)
        )
    # claude-code (and any other engine): scoped to access root.
    return (
        '%s=$(find "${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}" '
        '-type d -name %s -path "*/skills/*" 2>/dev/null | head -1)'
        % (var, name_sh)
    )


def find_instructions_file_sh(marker: str, engine: str = "opencode",
                              var: str = "P") -> str:
    """POSIX shell fragment assigning the instructions file containing ``marker`` to ``var``.

    Uses the way ``run_settings.rs`` delivers instructions for each engine:
    - opencode: ``OPENCODE_CONFIG_CONTENT`` ``instructions[]`` (parsed with ``node``)
    - claude-code: ``CLAUDE_APPEND.md`` under ``${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}``
    - antigravity: ``$HOME/.gemini/GEMINI.md``
    Falls back to a scoped ``grep`` under ``${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}``
    and ``$HOME/.gemini`` (never ``/``).
    """
    marker_js = json.dumps(marker)
    marker_sh = json.dumps(marker)
    instr_re = json.dumps(r"INSTRUCTIONS\.md|CLAUDE_APPEND\.md|GEMINI\.md")
    if engine == "opencode":
        lookup = _node_env_lookup(
            "const fs=require('fs');"
            "const ps=c.instructions||[];"
            "for(const p of ps){"
            "try{if(fs.readFileSync(p,'utf8').includes(%s)){"
            "process.stdout.write(p);break;}}catch{}}" % marker_js
        )
        return (
            '%s=$(%s); '
            'if [ -z "$%s" ]; then '
            '%s=$(grep -rl %s "${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}" '
            '"$HOME/.gemini" 2>/dev/null | grep -E %s | head -1); '
            'fi' % (var, lookup, var, var, marker_sh, instr_re)
        )
    if engine == "antigravity":
        return (
            '%s=""; '
            'if grep -qs %s "$HOME/.gemini/GEMINI.md" 2>/dev/null; then '
            '%s="$HOME/.gemini/GEMINI.md"; '
            'else '
            '%s=$(grep -rl %s "${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}" '
            '2>/dev/null | grep -E %s | head -1); '
            'fi' % (var, marker_sh, var, var, marker_sh, instr_re)
        )
    return (
        '%s=$(grep -rl %s "${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}" '
        '2>/dev/null | grep -E %s | head -1)'
        % (var, marker_sh, instr_re)
    )
