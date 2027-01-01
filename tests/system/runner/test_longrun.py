# Copyright Contributors to the kubeadp project
"""The single evaluation of the `long run` area is not a no-op.

It must reject the three defects the area exists to catch -- a leak, a
missed schedule and a doubled line -- and accept the flat, healthy series.
A green test that proved nothing here would be worse than an open point.
"""

import unittest

import longrun as lr


class Evaluate(unittest.TestCase):
    def test_flat_is_healthy(self):
        self.assertTrue(lr.evaluate("flat", lr.flat())[0])

    def test_leak_is_rejected(self):
        self.assertFalse(lr.evaluate("no-leak", lr.leak())[0])

    def test_cadence_ok_is_healthy(self):
        self.assertTrue(lr.evaluate("cadence", lr.cadence_ok(), every=5)[0])

    def test_missed_schedule_is_rejected(self):
        self.assertFalse(lr.evaluate("cadence", lr.cadence_miss(), every=5)[0])

    def test_lines_ok_is_healthy(self):
        self.assertTrue(lr.evaluate("no-dupes", lr.lines_ok())[0])

    def test_doubled_line_is_rejected(self):
        self.assertFalse(lr.evaluate("no-dupes", lr.doubled_line())[0])

    def test_zero_recall_within(self):
        self.assertTrue(lr.evaluate("zero", lr.flat(base=0))[0])
        self.assertFalse(lr.evaluate("zero", lr.leak(base=0, step=1))[0])
        self.assertTrue(lr.evaluate("recall", lr.flat(base=1))[0])
        self.assertFalse(
            lr.evaluate("within", lr.leak(base=0, step=1), limit=5)[0])

    def test_not_enough_samples_never_ok(self):
        ok, detail = lr.evaluate("flat", [])
        self.assertFalse(ok)
        self.assertIn("not enough samples", detail)


if __name__ == "__main__":
    unittest.main()
