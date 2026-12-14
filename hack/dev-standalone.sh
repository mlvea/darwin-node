#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="${HOME}/.local/go/bin:${PATH}"
make build
# userspace is the default guest NIC and requires a supervisor.
# The deprecated NAT attachment is selected with the vm-network flag
# set to nat, which logs a warning. See docs/vm-network-opt-in.md.
run_dir="${TMPDIR:-/tmp}/darwin-node-dev-run"
mkdir -p "$run_dir"
exec ./bin/darwin-node \
  --runtime=fake \
  --standalone \
  --allow-nat-workloads \
  --log-level=debug \
  --vm-network=userspace \
  --vm-supervisor=on \
  --vm-supervisor-run-dir="$run_dir"
