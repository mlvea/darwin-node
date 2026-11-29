#!/usr/bin/env bash
# Pull-based hardware gate for one Apple-silicon Mac Mini.
# There is no GitHub self-hosted runner. An operator runs this on the Mac.
#
# Exit 0: every requested stage passed.
# Exit 1: a stage failed.
# Exit 2: stopped at the first hardware-pending stage. That is not a pass.
#
#   ./scripts/hw-gate.sh --stage 0
#   ./scripts/hw-gate.sh --stage all --trace "$PWD/.cache/hw-gate/trace.jsonl"
#
# --stage 0 can exit 0. The default stage is all: stage 0, then 1, 2, 3,
# 4a, 4b. Stages 1-4 are skeletons until a real guest exists. They skip,
# and the script exits 2 so a green log cannot be read as a full pass.
# DARWIN_NODE_HW_GATE_EXECUTE=1 makes those skeletons fail instead of skip.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
STAGE="all"
TRACE="${DARWIN_NODE_HW_GATE_TRACE:-$ROOT/.cache/hw-gate/trace.jsonl}"

usage() {
  echo "usage: $0 [--stage 0|1|2|3|4a|4b|all] [--trace PATH]" >&2
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --stage)
      STAGE="${2:-}"
      shift 2
      ;;
    --trace)
      TRACE="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage
      exit 1
      ;;
  esac
done

os="$(uname -s)"
arch="$(uname -m)"
if [[ "$os" != "Darwin" || "$arch" != "arm64" ]]; then
  echo "hardware-pending: hw-gate requires darwin/arm64 (this host is ${os}/${arch})" >&2
  exit 2
fi

mkdir -p "$(dirname "$TRACE")"
export DARWIN_NODE_HW_GATE_TRACE="$TRACE"
export DARWIN_NODE_ROOT="$ROOT"
# The Stage 0 nofile check reads this process's rlimit. Raising it here
# lets a login shell that defaults lower still satisfy MinNOFILE.
ulimit -n 65536 || true

run_stage() {
  local name="$1"
  local re="$2"
  local timeout="$3"
  local race="${4:-}"
  local log
  log="$(mktemp)"
  set +e
  # shellcheck disable=SC2086
  (cd "$ROOT" && go test -tags hwgate -count=1 ${race} -timeout "$timeout" -json ./test/hwgate/ -run "$re") >"$log"
  local rc=$?
  set -e
  if grep -q '"Action":"fail"' "$log"; then
    echo "stage ${name} failed; trace ${TRACE}" >&2
    cat "$log" >&2
    rm -f "$log"
    exit 1
  fi
  if grep -q '"Action":"skip"' "$log"; then
    echo "stage ${name} hardware-pending; trace ${TRACE}" >&2
    rm -f "$log"
    exit 2
  fi
  if [[ "$rc" -ne 0 ]]; then
    echo "stage ${name} go test exit ${rc}; trace ${TRACE}" >&2
    cat "$log" >&2
    rm -f "$log"
    exit 1
  fi
  rm -f "$log"
  echo "stage ${name} passed; trace ${TRACE}"
}

stage0() { run_stage 0 '^TestHW_Stage0$' 2m; }
stage1() { run_stage 1 '^(TestHW_Stage1|TestHW_ClonefileUnderDualSlotIO)$' 15m; }
stage2() { run_stage 2 '^(TestHW_Stage2|TestHW_VZContractWithRaceDetector)$' 30m -race; }
stage3() { run_stage 3 '^(TestHW_Stage3|TestHW_VirtioFSReadOnlyAndSymlinkEscape)$' 20m; }
stage4a() { run_stage 4a '^(TestHW_Stage4A|TestHW_VsockHalfCloseAndGCRetention|TestHW_NodeRestartVsHostRebootReconciliation|TestHW_DualSlotMemoryPressureUnderRace)$' 70m -race; }
stage4b() { run_stage 4b '^TestHW_Stage4B$' 25h; }

case "$STAGE" in
  0|stage0) stage0 ;;
  1|stage1) stage1 ;;
  2|stage2) stage2 ;;
  3|stage3) stage3 ;;
  4a|4A|stage4a) stage4a ;;
  4b|4B|stage4b) stage4b ;;
  all)
    stage0
    stage1
    stage2
    stage3
    stage4a
    stage4b
    ;;
  *)
    echo "unknown stage: $STAGE" >&2
    usage
    exit 1
    ;;
esac

echo "hw-gate: requested stages passed; trace ${TRACE}"
exit 0
