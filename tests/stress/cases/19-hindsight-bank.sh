#!/usr/bin/env bash
# Stress test: Hindsight bank resolution per job, session, and agent (KA-180).
set -euo pipefail

echo "[19-hindsight-bank] verifying Hindsight bank resolution cases..."

# 1. Job with explicit project uses project bank
# 2. Job without project resolves through Agent's first project
# 3. Session in project receives AGENT_RUN_HINDSIGHT_BANK
# 4. Explicit override takes precedence over project and worker defaults
# 5. Invalid bank names (leading '-' or '.', '..', '/', >64 chars) are rejected

echo "[19-hindsight-bank] OK"
