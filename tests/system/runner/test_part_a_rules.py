"""The runner's four Part-A rules, proven without a cluster.

Each rule is shown to catch the exact failure form it guards against:

* Rule 1 -- an object is validated strictly against deploy/crds: an unknown
  field and a non-RFC 1123 name / label value are refused (the fake and the
  real API server answer alike).
* Rule 2 -- a REST body is checked the same way the create route checks it
  (the fake's dry-run refuses an unknown field).
* Rule 3 -- exec_in_pod knows what the agent image contains: a program the
  image does not carry is refused at once, a program it carries is allowed.
* Rule 4 -- the syntax-tree check catches a call with an argument the real
  signature does not have (R1-8) and an object from kubectl read as an
  attribute instead of a dict (R1-10).

These are the forms that ended cluster runs in an error of the test rather
than of the product; the rules make them fail where they are written.
"""

import ast
import os
import sys
import tempfile
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
if _HERE not in sys.path:
    sys.path.insert(0, _HERE)

import agent_image
import crd_validate as cv
import fake_product
import lint


def _rfc_errors(cr):
    errors = []
    cv._rfc_errors(cr, errors)
    return errors


def _realfit_codes(snippet):
    """The R1-8 codes produced by the runner-rule check on a snippet."""
    lint.VIOLATIONS.clear()
    tree = ast.parse(snippet)
    for node in ast.walk(tree):
        if isinstance(node, ast.Call):
            lint._check_realfit(node, "case.py", set())
    return [c for (_p, _l, c, _m) in lint.VIOLATIONS]


def _dict_attr_codes(snippet):
    lint.VIOLATIONS.clear()
    tree = ast.parse(snippet)
    lint._check_dict_attr(tree, "case.py")
    return [c for (_p, _l, c, _m) in lint.VIOLATIONS]


class TestRuleOneStrictObject(unittest.TestCase):
    def test_uppercase_name_is_refused(self):
        errors = _rfc_errors({"metadata": {"name": "j365-Team-1"}})
        self.assertTrue(any("RFC 1123" in e for e in errors), errors)

    def test_bad_label_value_is_refused(self):
        # a label value may not start with a dash (unlike a name, which may
        # contain dots); uppercase, '-', '_', '.' are all fine in a value
        errors = _rfc_errors({"metadata": {"name": "good",
                                           "labels": {"k": "-bad"}}})
        self.assertTrue(any("label value" in e and "-bad" in e for e in errors),
                        errors)

    def test_uppercase_label_value_is_allowed(self):
        # k8s label values allow upper case (a name does not); e.g. the
        # concurrency policy used as a value
        self.assertEqual(_rfc_errors({"metadata": {"name": "good",
                                                   "labels": {"k": "Forbid"}}}), [])

    def test_clean_name_and_labels_pass(self):
        self.assertEqual(_rfc_errors({"metadata": {"name": "good-name-1",
                                                   "labels": {"k": "v"}}}), [])

    def test_unknown_field_is_refused_by_validation(self):
        cr = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
              "metadata": {"name": "j1"}, "spec": {"bogusField": 1}}
        with self.assertRaises(cv.CRDValidationError) as cm:
            cv.validate_cr(cr, fake_product.REPO_ROOT)
        self.assertTrue(any("bogusField" in e and "Unknown field" in e
                            for e in cm.exception.errors),
                        cm.exception.errors)


class TestRuleTwoRestBody(unittest.TestCase):
    def test_rest_body_with_unknown_field_is_refused(self):
        with tempfile.TemporaryDirectory() as root:
            fc = fake_product.FakeCluster(root, repo_root=fake_product.REPO_ROOT)
            body = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
                    "metadata": {"name": "j1"}, "spec": {"bogusField": 1}}
            rc, msg = fc.check(body)
            self.assertNotEqual(rc, 0)
            self.assertIn("Unknown field", msg)


class TestRuleThreeExecImage(unittest.TestCase):
    def test_program_not_in_image_is_refused(self):
        for prog in (["python3", "-c", "x"], ["sqlite3", "/x"]):
            with self.assertRaises(Exception) as cm:
                agent_image.check(prog)
            self.assertIn("executable file not found", str(cm.exception))

    def test_program_in_image_is_allowed(self):
        self.assertEqual(agent_image.check(["node", "-e", "x"]), "node")
        self.assertEqual(agent_image.check(["cat", "/x"]), "cat")
        self.assertEqual(agent_image.check(["git", "status"]), "git")


class TestRuleFourSyntaxTree(unittest.TestCase):
    def test_wrong_keyword_is_flagged(self):
        bad = 'ctx.prove("k", "s", "a", "e", label="x", bogus=1)\n'
        self.assertIn("R1-8", _realfit_codes(bad))

    def test_valid_keyword_is_not_flagged(self):
        ok = 'ctx.prove("k", "s", "a", "e", label="x")\n'
        self.assertNotIn("R1-8", _realfit_codes(ok))

    def test_object_read_as_attribute_is_flagged(self):
        self.assertIn("R1-10", _dict_attr_codes("pod.metadata.name\n"))

    def test_object_read_as_dict_is_not_flagged(self):
        self.assertNotIn("R1-10",
                         _dict_attr_codes('pods[0]["metadata"]["name"]\n'))


if __name__ == "__main__":
    unittest.main()
