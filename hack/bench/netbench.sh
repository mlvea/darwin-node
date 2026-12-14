#!/usr/bin/env bash
# Stage 0B-Net. Hardware-pending userspace gateway benchmark.
# This script is not part of scripts/hw-gate.sh. vmenet and headless
# checks stay in that gate until the unprivileged-daemon change lands.
set -euo pipefail

out="${DARWIN_NODE_NETBENCH_OUT:-hack/bench/netbench-result.json}"
peer="${DARWIN_NODE_NETBENCH_PEER:-}"
link="${DARWIN_NODE_NETBENCH_LINK:-unknown}"
https_url="${DARWIN_NODE_NETBENCH_HTTPS_URL:-}"
build_cmd="${DARWIN_NODE_NETBENCH_BUILD_CMD:-}"
sup_pid="${DARWIN_NODE_NETBENCH_SUPERVISOR_PID:-}"
iperf_seconds="${DARWIN_NODE_NETBENCH_IPERF_SECONDS:-10}"
root="$(cd "$(dirname "$0")/../.." && pwd)"
mkdir -p "$(dirname "$out")"
if [[ "$out" != /* ]]; then
	out="$root/$out"
fi

emit() {
	python3 - "$@" <<'PY'
import json, sys
path, status, decision, reason = sys.argv[1:5]
extra = json.loads(sys.argv[5]) if len(sys.argv) > 5 and sys.argv[5] else {}
doc = {
    "stage": "0B-Net",
    "status": status,
    "decision": decision,
    "reason": reason,
    "hardware_pending": True,
    "pass_bar": {
        "gbit_s_4stream_both": 2.5,
        "gbit_s_4stream_both_1gbe": 0.90,
        "supervisor_cores_max": 1.0,
        "neighbor_build_regression_max": 0.05,
    },
    "escalate_if": {
        "gbit_s_below": 1.5,
        "gbit_s_below_1gbe": 0.54,
        "supervisor_cores_above": 1.5,
        "neighbor_build_regression_above": 0.10,
        "note": "On a 1 GbE link the 1.5 Gbit/s escalate line is scaled by 1.5/2.5 onto the 0.90 pass bar (0.54). A 1 GbE link cannot reach 1.5 Gbit/s.",
    },
}
doc.update(extra)
with open(path, "w", encoding="utf-8") as f:
    json.dump(doc, f, indent=2)
    f.write("\n")
PY
}

is_loopback() {
	case "$1" in
	127.* | ::1 | localhost | "[::1]") return 0 ;;
	*) return 1 ;;
	esac
}

if [[ -n "$peer" ]] && is_loopback "$peer"; then
	echo "netbench: peer must be a LAN host, not loopback ($peer)" >&2
	emit "$out" "error" "incomplete" "loopback peer is not a measurement" \
		"$(python3 -c 'import json,sys; print(json.dumps({"peer":sys.argv[1]}))' "$peer")"
	exit 1
fi

os="$(uname -s)"
arch="$(uname -m)"
if [[ "$os" != "Darwin" || "$arch" != "arm64" || -z "$peer" ]]; then
	reason="needs Apple silicon and DARWIN_NODE_NETBENCH_PEER"
	emit "$out" "skipped" "skipped" "$reason" \
		"$(python3 -c 'import json,sys; print(json.dumps({"host":sys.argv[1],"peer":sys.argv[2]}))' "$os/$arch" "$peer")"
	exit 0
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

bps_of() {
	python3 - "$1" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    d = json.load(f)
end = d.get("end") or {}
for key in ("sum_received", "sum_sent", "sum"):
    block = end.get(key) or {}
    if "bits_per_second" in block:
        print(block["bits_per_second"])
        raise SystemExit
print(0)
PY
}

run_iperf() {
	local label="$1"
	shift
	if ! command -v iperf3 >/dev/null 2>&1; then
		echo 0
		return
	fi
	iperf3 "$@" -J >"$work/$label.json" 2>"$work/$label.err" || true
	bps_of "$work/$label.json" 2>/dev/null || echo 0
}

if [[ -z "$sup_pid" ]]; then
	sup_pid="$(pgrep -x darwin-vm-supervisor | head -n 1 || true)"
fi
if [[ -z "$sup_pid" ]]; then
	sup_pid="$(pgrep -f 'darwin-node --role=supervisor' | head -n 1 || true)"
fi

# The sampler is a background subshell, so it records samples in a file.
# A variable updated there would not be visible after it exits.
cpu_log="$work/cpu"
: >"$cpu_log"
cpu_pid=""
if [[ -n "$sup_pid" ]]; then
	(
		while true; do
			raw="$(ps -o %cpu= -p "$sup_pid" 2>/dev/null | awk '{print $1}' || true)"
			if [[ -n "$raw" ]]; then
				echo "$raw" >>"$cpu_log"
			fi
			sleep 1
		done
	) &
	cpu_pid=$!
fi
netstat -s >"$work/netstat.before" 2>/dev/null || true

up1="$(run_iperf up1 -c "$peer" -t "$iperf_seconds")"
down1="$(run_iperf down1 -c "$peer" -t "$iperf_seconds" -R)"
up4="$(run_iperf up4 -c "$peer" -t "$iperf_seconds" -P 4)"
down4="$(run_iperf down4 -c "$peer" -t "$iperf_seconds" -P 4 -R)"

https_ok=false
https_detail="unset"
if [[ -n "$https_url" ]] && command -v curl >/dev/null 2>&1; then
	https_detail="ok"
	if ! curl -fsS --http1.1 -o /dev/null --range 0-4294967295 "$https_url" >"$work/https4g.err" 2>&1; then
		https_ok=false
		https_detail="4GiB fetch failed"
	else
		fail=0
		for i in $(seq 0 999); do
			start=$((i * 1048576))
			end=$((start + 1048576 - 1))
			echo "$start-$end"
		done | xargs -P 8 -n 1 -I{} curl -fsS -o /dev/null --range {} "$https_url" || fail=1
		if [[ "$fail" -eq 0 ]]; then
			https_ok=true
		else
			https_detail="1MiB fetches failed"
		fi
	fi
fi

baseline_s=""
during_s=""
if [[ -n "$build_cmd" ]]; then
	baseline_s="$(TIMEFORMAT=%R; { time bash -c "$build_cmd" >/dev/null; } 2>&1)"
	iperf3 -c "$peer" -t "$iperf_seconds" -P 4 >/dev/null 2>&1 &
	iperf_bg=$!
	during_s="$(TIMEFORMAT=%R; { time bash -c "$build_cmd" >/dev/null; } 2>&1)"
	wait "$iperf_bg" || true
fi

if [[ -n "$cpu_pid" ]]; then
	kill "$cpu_pid" 2>/dev/null || true
	wait "$cpu_pid" 2>/dev/null || true
fi
netstat -s >"$work/netstat.after" 2>/dev/null || true
cpu_cores="$(python3 - "$cpu_log" <<'PY'
import sys
vals = []
with open(sys.argv[1], encoding="utf-8") as f:
    for line in f:
        line = line.strip()
        if line:
            vals.append(float(line))
print(f"{max(vals) / 100.0:.4f}" if vals else "")
PY
)"
drop_delta="$(python3 - "$work/netstat.before" "$work/netstat.after" <<'PY'
import re, sys
def counts(path):
    out = {}
    try:
        lines = open(path, encoding="utf-8", errors="replace")
    except OSError:
        return out
    for line in lines:
        low = line.lower()
        if not any(w in low for w in ("drop", "overflow", "nobuf", "emsgsize", "full")):
            continue
        nums = [int(n) for n in re.findall(r"\d+", line)]
        if nums:
            out[line.strip()] = nums[-1]
    return out
before, after = counts(sys.argv[1]), counts(sys.argv[2])
delta = 0
for key, val in after.items():
    delta += max(0, val - before.get(key, 0))
print(delta)
PY
)"

mtu_json="$(python3 - "$peer" <<'PY'
import json, os, socket, errno, subprocess, sys
peer = sys.argv[1]
rows = []
for mtu in (1500, 9000, 16384, 32768):
    payload = mtu - 28
    ping = subprocess.run(
        ["ping", "-D", "-c", "3", "-W", "1000", "-s", str(payload), peer],
        capture_output=True, text=True,
    )
    frame = mtu + 14
    a, b = socket.socketpair(socket.AF_UNIX, socket.SOCK_DGRAM)
    emsg = enobufs = 0
    try:
        a.send(b"x" * frame)
        kind = "ok"
    except OSError as exc:
        if exc.errno == errno.EMSGSIZE:
            emsg = 1
            kind = "EMSGSIZE"
        elif exc.errno == errno.ENOBUFS:
            enobufs = 1
            kind = "ENOBUFS"
        else:
            kind = f"errno-{exc.errno}"
    finally:
        a.close()
        b.close()
    rows.append({
        "mtu": mtu,
        "ping_ok": ping.returncode == 0,
        "datagram": kind,
        "emsgsize": emsg,
        "enobufs": enobufs,
    })
print(json.dumps(rows))
PY
)"

python3 - "$out" "$peer" "$link" "$up1" "$down1" "$up4" "$down4" "$cpu_cores" "$sup_pid" \
	"$https_ok" "$https_detail" "$baseline_s" "$during_s" "$mtu_json" "$https_url" "$build_cmd" "$drop_delta" <<'PY'
import json, sys
(path, peer, link, up1, down1, up4, down4, cpu, pid, https_ok, https_detail,
 baseline, during, mtu_json, https_url, build_cmd, drop_delta) = sys.argv[1:]
def num(s):
    try:
        return float(s)
    except ValueError:
        return None
up1, down1, up4, down4 = num(up1), num(down1), num(up4), num(down4)
cpu = num(cpu)
base, dur = num(baseline), num(during)
regression = None
if base and dur is not None and base > 0:
    regression = (dur - base) / base
complete = all(v is not None and v > 0 for v in (up1, down1, up4, down4))
complete = complete and bool(pid) and cpu is not None
complete = complete and bool(https_url) and https_ok == "true"
complete = complete and bool(build_cmd) and regression is not None
pass_gbps = 0.90 if link == "1g" else 2.5
esc_gbps = 0.54 if link == "1g" else 1.5
worst = None
if up4 is not None and down4 is not None:
    worst = min(up4, down4) / 1e9
decision = "incomplete"
reason = "measurement incomplete"
if complete and worst is not None:
    escalate = worst < esc_gbps or cpu > 1.5 or regression > 0.10
    keep = worst >= pass_gbps and cpu <= 1.0 and regression <= 0.05
    if escalate:
        decision = "escalate_vsock_proxy"
        reason = "below the userspace-only bar"
    elif keep:
        decision = "keep_userspace"
        reason = "met the userspace-only bar"
    else:
        decision = "incomplete"
        reason = "finished, met neither the pass bar nor the escalate threshold"
doc = {
    "stage": "0B-Net",
    "status": "measured",
    "decision": decision,
    "reason": reason,
    "hardware_pending": True,
    "host": "Darwin/arm64",
    "peer": peer,
    "link": link,
    "iperf_bits_per_second": {
        "up_1": up1, "down_1": down1, "up_4": up4, "down_4": down4,
    },
    "https": {"ok": https_ok == "true", "detail": https_detail},
    "supervisor_pid": pid or None,
    "supervisor_cpu_cores": cpu,
    "neighbor_build_seconds": {"baseline": base, "during": dur},
    "neighbor_build_regression": regression,
    "mtu_sweep": json.loads(mtu_json),
    "drop_count_delta": int(drop_delta or "0"),
    "pass_bar": {
        "gbit_s_4stream_both": 2.5,
        "gbit_s_4stream_both_1gbe": 0.90,
        "supervisor_cores_max": 1.0,
        "neighbor_build_regression_max": 0.05,
    },
    "escalate_if": {
        "gbit_s_below": 1.5,
        "gbit_s_below_1gbe": 0.54,
        "supervisor_cores_above": 1.5,
        "neighbor_build_regression_above": 0.10,
    },
}
with open(path, "w", encoding="utf-8") as f:
    json.dump(doc, f, indent=2)
    f.write("\n")
PY
