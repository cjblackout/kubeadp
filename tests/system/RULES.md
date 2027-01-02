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
| 12 | A scenario of the mock engine that a test names exists; an unknown one is an error, not an empty answer. | `test_rules.py::test_the_named_mock_scenarios_exist` |
| 13 | A measurement is read from the product. What cannot be read raises `NotClaimed`, it never returns a constant. | `test_rules.py::test_no_value_is_made_up` |
| 14 | Nothing is merged before all checks have passed. | `accept.sh` |
| 15 | A sweep puts each independent step into `ctx.part(...)`: a failed step fails the case, the steps that passed keep their points. No part passes on the empty product. | `framework.py`, `run.py --self-proof` |
| 16 | One observation proves at most two points. Every further setting, route or reason needs an observation of its own: what would look different if exactly this one had no effect? | `test_rules.py::test_one_observation_is_not_the_proof_of_many_points` |
| 17 | A proof compares the content of an answer with what the case itself put there. That an answer came back (`bool(body)`, `!= ""`, `len(...) > 0`) proves no route, setting or field. | `test_rules.py::test_an_answer_that_came_back_is_not_a_proof` |
| 18 | The third argument of `prove` is the value that was read from the product, never a fixed text or the expected value. | `test_rules.py::test_the_observed_value_is_observed` |
| 19 | A proof observes the product's effect, never what the case itself wrote: a crd_field value read from the spec of an object the case fetched, a value from spec.actionRequests, and a write route proven from its own answer (a refusal's error is the effect, so it is left). The pre-existing offenders sit in a baseline that only shrinks. | `test_rules.py::test_a_read_back_is_not_a_proof` |

## Questions a program cannot answer

The job answers them for each scenario before it delivers, the reviewer again:

- What would be different if the product did not do this? If nothing, it is no test.
- Every part of the line has its own assertion. "Stops and leaves no process
  behind" looks for the process; "console, command line and REST alike" asks all
  three; "in order, each once" compares order and number. A part without one is
  named in `unproven=`.
- "Does not show a secret" first gives the product that secret, and shows that it
  arrived where it is needed.
- The answer is not in the question: a status that repeats the spec proves
  nothing about the engine, a text from the prompt proves nothing about a memory.
  Ask the other side (what the mock engine received, the process, the file, the
  database).
- The state named in the line is really there when the test acts: "while it
  starts" is seen before the action, not assumed.

## External test tools

- `tests/kubeadp-test` is the only command that runs tests on a cluster. An
  external tool is a library or program behind one of its sections: pinned
  version, installed by `kubeadp-test`, namespace, limits and report folder
  given by it, results as cases that `catalogue.py` counts.

## How a test job works

- `python3 tests/system/job_prompt.py <group>...` prints the instructions of a
  job: these rules, the open lines of its groups, the gates and how to report.
  Work for a job starts with that text, the special part follows it.
- `tests/system/accept.sh <ref>` merges the result of a job in a temporary
  worktree, runs every check there and moves the branch only when all pass.
- A defect of the product is reported with its evidence, the expectation of the
  test stays as it is.
