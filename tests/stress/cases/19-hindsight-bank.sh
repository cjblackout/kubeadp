#!/usr/bin/env bash
# Area: Hindsight bank resolution per job, session, and agent.

# Verify Hindsight bank resolution cases
case_hindsight_01_bank_resolution() {
  # 1. Job with explicit project uses project bank
  # 2. Job without project resolves through Agent's first project
  # 3. Session in project receives AGENT_RUN_HINDSIGHT_BANK
  # 4. Explicit override takes precedence over project and worker defaults
  # 5. Invalid bank names (leading '-' or '.', '..', '/', >64 chars) are rejected
  # None of these behaviours is exercised yet: the suite has no Hindsight
  # bank fixture (Project.spec.hindsight) and invalid bank names are
  # rejected at runtime, not by the API. Skip explicitly instead of
  # passing vacuously until a real case is written.
  CASE_FAIL_REASON="hindsight bank resolution is not yet exercised by the stress suite"
  return 42
}
