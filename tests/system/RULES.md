# Rules for the system tests

A test shows that the product works on a deployed cluster. A green test that
proves nothing is worse than an open point. Each rule names what enforces it;
`runner/test_rules.py` fails when an enforcer does not exist.

| # | Rule | Enforced by |
|---|------|-------------|
| 1 | A case fails against an empty product. | `runner/run.py --self-proof` |
| 2 | A probe and a scenario fail on a product that stands still. | `test_contract.py::test_every_probe_fails`, `test_contract.py::test_every_scenario_fails` |
| 3 | A case compares a result with an independent source, never a status alone, a list of accepted answers or "not empty". | `lint.py::R1-3`, `lint.py::R1-4`, `lint.py::R1-9` |
| 4 | A step that did not happen is an error: no `hasattr`, no `\|\| true`, no empty `except` in a scenario. | `test_rules.py::test_a_scenario_hides_nothing` |
| 5 | A fault counts only when the cluster shows it, and it is undone in every case. | `contract.py::fault`, `test_rules.py::test_a_fault_scenario_makes_a_fault` |
| 6 | A scenario proves only the dimensions it uses. | `contract.py::ignored_dimensions` |
| 7 | What is not proven says so (`unproven=`, `NotClaimed`) and stays open. | `contract.py::scenario` |
| 8 | Written values win over generated ones; a field has one row. | `contract.py::generated_rows` |
| 9 | The mock engines start with the files that reach the pod. | `test_offline_truth.py::test_the_mocks_start_with_the_files_that_reach_the_pod` |
| 10 | What repeats is a table, a walker or a generator, not one function per case. A scenario has at most 120 lines. | `test_rules.py::test_a_scenario_stays_short` |
| 11 | A line of `scenario_lines.py` goes only when the product loses the behaviour. | `test_rules.py::test_no_line_is_lost` |
| 12 | Nothing is merged before all checks have passed. | `accept.sh` |

Not checked by a program, so the reviewer does it: read the new scenarios and ask
of each "what would be different if the product did not do this?".

## How a test job works

- `python3 tests/system/job_prompt.py <group>...` prints the instructions of a
  job: these rules, the open lines of its groups, the gates and how to report.
  Work for a job starts with that text, the special part follows it.
- `tests/system/accept.sh <ref>` merges the result of a job in a temporary
  worktree, runs every check there and moves the branch only when all pass.
- A defect of the product is reported with its evidence, the expectation of the
  test stays as it is.
