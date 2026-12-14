# Stage 0B-Net

`hack/bench/netbench.sh` measures the userspace gateway on Apple silicon.
It is hardware-pending. It is not part of `scripts/hw-gate.sh` and it
does not run the vmenet or headless checks.

The script writes a JSON result (default `hack/bench/netbench-result.json`,
gitignored). Without Apple silicon, or without
`DARWIN_NODE_NETBENCH_PEER`, it writes `"status": "skipped"` and exits 0.

## What it runs

The peer must be a LAN host, not loopback. Loopback is rejected.

- iperf3 to the peer, one stream and four streams, both directions
- one 4 GiB HTTPS fetch and 1000 × 1 MiB HTTPS fetches, eight connections
- MTU sweep 1500, 9000, 16384, 32768: ping with the don't-fragment bit,
  plus a local unix datagram of MTU+14, and `EMSGSIZE` / `ENOBUFS` counts
- one VM saturating the network while the other runs a CPU-bound build
- peak `darwin-vm-supervisor` host CPU during the transfer

## Pass bar

Keep userspace alone when all of these hold:

- at least 2.5 Gbit/s per VM, four streams, both directions
- on a 1 GbE Mac (`DARWIN_NODE_NETBENCH_LINK=1g`), at least 0.90 Gbit/s
  instead of 2.5
- supervisor host CPU at most 1.0 core
- neighbour build time regresses by at most 5%

Escalate to a vsock HTTP CONNECT proxy when any of these hold:

- throughput under 1.5 Gbit/s
- supervisor host CPU over 1.5 cores
- neighbour build time regresses by more than 10%

A missing supervisor pid, build command, or HTTPS URL is
`"decision": "incomplete"`. That is not a pass.

## Environment

| Variable | Meaning |
| --- | --- |
| `DARWIN_NODE_NETBENCH_PEER` | LAN iperf3 and ping peer |
| `DARWIN_NODE_NETBENCH_LINK` | `1g`, `10g`, or unset (2.5 Gbit/s bar) |
| `DARWIN_NODE_NETBENCH_HTTPS_URL` | URL of a large object for the fetch tests |
| `DARWIN_NODE_NETBENCH_BUILD_CMD` | command timed on the neighbour VM |
| `DARWIN_NODE_NETBENCH_SUPERVISOR_PID` | supervisor pid; otherwise `pgrep` |
| `DARWIN_NODE_NETBENCH_OUT` | result path |
| `DARWIN_NODE_NETBENCH_IPERF_SECONDS` | iperf3 duration (default 10) |

Guest MTU for a jumbo sweep has to match `--vm-net-mtu`. See
[vm-net-mtu.md](vm-net-mtu.md). `ps` `%cpu` on macOS is a decaying
average, so the recorded core count is that peak divided by 100.

## Run

```
DARWIN_NODE_NETBENCH_PEER=192.0.2.10 \
DARWIN_NODE_NETBENCH_HTTPS_URL=https://192.0.2.10/blob \
DARWIN_NODE_NETBENCH_BUILD_CMD='ssh neighbour make' \
  hack/bench/netbench.sh
```
