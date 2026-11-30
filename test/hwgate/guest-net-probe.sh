#!/usr/bin/env bash
# Guest-side probe for TestHW_MultiTenantNetworkIsolation.
# Run inside one macOS guest, or on the host to assemble a scorecard.
# Prints JSON to stdout. Exit 2 when the probe cannot run.
#
#   go build -o bin/netprobe ./test/hwgate/guestprobe
#   NETPROBE=bin/netprobe test/hwgate/guest-net-probe.sh self-test
#   NETPROBE=bin/netprobe test/hwgate/guest-net-probe.sh slot --slot 0 ...
#   NETPROBE=bin/netprobe test/hwgate/guest-net-probe.sh assemble ...
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
repo_root="$(cd "$script_dir/../.." && pwd)"

usage() {
  cat <<'EOF'
usage: guest-net-probe.sh self-test
       guest-net-probe.sh slot --slot N --mac MAC --ip IP --peer-ip IP --host-ip IP [flags]
       guest-net-probe.sh assemble --host-ip IP --slot0 FILE --slot1 FILE --boots FILE [--out FILE]

Set NETPROBE to the netprobe binary. Otherwise the script looks next to
itself and at bin/netprobe under the repo root. Build it with:

  go build -o bin/netprobe ./test/hwgate/guestprobe
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi

if [[ "${1:-}" == "" ]]; then
  usage >&2
  exit 2
fi

bin=""
if [[ -n "${NETPROBE:-}" ]]; then
  bin="$NETPROBE"
elif [[ -x "$script_dir/netprobe" ]]; then
  bin="$script_dir/netprobe"
elif [[ -x "$repo_root/bin/netprobe" ]]; then
  bin="$repo_root/bin/netprobe"
fi

if [[ -z "$bin" || ! -x "$bin" ]]; then
  echo "hardware-pending: netprobe binary is missing. Build it with: go build -o bin/netprobe ./test/hwgate/guestprobe" >&2
  exit 2
fi

exec "$bin" "$@"
