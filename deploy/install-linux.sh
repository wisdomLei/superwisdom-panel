#!/usr/bin/env bash
#
# Install SuperWisdom panel as a systemd service on Linux.
#
# The script is idempotent: it creates the account, directories, admin password
# and panel.env only when they are missing, then installs the binary and unit
# and (re)starts the service. It never prints the admin password and never
# edits the nginx main configuration.
#
# Usage:
#   sudo ./deploy/install-linux.sh --binary ./bin/superwisdom-panel
#   sudo SWP_LISTEN=127.0.0.1:32684 ./deploy/install-linux.sh
#
# Environment overrides:
#   SWP_USER               system account for deployed services (default superwisdom)
#   SWP_GROUP              group for that account (default: same as SWP_USER)
#   SWP_INSTALL_ROOT       program root; deployments go under <root>/apps (default /opt/superwisdom)
#   SWP_CONFIG_DIR         manifests, panel.env and secrets (default /etc/superwisdom)
#   SWP_DATA_DIR           state, audit and retired manifests (default /var/lib/superwisdom)
#   SWP_BINARY             panel binary (default: script directory, then current directory)
#   SWP_SERVICE_NAME       systemd unit name (default superwisdom-panel.service)
#   SWP_LISTEN             panel listen address (default 127.0.0.1:32684)
#   SWP_MANAGED_ROOTS      roots the panel may deploy into (default SWP_INSTALL_ROOT/apps)
#   SWP_UNIT_DIR           systemd unit directory (default /etc/systemd/system)
#   SWP_NGINX_CONF         nginx main configuration to inspect (default /etc/nginx/nginx.conf)
#   SWP_NGINX_SITES_DIR    SuperWisdom nginx site directory (default /etc/nginx/superwisdom.d)
#   SWP_HEALTH_RETRIES     health check attempts (default 20)
#   SWP_HEALTH_INTERVAL    seconds between health checks (default 1)

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

SWP_USER="${SWP_USER:-superwisdom}"
SWP_GROUP="${SWP_GROUP:-$SWP_USER}"
SWP_INSTALL_ROOT="${SWP_INSTALL_ROOT:-/opt/superwisdom}"
SWP_CONFIG_DIR="${SWP_CONFIG_DIR:-/etc/superwisdom}"
SWP_DATA_DIR="${SWP_DATA_DIR:-/var/lib/superwisdom}"
SWP_SERVICE_NAME="${SWP_SERVICE_NAME:-superwisdom-panel.service}"
SWP_LISTEN="${SWP_LISTEN:-127.0.0.1:32684}"
SWP_BINARY="${SWP_BINARY:-}"
SWP_MANAGED_ROOTS="${SWP_MANAGED_ROOTS:-$SWP_INSTALL_ROOT/apps}"
SWP_UNIT_DIR="${SWP_UNIT_DIR:-/etc/systemd/system}"
SWP_NGINX_CONF="${SWP_NGINX_CONF:-/etc/nginx/nginx.conf}"
SWP_NGINX_SITES_DIR="${SWP_NGINX_SITES_DIR:-/etc/nginx/superwisdom.d}"
SWP_HEALTH_RETRIES="${SWP_HEALTH_RETRIES:-20}"
SWP_HEALTH_INTERVAL="${SWP_HEALTH_INTERVAL:-1}"

BINARY_ARG=""

usage() {
  sed -n '3,28p' "${BASH_SOURCE[0]}" | sed -e 's/^# \{0,1\}//'
}

die() {
  printf 'install-linux: %s\n' "$*" >&2
  exit 1
}

log() {
  printf '[install-linux] %s\n' "$*"
}

warn() {
  printf '[install-linux] warning: %s\n' "$*" >&2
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
  *)
    die "unknown argument: $1 (see --help)"
    ;;
  esac
done

if (($(id -u) != 0)); then
  die "must run as root (for example: sudo $0)"
fi

if ! command -v systemctl >/dev/null 2>&1; then
  die "systemctl is required; this installer targets systemd hosts"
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
[[ -n "$SWP_BINARY" ]] || die "panel binary not found; pass --binary <path> or set SWP_BINARY"
[[ -f "$SWP_BINARY" ]] || die "panel binary does not exist: $SWP_BINARY"

BIN_DIR="$SWP_INSTALL_ROOT/bin"
INSTALLED_BINARY="$BIN_DIR/superwisdom-panel"
BACKUP_DIR="$SWP_INSTALL_ROOT/backups"
APPS_DIR="$SWP_INSTALL_ROOT/apps"
SERVICES_DIR="$SWP_CONFIG_DIR/services.d"
SECRETS_DIR="$SWP_CONFIG_DIR/secrets"
PANEL_ENV="$SWP_CONFIG_DIR/panel.env"
PASSWORD_FILE="$SECRETS_DIR/admin-password"
UNIT_PATH="$SWP_UNIT_DIR/$SWP_SERVICE_NAME"
DEPLOY_ROOT="$APPS_DIR"

# --- account ---------------------------------------------------------------

group_exists() {
  if command -v getent >/dev/null 2>&1; then
    getent group "$SWP_GROUP" >/dev/null 2>&1
  else
    grep -q "^${SWP_GROUP}:" /etc/group
  fi
}

if group_exists; then
  log "group $SWP_GROUP already exists"
else
  command -v groupadd >/dev/null 2>&1 || die "groupadd is required to create $SWP_GROUP"
  groupadd --system "$SWP_GROUP"
  log "created group $SWP_GROUP"
fi

if id -u "$SWP_USER" >/dev/null 2>&1; then
  log "user $SWP_USER already exists"
else
  command -v useradd >/dev/null 2>&1 || die "useradd is required to create $SWP_USER"
  login_shell="$(command -v nologin || echo /bin/false)"
  useradd --system --gid "$SWP_GROUP" --home-dir "$SWP_DATA_DIR" \
    --no-create-home --shell "$login_shell" "$SWP_USER"
  log "created system user $SWP_USER (no login shell)"
fi

# --- directories -----------------------------------------------------------

install -d -m 0755 -o root -g root "$SWP_INSTALL_ROOT" "$BIN_DIR" "$BACKUP_DIR" "$APPS_DIR"
install -d -m 0755 -o root -g root "$SWP_CONFIG_DIR" "$SERVICES_DIR"
install -d -m 0700 -o root -g root "$SECRETS_DIR" "$SWP_DATA_DIR" \
  "$SWP_DATA_DIR/state" "$SWP_DATA_DIR/audit" "$SWP_DATA_DIR/retired.d"
install -d -m 0755 -o root -g root "$SWP_UNIT_DIR"
log "directories ready under $SWP_INSTALL_ROOT, $SWP_CONFIG_DIR and $SWP_DATA_DIR"

# --- admin password --------------------------------------------------------

password_created=0
if [[ -s "$PASSWORD_FILE" ]]; then
  log "admin password file already exists; leaving it untouched"
else
  umask 077
  if command -v openssl >/dev/null 2>&1; then
    admin_password_value="$(openssl rand -hex 16)"
  elif [[ -r /dev/urandom ]] && command -v od >/dev/null 2>&1; then
    admin_password_value="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
  else
    die "need openssl or od + /dev/urandom to generate the admin password"
  fi
  [[ ${#admin_password_value} -ge 32 ]] || die "failed to generate a 32-character admin password"
  printf '%s\n' "$admin_password_value" >"$PASSWORD_FILE"
  unset admin_password_value
  chown root:root "$PASSWORD_FILE"
  chmod 0600 "$PASSWORD_FILE"
  password_created=1
  log "generated admin password at $PASSWORD_FILE (content is not printed)"
fi

# --- panel.env -------------------------------------------------------------

if [[ -e "$PANEL_ENV" ]]; then
  log "panel.env already exists; leaving it untouched: $PANEL_ENV"
else
  umask 077
  cat >"$PANEL_ENV" <<EOF
# SuperWisdom panel environment, read by systemd via
# EnvironmentFile=-$PANEL_ENV. Values are literal: systemd does not expand
# variables here. Run "systemctl daemon-reload && systemctl restart $SWP_SERVICE_NAME"
# after changing this file.
SWP_SERVICES_DIR="$SERVICES_DIR"
SWP_DEPLOY_ROOT="$DEPLOY_ROOT"
SWP_MANAGED_ROOTS="$SWP_MANAGED_ROOTS"
SWP_SERVICE_USER="$SWP_USER"
SWP_SERVICE_GROUP="$SWP_GROUP"
SWP_SERVICE_PREFIX="superwisdom-"
SWP_PROTECTED_SERVICES="$SWP_SERVICE_NAME,superwisdom-nginx.service"

# Optional nginx ingress management. Set every value and restart the panel to
# let approved deployments write sites under SWP_NGINX_SITES_DIR. The nginx
# main configuration must already include:
#   include $SWP_NGINX_SITES_DIR/*.conf;
# SWP_NGINX_EXE=
# SWP_NGINX_CONF=
# SWP_NGINX_SITES_DIR=
# SWP_NGINX_CERT=
# SWP_NGINX_KEY=
# SWP_INGRESS_DOMAIN=
EOF
  chown root:root "$PANEL_ENV"
  chmod 0600 "$PANEL_ENV"
  log "wrote $PANEL_ENV"
fi

# --- binary and unit -------------------------------------------------------

staged_binary=""
cleanup_staged() {
  if [[ -n "$staged_binary" && -f "$staged_binary" ]]; then
    rm -f -- "$staged_binary"
  fi
}
trap cleanup_staged EXIT

staged_binary="$(mktemp "$BIN_DIR/.superwisdom-panel.XXXXXX")"
install -m 0755 -o root -g root "$SWP_BINARY" "$staged_binary"

if systemctl is-active --quiet "$SWP_SERVICE_NAME"; then
  systemctl stop "$SWP_SERVICE_NAME"
  log "stopped existing $SWP_SERVICE_NAME for the binary update"
fi
mv -f "$staged_binary" "$INSTALLED_BINARY"
staged_binary=""
chown root:root "$INSTALLED_BINARY"
chmod 0755 "$INSTALLED_BINARY"
log "installed $INSTALLED_BINARY"

unit_tmp="$(mktemp "$SWP_UNIT_DIR/.$SWP_SERVICE_NAME.XXXXXX")"
cat >"$unit_tmp" <<EOF
[Unit]
Description=SuperWisdom panel
After=network.target

[Service]
Type=simple
User=root
WorkingDirectory=$SWP_INSTALL_ROOT
EnvironmentFile=-$PANEL_ENV
ExecStart="$INSTALLED_BINARY" -listen "$SWP_LISTEN" -control -admin-password-file "$PASSWORD_FILE" -audit "$SWP_DATA_DIR/audit/actions.jsonl" -uninstall-state-dir "$SWP_DATA_DIR/state/uninstall.d" -retired-dir "$SWP_DATA_DIR/retired.d" -retired-delete-state-dir "$SWP_DATA_DIR/state/retired-delete.d" -deploy-state-dir "$SWP_DATA_DIR/state/deploy.d"
Restart=on-failure
RestartSec=2
TimeoutStopSec=15

[Install]
WantedBy=multi-user.target
EOF
chown root:root "$unit_tmp"
chmod 0644 "$unit_tmp"
mv -f "$unit_tmp" "$UNIT_PATH"
log "wrote $UNIT_PATH"

systemctl daemon-reload
if systemctl is-enabled --quiet "$SWP_SERVICE_NAME" 2>/dev/null; then
  if ! systemctl restart "$SWP_SERVICE_NAME"; then
    systemctl --no-pager --full status "$SWP_SERVICE_NAME" >&2 || true
    journalctl -u "$SWP_SERVICE_NAME" -n 50 --no-pager >&2 || true
    die "could not restart $SWP_SERVICE_NAME"
  fi
else
  if ! systemctl enable --now "$SWP_SERVICE_NAME"; then
    systemctl --no-pager --full status "$SWP_SERVICE_NAME" >&2 || true
    journalctl -u "$SWP_SERVICE_NAME" -n 50 --no-pager >&2 || true
    die "could not enable and start $SWP_SERVICE_NAME"
  fi
fi

# --- health ----------------------------------------------------------------

health_url="http://${SWP_LISTEN}/api/healthz"
health_host="${SWP_LISTEN%:*}"
case "$health_host" in
0.0.0.0 | "::" | "[::]") health_url="http://127.0.0.1:${SWP_LISTEN##*:}/api/healthz" ;;
esac

have_http_client=0
if command -v curl >/dev/null 2>&1; then
  have_http_client=1
elif command -v wget >/dev/null 2>&1; then
  have_http_client=2
fi

health_ok() {
  case "$have_http_client" in
  1) curl -fsS --max-time 2 "$health_url" >/dev/null 2>&1 ;;
  2) wget -q -T 2 -O /dev/null "$health_url" >/dev/null 2>&1 ;;
  *) return 0 ;;
  esac
}

healthy=0
for ((attempt = 1; attempt <= SWP_HEALTH_RETRIES; attempt++)); do
  if health_ok; then
    healthy=1
    break
  fi
  sleep "$SWP_HEALTH_INTERVAL"
done

if ((have_http_client == 0)); then
  warn "curl and wget are missing; skipped the HTTP health check"
elif ((healthy == 0)); then
  systemctl --no-pager --full status "$SWP_SERVICE_NAME" >&2 || true
  journalctl -u "$SWP_SERVICE_NAME" -n 50 --no-pager >&2 || true
  die "panel did not answer $health_url; see the journal above"
fi

# --- report ----------------------------------------------------------------

printf '\n'
log "service status:"
systemctl --no-pager --full status "$SWP_SERVICE_NAME" || true

printf '\n'
cat <<EOF
SuperWisdom panel is installed.

  Binary:        $INSTALLED_BINARY
  Unit:          $UNIT_PATH
  Environment:   $PANEL_ENV
  Manifests:     $SERVICES_DIR
  Password file: $PASSWORD_FILE (root-only, content not printed)
  Deploy root:   $DEPLOY_ROOT
  Listen:        $SWP_LISTEN (loopback only; publish it through nginx)
  Health:        $health_url

Next steps:
  1. Create a nginx site that proxies https://<panel host> to $SWP_LISTEN.
     Copy deploy/nginx/linux-superwisdom.conf.example and add
     "include $SWP_NGINX_SITES_DIR/*.conf;" to the nginx http {} block.
     Run "nginx -t" before reloading or restarting nginx.
  2. Publish manifests as $SERVICES_DIR/<id>.json (swpctl publish -dir ...).
  3. Optional ingress and deployment: fill the commented nginx values in
     $PANEL_ENV, then "systemctl daemon-reload && systemctl restart $SWP_SERVICE_NAME".
  4. Upgrade later with deploy/rollout.sh, which keeps five backups.
  5. Uninstall with: systemctl disable --now $SWP_SERVICE_NAME
     rm -f $UNIT_PATH && systemctl daemon-reload
     then remove $SWP_INSTALL_ROOT, $SWP_CONFIG_DIR and $SWP_DATA_DIR if the
     data is no longer needed.
EOF

if ((password_created == 1)); then
  printf '\nAdmin password file was generated. Read it locally with:\n  sudo cat %s\n' "$PASSWORD_FILE"
fi

nginx_include_ok=0
if [[ -f "$SWP_NGINX_CONF" ]]; then
  if grep -Eq 'include[[:space:]]+.*superwisdom\.d/\*\.conf' "$SWP_NGINX_CONF" ||
    grep -Fq "${SWP_NGINX_SITES_DIR%/}/*.conf" "$SWP_NGINX_CONF"; then
    nginx_include_ok=1
  fi
fi
if ((nginx_include_ok == 1)); then
  log "nginx main configuration already includes the SuperWisdom site directory"
else
  warn "nginx main configuration ($SWP_NGINX_CONF) does not include $SWP_NGINX_SITES_DIR/*.conf"
  warn "add the include manually, then run 'nginx -t' before reloading nginx"
fi
