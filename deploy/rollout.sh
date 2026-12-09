#!/usr/bin/env bash
#
# Upgrade the SuperWisdom panel binary on Linux with a health check and
# automatic rollback.
#
# The current binary and systemd unit are copied to
# <install root>/backups/rollout-<UTC timestamp>/ before anything changes. The
# newest five rollout directories are kept; older ones are removed on success.
# If the new binary does not answer /api/healthz, the backup is restored and the
# previous version is started again.
#
# Usage:
#   sudo ./deploy/rollout.sh --binary ./bin/superwisdom-panel
#   sudo ./deploy/rollout.sh ./bin/superwisdom-panel
#
# Environment overrides are the same as deploy/install-linux.sh:
#   SWP_INSTALL_ROOT, SWP_CONFIG_DIR, SWP_DATA_DIR, SWP_SERVICE_NAME,
#   SWP_LISTEN, SWP_BINARY, SWP_UNIT_DIR, SWP_MANAGED_ROOTS.
#   SWP_HEALTH_RETRIES (default 20), SWP_HEALTH_INTERVAL (default 1),
#   SWP_BACKUP_KEEP (default 5).

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

SWP_INSTALL_ROOT="${SWP_INSTALL_ROOT:-/opt/superwisdom}"
SWP_CONFIG_DIR="${SWP_CONFIG_DIR:-/etc/superwisdom}"
SWP_DATA_DIR="${SWP_DATA_DIR:-/var/lib/superwisdom}"
SWP_SERVICE_NAME="${SWP_SERVICE_NAME:-superwisdom-panel.service}"
SWP_LISTEN="${SWP_LISTEN:-127.0.0.1:32684}"
SWP_BINARY="${SWP_BINARY:-}"
SWP_UNIT_DIR="${SWP_UNIT_DIR:-/etc/systemd/system}"
SWP_HEALTH_RETRIES="${SWP_HEALTH_RETRIES:-20}"
SWP_HEALTH_INTERVAL="${SWP_HEALTH_INTERVAL:-1}"
SWP_BACKUP_KEEP="${SWP_BACKUP_KEEP:-5}"

BINARY_ARG=""

usage() {
  sed -n '3,20p' "${BASH_SOURCE[0]}" | sed -e 's/^# \{0,1\}//'
}

die() {
  printf 'rollout: %s\n' "$*" >&2
  exit 1
}

log() {
  printf '[rollout] %s\n' "$*"
}

while (($# > 0)); do
  case "$1" in
  --binary)
    (($# >= 2)) || die "--binary requires a path"
    BINARY_ARG="$2"
    shift 2
    ;;
  --binary=*)
    BINARY_ARG="${1#*=}"
    shift
    ;;
  -h | --help)
    usage
    exit 0
    ;;
  -*)
    die "unknown argument: $1 (see --help)"
    ;;
  *)
    [[ -z "$BINARY_ARG" ]] || die "only one binary path may be given"
    BINARY_ARG="$1"
    shift
    ;;
  esac
done

if (($(id -u) != 0)); then
  die "must run as root (for example: sudo $0)"
fi

if ! command -v systemctl >/dev/null 2>&1; then
  die "systemctl is required; this host does not look systemd-based"
fi

if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
  die "curl or wget is required for the health check"
fi

if [[ ! "$SWP_SERVICE_NAME" =~ ^[A-Za-z0-9_.@:-]+\.service$ ]]; then
  die "SWP_SERVICE_NAME must be a plain systemd unit name ending in .service"
fi

if [[ -n "$BINARY_ARG" ]]; then
  SWP_BINARY="$BINARY_ARG"
fi
if [[ -z "$SWP_BINARY" ]]; then
  for candidate in "$SCRIPT_DIR/superwisdom-panel" "$PWD/superwisdom-panel"; do
    if [[ -f "$candidate" ]]; then
      SWP_BINARY="$candidate"
      break
    fi
  done
fi
[[ -n "$SWP_BINARY" ]] || die "new binary not found; pass --binary <path> or set SWP_BINARY"
[[ -f "$SWP_BINARY" ]] || die "new binary does not exist: $SWP_BINARY"

INSTALLED_BINARY="$SWP_INSTALL_ROOT/bin/superwisdom-panel"
UNIT_PATH="$SWP_UNIT_DIR/$SWP_SERVICE_NAME"
BACKUP_ROOT="$SWP_INSTALL_ROOT/backups"

[[ -f "$INSTALLED_BINARY" ]] || die "panel is not installed at $INSTALLED_BINARY; run deploy/install-linux.sh first"
[[ -f "$UNIT_PATH" ]] || die "systemd unit not found: $UNIT_PATH"
systemctl cat "$SWP_SERVICE_NAME" >/dev/null 2>&1 ||
  die "systemd does not know $SWP_SERVICE_NAME; run deploy/install-linux.sh first"

timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
backup_dir="$BACKUP_ROOT/rollout-$timestamp"
backup_binary="$backup_dir/superwisdom-panel"
backup_unit="$backup_dir/$SWP_SERVICE_NAME"

install -d -m 0755 -o root -g root "$BACKUP_ROOT"
install -d -m 0700 -o root -g root "$backup_dir"
cp -a "$INSTALLED_BINARY" "$backup_binary"
cp -a "$UNIT_PATH" "$backup_unit"
log "backup written to $backup_dir"

staged_binary=""
cleanup_staged() {
  if [[ -n "$staged_binary" && -f "$staged_binary" ]]; then
    rm -f -- "$staged_binary"
  fi
}
trap cleanup_staged EXIT

rollback() {
  local reason="$1"
  printf '[rollout] failed: %s\n' "$reason" >&2
  if [[ -f "$backup_binary" ]]; then
    printf '[rollout] restoring %s and restarting the previous version\n' "$backup_binary" >&2
    systemctl stop "$SWP_SERVICE_NAME" >/dev/null 2>&1 || true
    cp -a "$backup_binary" "$INSTALLED_BINARY" || true
    if [[ -f "$backup_unit" ]]; then
      cp -a "$backup_unit" "$UNIT_PATH" || true
    fi
    systemctl daemon-reload || true
    if ! systemctl start "$SWP_SERVICE_NAME"; then
      printf '[rollout] could not restart the previous version; check "systemctl status %s"\n' \
        "$SWP_SERVICE_NAME" >&2
    fi
  fi
  rm -f -- "$staged_binary" 2>/dev/null || true
  exit 1
}

health_host="${SWP_LISTEN%:*}"
case "$health_host" in
0.0.0.0 | "::" | "[::]") health_host="127.0.0.1" ;;
esac
health_url="http://${health_host}:${SWP_LISTEN##*:}/api/healthz"

health_ok() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --max-time 2 "$health_url" >/dev/null 2>&1
  else
    wget -q -T 2 -O /dev/null "$health_url" >/dev/null 2>&1
  fi
}

staged_binary="$(mktemp "$SWP_INSTALL_ROOT/bin/.superwisdom-panel.XXXXXX")"
install -m 0755 -o root -g root "$SWP_BINARY" "$staged_binary"

systemctl stop "$SWP_SERVICE_NAME" || rollback "could not stop $SWP_SERVICE_NAME"
mv -f "$staged_binary" "$INSTALLED_BINARY" || rollback "could not replace $INSTALLED_BINARY"
staged_binary=""
chown root:root "$INSTALLED_BINARY"
chmod 0755 "$INSTALLED_BINARY"
log "installed $INSTALLED_BINARY"

systemctl daemon-reload || rollback "systemctl daemon-reload failed"
systemctl start "$SWP_SERVICE_NAME" || rollback "could not start $SWP_SERVICE_NAME"

healthy=0
for ((attempt = 1; attempt <= SWP_HEALTH_RETRIES; attempt++)); do
  if health_ok; then
    healthy=1
    break
  fi
  sleep "$SWP_HEALTH_INTERVAL"
done

if ((healthy == 0)); then
  journalctl -u "$SWP_SERVICE_NAME" -n 50 --no-pager >&2 || true
  rollback "new version did not answer $health_url after $SWP_HEALTH_RETRIES attempts"
fi

# Keep only the newest N rollout backups. Names sort chronologically because
# they use a UTC timestamp.
shopt -s nullglob
backups=("$BACKUP_ROOT"/rollout-*)
shopt -u nullglob
if ((${#backups[@]} > SWP_BACKUP_KEEP)); then
  mapfile -t ordered < <(printf '%s\n' "${backups[@]}" | sort -r)
  for ((index = SWP_BACKUP_KEEP; index < ${#ordered[@]}; index++)); do
    rm -rf -- "${ordered[index]}"
    log "removed old backup ${ordered[index]}"
  done
fi

printf '\n'
log "rollout succeeded; health check: $health_url"
systemctl --no-pager --full status "$SWP_SERVICE_NAME" || true
