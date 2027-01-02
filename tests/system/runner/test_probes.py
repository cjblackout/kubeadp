"""Unit tests for runner/probes.py."""
from __future__ import annotations

import os
import sys
import unittest

_RUNNER = os.path.dirname(os.path.abspath(__file__))
if _RUNNER not in sys.path:
    sys.path.insert(0, _RUNNER)

import probes  # noqa: E402


class ProbesTest(unittest.TestCase):
    def test_skill_probe_uses_node_and_no_root_scan(self) -> None:
        for eng in ("opencode", "claude-code", "antigravity"):
            sh = probes.find_skill_dir_sh("pubskill", engine=eng)
            self.assertNotIn("python3", sh)
            self.assertNotIn("find / ", sh)
            self.assertIn("pubskill", sh)
        self.assertIn("node -e", probes.find_skill_dir_sh("pubskill", "opencode"))
        self.assertIn("OPENCODE_CONFIG_CONTENT", probes.find_skill_dir_sh("pubskill", "opencode"))
        self.assertIn("GEMINI", probes.find_instructions_file_sh("m", "antigravity"))

    def test_skill_probe_custom_var(self) -> None:
        sh = probes.find_skill_dir_sh("plain", engine="opencode", var="Q")
        self.assertTrue(sh.startswith("Q="))

    def test_instructions_probe_uses_node_and_no_root_scan(self) -> None:
        for eng in ("opencode", "claude-code", "antigravity"):
            sh = probes.find_instructions_file_sh("j270-marker", engine=eng)
            self.assertNotIn("python3", sh)
            self.assertNotIn("grep -rl 'j270-marker' / ", sh)
            self.assertIn("j270-marker", sh)
        oc = probes.find_instructions_file_sh("j270-marker", "opencode")
        self.assertIn("node -e", oc)
        self.assertIn("OPENCODE_CONFIG_CONTENT", oc)


if __name__ == "__main__":
    unittest.main()
