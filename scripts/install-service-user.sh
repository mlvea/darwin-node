#!/bin/bash
# Create the _darwinnode service account used by the node LaunchDaemon.
#
# The account is a non-login user: shell /usr/bin/false, no password,
# IsHidden, UID and GID in 400-499, home /var/lib/darwin-node/home.
# A dedicated keychain is created empty so Virtualization.framework has
# a keychain to unlock for the Secure Enclave without a console login.
# The empty keychain password is local preparation, not a cluster secret.
#
# --dry-run prints the commands and does not call dscl or security.
# A real install requires Darwin. Running without --dry-run elsewhere
# exits non-zero.
set -euo pipefail

DRY=0
USER_NAME="_darwinnode"
GROUP_NAME="_darwinnode"
HOME_DIR="/var/lib/darwin-node/home"
SHELL_PATH="/usr/bin/false"
UID_MIN=400
UID_MAX=499
PREFERRED=450
KEYCHAIN_NAME="darwin-node.keychain-db"

usage() {
  echo "usage: $0 [--dry-run|-n]" >&2
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -n|--dry-run)
      DRY=1
      shift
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

if [[ "$DRY" -eq 0 && "$(uname -s)" != "Darwin" ]]; then
  echo "install-service-user: creating ${USER_NAME} requires Darwin (use --dry-run to print the plan)" >&2
  exit 1
fi

run() {
  if [[ "$DRY" -eq 1 ]]; then
    printf '%q ' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

note() {
  if [[ "$DRY" -eq 1 ]]; then
    printf '# %s\n' "$*"
  fi
}

uid_in_use() {
  local id="$1"
  if dscl . -list /Users UniqueID | awk '{print $2}' | grep -qx "$id"; then
    return 0
  fi
  if dscl . -list /Groups PrimaryGroupID | awk '{print $2}' | grep -qx "$id"; then
    return 0
  fi
  return 1
}

choose_uid() {
  local id="$PREFERRED"
  if ! uid_in_use "$id"; then
    echo "$id"
    return 0
  fi
  id="$UID_MIN"
  while [[ "$id" -le "$UID_MAX" ]]; do
    if ! uid_in_use "$id"; then
      echo "$id"
      return 0
    fi
    id=$((id + 1))
  done
  echo "install-service-user: no free uid in ${UID_MIN}-${UID_MAX}" >&2
  return 1
}

dscl_value() {
  local record="$1"
  local attr="$2"
  local line
  line="$(dscl . -read "$record" "$attr")"
  # "UniqueID: 450" -> 450. RealName may contain spaces; keep the rest.
  printf '%s\n' "${line#*: }"
}

require_attr() {
  local record="$1"
  local attr="$2"
  local want="$3"
  local got
  got="$(dscl_value "$record" "$attr")"
  if [[ "$got" != "$want" ]]; then
    echo "install-service-user: ${record} ${attr} is '${got}', want '${want}' (refusing to change it)" >&2
    exit 1
  fi
}

keychain_path() {
  printf '%s\n' "${HOME_DIR}/Library/Keychains/${KEYCHAIN_NAME}"
}

print_plan() {
  local uid="$1"
  local keychain
  keychain="$(keychain_path)"
  note "service account ${USER_NAME} uid range ${UID_MIN}-${UID_MAX} preferred ${uid}"
  note "UserShell ${SHELL_PATH}"
  note "NFSHomeDirectory ${HOME_DIR}"
  note "IsHidden 1"
  note "no password login"
  run dscl . -create "/Groups/${GROUP_NAME}"
  run dscl . -create "/Groups/${GROUP_NAME}" PrimaryGroupID "$uid"
  run dscl . -create "/Groups/${GROUP_NAME}" Password '*'
  run dscl . -create "/Groups/${GROUP_NAME}" RealName "darwin-node service"
  run dscl . -create "/Users/${USER_NAME}"
  run dscl . -create "/Users/${USER_NAME}" UniqueID "$uid"
  run dscl . -create "/Users/${USER_NAME}" PrimaryGroupID "$uid"
  run dscl . -create "/Users/${USER_NAME}" UserShell "$SHELL_PATH"
  run dscl . -create "/Users/${USER_NAME}" NFSHomeDirectory "$HOME_DIR"
  run dscl . -create "/Users/${USER_NAME}" IsHidden 1
  run dscl . -create "/Users/${USER_NAME}" Password '*'
  run dscl . -create "/Users/${USER_NAME}" RealName "darwin-node service"
  run install -d -m 0700 -o "$USER_NAME" -g "$GROUP_NAME" "$HOME_DIR"
  run install -d -m 0700 -o "$USER_NAME" -g "$GROUP_NAME" "${HOME_DIR}/Library/Keychains"
  run sudo -u "$USER_NAME" -- security create-keychain -p "" "$keychain"
  run sudo -u "$USER_NAME" -- security unlock-keychain -p "" "$keychain"
  run sudo -u "$USER_NAME" -- security default-keychain -s "$keychain"
}

verify_existing() {
  local uid gid
  uid="$(dscl_value "/Users/${USER_NAME}" UniqueID)"
  gid="$(dscl_value "/Users/${USER_NAME}" PrimaryGroupID)"
  if [[ "$uid" -lt "$UID_MIN" || "$uid" -gt "$UID_MAX" ]]; then
    echo "install-service-user: ${USER_NAME} UniqueID ${uid} is outside ${UID_MIN}-${UID_MAX} (refusing to change it)" >&2
    exit 1
  fi
  if [[ "$uid" != "$gid" ]]; then
    echo "install-service-user: ${USER_NAME} PrimaryGroupID ${gid} != UniqueID ${uid} (refusing to change it)" >&2
    exit 1
  fi
  require_attr "/Users/${USER_NAME}" UserShell "$SHELL_PATH"
  require_attr "/Users/${USER_NAME}" NFSHomeDirectory "$HOME_DIR"
  require_attr "/Users/${USER_NAME}" IsHidden 1
  require_attr "/Groups/${GROUP_NAME}" PrimaryGroupID "$gid"
}

install_account() {
  local uid keychain
  if dscl . -read "/Users/${USER_NAME}" >/dev/null 2>&1; then
    verify_existing
    uid="$(dscl_value "/Users/${USER_NAME}" UniqueID)"
  else
    uid="$(choose_uid)"
    run dscl . -create "/Groups/${GROUP_NAME}"
    run dscl . -create "/Groups/${GROUP_NAME}" PrimaryGroupID "$uid"
    run dscl . -create "/Groups/${GROUP_NAME}" Password '*'
    run dscl . -create "/Groups/${GROUP_NAME}" RealName "darwin-node service"
    run dscl . -create "/Users/${USER_NAME}"
    run dscl . -create "/Users/${USER_NAME}" UniqueID "$uid"
    run dscl . -create "/Users/${USER_NAME}" PrimaryGroupID "$uid"
    run dscl . -create "/Users/${USER_NAME}" UserShell "$SHELL_PATH"
    run dscl . -create "/Users/${USER_NAME}" NFSHomeDirectory "$HOME_DIR"
    run dscl . -create "/Users/${USER_NAME}" IsHidden 1
    run dscl . -create "/Users/${USER_NAME}" Password '*'
    run dscl . -create "/Users/${USER_NAME}" RealName "darwin-node service"
  fi
  run install -d -m 0700 -o "$USER_NAME" -g "$GROUP_NAME" "$HOME_DIR"
  run install -d -m 0700 -o "$USER_NAME" -g "$GROUP_NAME" "${HOME_DIR}/Library/Keychains"
  keychain="$(keychain_path)"
  if [[ ! -e "$keychain" ]]; then
    run sudo -u "$USER_NAME" -- security create-keychain -p "" "$keychain"
  fi
  run sudo -u "$USER_NAME" -- security unlock-keychain -p "" "$keychain"
  run sudo -u "$USER_NAME" -- security default-keychain -s "$keychain"
}

if [[ "$DRY" -eq 1 ]]; then
  uid="$PREFERRED"
  if command -v dscl >/dev/null 2>&1; then
    if dscl . -read "/Users/${USER_NAME}" >/dev/null 2>&1; then
      uid="$(dscl_value "/Users/${USER_NAME}" UniqueID)"
    else
      uid="$(choose_uid)"
    fi
  fi
  print_plan "$uid"
  exit 0
fi

install_account
echo "install-service-user: ${USER_NAME} ready"
