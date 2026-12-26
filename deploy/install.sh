#!/usr/bin/env bash
# LiveMirror low-level installer / upgrader. Idempotent: safe to run again.
#   sudo ./deploy/install.sh [path/to/livemirror-binary]
# For a new server use ../install.sh (checks prerequisites, asks for the
# panel address, prints the admin login); for upgrades use update.sh.
# Environment (set by install.sh / update.sh):
#   LIVEMIRROR_CONFIG_SRC  config to install when none exists yet
#   LIVEMIRROR_BOOTSTRAP=1 skip the closing summary (the caller prints its own)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC_BIN="${1:-$HERE/../bin/livemirror}"
SVC_USER=livemirror

log()  { printf '\033[1;32m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33mWARN:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31mERROR:\033[0m %s\n' "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || die "run as root (sudo)"
[[ -x "$SRC_BIN" ]] || die "binary $SRC_BIN not found; run 'make build' first"
command -v nginx >/dev/null || die "nginx is not installed"

# Distribution differences (RHEL family vs Debian/Ubuntu), detected here so
# that install.sh, update.sh and manual runs all agree.
#  - nginx workers: user/group "nginx" (RHEL) or "www-data" (Debian/Ubuntu)
if [[ -z ${NGINX_GROUP:-} ]]; then
    NGINX_USER=$(sed -n 's/^[[:space:]]*user[[:space:]]\{1,\}\([A-Za-z0-9_.-]\{1,\}\).*;.*/\1/p' /etc/nginx/nginx.conf 2>/dev/null | awk 'NR==1')
    for u in "$NGINX_USER" nginx www-data; do
        if [[ -n $u ]] && id "$u" &>/dev/null; then NGINX_GROUP=$(id -gn "$u"); break; fi
    done
fi
[[ -n ${NGINX_GROUP:-} ]] && getent group "$NGINX_GROUP" >/dev/null ||
    die "can not tell the nginx group (no 'user' in /etc/nginx/nginx.conf); set NGINX_GROUP=..."
#  - absolute command paths for sudoers and the config
NGINX_BIN=/usr/sbin/nginx
[[ -x $NGINX_BIN ]] || NGINX_BIN=$(command -v nginx)
SYSTEMCTL_BIN=/usr/bin/systemctl
[[ -x $SYSTEMCTL_BIN ]] || SYSTEMCTL_BIN=$(command -v systemctl)
#  - system CA bundle (verifies HTTPS origins)
CA_BUNDLE=""
for f in /etc/pki/tls/certs/ca-bundle.crt /etc/ssl/certs/ca-certificates.crt /etc/ssl/ca-bundle.pem; do
    [[ -f $f ]] && { CA_BUNDLE=$f; break; }
done
[[ -n $CA_BUNDLE ]] || die "no system CA bundle found (install ca-certificates)"
NOLOGIN=$(command -v nologin || echo /usr/sbin/nologin)
log "system: nginx group $NGINX_GROUP, $NGINX_BIN, $SYSTEMCTL_BIN, CA $CA_BUNDLE"

log "service user"
if ! id "$SVC_USER" &>/dev/null; then
    useradd --system --home-dir /var/lib/livemirror --no-create-home --shell "$NOLOGIN" "$SVC_USER"
fi
usermod -a -G "$NGINX_GROUP" "$SVC_USER"

log "binary -> /usr/local/bin/livemirror"
install -m 0755 "$SRC_BIN" /usr/local/bin/livemirror.new
mv -f /usr/local/bin/livemirror.new /usr/local/bin/livemirror
ln -sfn /usr/local/bin/livemirror /usr/bin/livemirror   # sudo's secure_path has no /usr/local/bin
install -d -m 0755 /opt/livemirror
install -m 0644 "$HERE/../README.md" /opt/livemirror/README.md 2>/dev/null || true
install -m 0644 "$HERE/../docs/PRODUCTION.md" /opt/livemirror/PRODUCTION.md 2>/dev/null || true
if [[ -f "$HERE/../update.sh" ]]; then
    log "updater -> /usr/local/sbin/livemirror-update"
    install -m 0755 "$HERE/../update.sh" /usr/local/sbin/livemirror-update
    ln -sfn /usr/local/sbin/livemirror-update /usr/sbin/livemirror-update
fi

log "helpers -> /usr/local/libexec/livemirror/"
install -d -m 0755 /usr/local/libexec/livemirror
for hlp in livemirror-cert livemirror-selinux livemirror-root livemirror-node-update; do
    install -m 0755 -o root -g root "$HERE/$hlp" "/usr/local/libexec/livemirror/$hlp"
done
command -v certbot >/dev/null || warn "certbot is not installed: SSL from the panel will not work (dnf/apt install certbot)"
install -d -m 0755 /etc/letsencrypt   # must exist: the unit makes it writable for certbot

log "directories"
install -d -m 0750 -o root -g "$SVC_USER" /etc/livemirror
install -d -m 0750 -o "$SVC_USER" -g "$SVC_USER" /var/lib/livemirror /var/lib/livemirror/nginx-backups
install -d -m 0755 -o "$SVC_USER" -g "$SVC_USER" /etc/nginx/livemirror /etc/nginx/livemirror/sites
install -d -m 0755 /var/www/livemirror-acme
# Per-mirror origin-auth helper working dirs (license key, registration state).
install -d -m 0700 -o "$SVC_USER" -g "$SVC_USER" /var/lib/livemirror/auth
# Token helpers live here, writable only by root: a panel admin may select a
# helper from this directory but can not add one.
install -d -m 0755 -o root -g root /opt/livemirror/token-helpers
if [[ -d "$HERE/token-helpers" ]]; then
    for hlp in "$HERE/token-helpers"/*; do
        [[ -f $hlp ]] || continue
        case "$hlp" in *.md) mode=0644 ;; *) mode=0755 ;; esac
        install -m "$mode" -o root -g root "$hlp" "/opt/livemirror/token-helpers/$(basename "$hlp")"
    done
fi

if [[ ! -f /etc/livemirror/config.json ]]; then
    log "config -> /etc/livemirror/config.json"
    install -m 0640 -o root -g "$SVC_USER" "${LIVEMIRROR_CONFIG_SRC:-$HERE/config.example.json}" /etc/livemirror/config.json
    # The example is written for RHEL: adapt it to this system.
    sed -i -e "s|\"notify_socket_group\": \"nginx\"|\"notify_socket_group\": \"$NGINX_GROUP\"|" \
        -e "s|\"/etc/pki/tls/certs/ca-bundle.crt\"|\"$CA_BUNDLE\"|" \
        -e "s|\"/usr/sbin/nginx\"|\"$NGINX_BIN\"|" \
        -e "s|\"/usr/bin/systemctl\"|\"$SYSTEMCTL_BIN\"|" /etc/livemirror/config.json
else
    log "keeping existing /etc/livemirror/config.json"
fi

log "sudoers (nginx -t / reload / LiveMirror helpers only)"
install -m 0440 "$HERE/sudoers.livemirror" /etc/sudoers.d/livemirror.tmp
sed -i -e "s|/usr/sbin/nginx -t|$NGINX_BIN -t|" -e "s|/usr/bin/systemctl reload nginx|$SYSTEMCTL_BIN reload nginx|" \
    /etc/sudoers.d/livemirror.tmp
# Only where root turned it on: sudo-rs does not know this setting.
if grep -qsE '^[[:space:]]*Defaults[^#]*[[:space:],]requiretty' /etc/sudoers /etc/sudoers.d/*; then
    echo 'Defaults:livemirror !requiretty' >>/etc/sudoers.d/livemirror.tmp
fi
if visudo -cf /etc/sudoers.d/livemirror.tmp >/dev/null; then
    mv -f /etc/sudoers.d/livemirror.tmp /etc/sudoers.d/livemirror
else
    rm -f /etc/sudoers.d/livemirror.tmp
    die "sudoers file failed validation"
fi

log "kernel: unix datagram queue -> /etc/sysctl.d/90-livemirror.conf"
install -d -m 0755 /etc/sysctl.d   # missing on minimal systems
install -m 0644 "$HERE/sysctl.livemirror.conf" /etc/sysctl.d/90-livemirror.conf
sysctl -q -p /etc/sysctl.d/90-livemirror.conf || warn "could not apply /etc/sysctl.d/90-livemirror.conf"

log "systemd units (livemirror.socket, livemirror.service)"
install -m 0644 "$HERE/livemirror.service" /etc/systemd/system/livemirror.service
install -m 0644 "$HERE/livemirror.socket" /etc/systemd/system/livemirror.socket
sed -i "s/^SupplementaryGroups=.*/SupplementaryGroups=$NGINX_GROUP/" /etc/systemd/system/livemirror.service
sed -i "s/^SocketGroup=.*/SocketGroup=$NGINX_GROUP/" /etc/systemd/system/livemirror.socket
systemctl daemon-reload

# The daemon must be up (notify socket) before nginx starts sending misses,
# but the nginx include must exist before the daemon generates sites.
log "nginx shared config -> /etc/nginx/conf.d/livemirror.conf"
NGX_CONF=/etc/nginx/conf.d/livemirror.conf
NGX_BACKUP=""
if [[ -f $NGX_CONF ]]; then
    NGX_BACKUP="$(mktemp)"
    cp -p "$NGX_CONF" "$NGX_BACKUP"
fi
install -m 0644 "$HERE/nginx/livemirror.conf" "$NGX_CONF"
if ! nginx -t 2>&1; then
    if [[ -n $NGX_BACKUP ]]; then cp -p "$NGX_BACKUP" "$NGX_CONF"; else rm -f "$NGX_CONF"; fi
    die "nginx -t failed with the LiveMirror include; previous state restored"
fi
[[ -n $NGX_BACKUP ]] && rm -f "$NGX_BACKUP"


log "starting livemirror"
systemctl enable livemirror.socket livemirror >/dev/null 2>&1
if ! systemctl is-active --quiet livemirror.socket; then
    # Upgrade from a version that created the socket itself: hand it over.
    systemctl stop livemirror
    systemctl start livemirror.socket
fi
systemctl restart livemirror
sleep 1
systemctl is-active --quiet livemirror || { journalctl -u livemirror -n 30 --no-pager; die "livemirror failed to start"; }

if command -v selinuxenabled >/dev/null && selinuxenabled; then
    log "SELinux is enabled: policy module, labels and boolean"
    "$HERE/selinux/setup.sh" || warn "SELinux setup failed: see deploy/selinux/setup.sh and 'livemirror doctor'"
fi

log "reloading nginx"
systemctl reload nginx

# Only root can read the nginx logs: load earlier requests into the request
# log once (later runs do nothing). Never worth failing an update for.
timeout 300 nice /usr/local/bin/livemirror requests import || warn "earlier requests were not imported: sudo livemirror requests import"

# First install: create the panel admin with a random password.
CRED_FILE=/root/livemirror-panel-credentials.txt
PANEL_PW=""
for _ in 1 2 3 4 5; do
    if /usr/local/bin/livemirror panel status >/dev/null 2>&1; then break; fi
    sleep 1
done
if /usr/local/bin/livemirror -json panel status 2>/dev/null | grep -q '"configured": *false'; then
    PANEL_PW="$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | cut -c1-20)"
    printf '%s\n' "$PANEL_PW" | /usr/local/bin/livemirror panel passwd -user admin -stdin >/dev/null
    umask 077
    printf 'LiveMirror panel\nuser: admin\npassword: %s\n' "$PANEL_PW" > "$CRED_FILE"
fi

log "done: $(/usr/local/bin/livemirror version)"
[[ ${LIVEMIRROR_BOOTSTRAP:-} == 1 ]] && exit 0
echo
/usr/local/bin/livemirror panel status || true
if [[ -n $PANEL_PW ]]; then
    echo
    echo "  Panel login:  admin / $PANEL_PW"
    echo "  (also saved in $CRED_FILE; change it in the panel, then delete that file)"
fi
echo
echo "Next: add a mirror in the panel, or:"
echo "  sudo livemirror mirror add -id directadmin -domain directadmin.example.com \\"
echo "       -origin https://files.directadmin.com -root /mnt/directadmin"
