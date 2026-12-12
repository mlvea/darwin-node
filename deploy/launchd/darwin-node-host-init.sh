#!/bin/bash
# One-shot root host setup for darwin-node.
# Exits 0 after the directories, tunables, and optional pf anchor are in
# place. Exits non-zero without changing a directory that is a symlink,
# has the wrong owner, or is not mode 0700. It does not stay running and
# it does not open a socket.
set -euo pipefail

PREFIX="${DARWIN_NODE_HOST_INIT_PREFIX:-}"
USER_NAME="${DARWIN_NODE_SERVICE_USER:-_darwinnode}"
GROUP_NAME="${DARWIN_NODE_SERVICE_GROUP:-_darwinnode}"
RUN_DIR="${PREFIX}/var/run/darwin-node"
LIB_DIR="${PREFIX}/var/lib/darwin-node"
ANCHOR="${DARWIN_NODE_PF_ANCHOR:-${PREFIX}/etc/pf.anchors/darwin-node}"
NET_MODE="${DARWIN_NODE_NETWORK_MODE:-nat}"
MAXFILES_FLOOR=65536

die() {
  echo "darwin-node-host-init: $*" >&2
  exit 1
}

stat_gnu() {
  stat --version >/dev/null 2>&1
}

stat_mode() {
  if stat_gnu; then
    stat -c '%a' "$1"
  else
    stat -f '%OLp' "$1"
  fi
}

stat_owner() {
  if stat_gnu; then
    stat -c '%U:%G' "$1"
  else
    stat -f '%Su:%Sg' "$1"
  fi
}

# ensure_dir creates path at mode 0700 owned by the service account.
# The final component must not be a symlink. A missing parent is created
# with mkdir -p, which is how /var -> /private/var still works: only the
# final component is refused when it is a link. An existing directory
# with group or world bits, or a different owner, is left unchanged.
ensure_dir() {
  local path="$1"
  local mode owner parent
  if [[ -L "$path" ]]; then
    die "$path is a symlink"
  fi
  if [[ -e "$path" ]]; then
    if [[ ! -d "$path" ]]; then
      die "$path is not a directory"
    fi
    mode="$(stat_mode "$path")"
    owner="$(stat_owner "$path")"
    if [[ "$mode" != "700" ]]; then
      die "$path mode ${mode}, want 0700"
    fi
    if [[ "$owner" != "${USER_NAME}:${GROUP_NAME}" ]]; then
      die "$path owner ${owner}, want ${USER_NAME}:${GROUP_NAME}"
    fi
    return 0
  fi
  parent="$(dirname "$path")"
  if [[ ! -d "$parent" ]]; then
    mkdir -p "$parent"
  fi
  mkdir -m 0700 "$path"
  chown "${USER_NAME}:${GROUP_NAME}" "$path"
  ensure_dir "$path"
}

raise_floor() {
  local key="$1"
  local floor="$2"
  local cur
  cur="$(sysctl -n "$key")"
  if [[ "$cur" -lt "$floor" ]]; then
    sysctl "${key}=${floor}"
  fi
}

apply_tunables() {
  raise_floor kern.maxfiles "$MAXFILES_FLOOR"
  raise_floor kern.maxfilesperproc "$MAXFILES_FLOOR"
  pmset -a sleep 0
}

# load_pf installs the anchor only for NAT mode. bridged, disabled, and
# userspace skip it. The anchor name sits under com.apple/* so stock
# pf.conf evaluates it. The file is not allowed to be a symlink.
load_pf() {
  case "$NET_MODE" in
    nat) ;;
    bridged|disabled|userspace) return 0 ;;
    *) die "unknown DARWIN_NODE_NETWORK_MODE ${NET_MODE}" ;;
  esac
  if [[ -L "$ANCHOR" ]]; then
    die "pf anchor ${ANCHOR} is a symlink"
  fi
  if [[ ! -f "$ANCHOR" ]]; then
    die "pf anchor ${ANCHOR} is missing"
  fi
  pfctl -a 'com.apple/darwin-node' -f "$ANCHOR"
}

ensure_dir "$RUN_DIR"
ensure_dir "$LIB_DIR"
apply_tunables
load_pf
echo "darwin-node-host-init: ok"
