#!/usr/bin/env bash
# Configures SELinux for LiveMirror. Idempotent; run by deploy/install.sh
# when SELinux is enabled, or by hand:  sudo ./deploy/selinux/setup.sh
#   - policy module "livemirror" (nginx -> notify socket)
#   - /run/livemirror           -> httpd_var_run_t
#   - every mirror root         -> httpd_sys_content_t (nginx serves them)
#   - httpd_can_network_connect -> on (nginx proxies misses to the origins)
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
log()  { printf '\033[1;32m==>\033[0m %s\n' "$*"; }
die()  { printf '\033[1;31mERROR:\033[0m %s\n' "$*" >&2; exit 1; }

[[ $EUID -eq 0 ]] || die "run as root"
if ! command -v selinuxenabled >/dev/null || ! selinuxenabled; then
    echo "SELinux is disabled: nothing to do"
    exit 0
fi
for c in checkmodule semodule_package semodule semanage restorecon setsebool; do
    command -v $c >/dev/null || die "$c not found (dnf install policycoreutils-python-utils checkpolicy)"
done

log "policy module livemirror"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
checkmodule -M -m -o "$tmp/livemirror.mod" "$HERE/livemirror.te" >/dev/null
semodule_package -o "$tmp/livemirror.pp" -m "$tmp/livemirror.mod"
semodule -i "$tmp/livemirror.pp"

fcontext() { # TYPE REGEX
    if semanage fcontext -l -C | grep -qF "$2 "; then
        semanage fcontext -m -t "$1" "$2"
    else
        semanage fcontext -a -t "$1" "$2"
    fi
}

log "labels: /run/livemirror -> httpd_var_run_t"
fcontext httpd_var_run_t '/run/livemirror(/.*)?'
[[ -d /run/livemirror ]] && restorecon -R /run/livemirror

log "boolean httpd_can_network_connect=on (nginx -> origins)"
setsebool -P httpd_can_network_connect 1

if [[ -x /usr/local/libexec/livemirror/livemirror-selinux ]] && /usr/local/bin/livemirror -json mirror list >/dev/null 2>&1; then
    /usr/local/bin/livemirror -json mirror list | python3 -c 'import json,sys; [print(m["root"]) for m in json.load(sys.stdin)]' |
    while read -r root; do
        log "labels: $root -> httpd_sys_content_t"
        /usr/local/libexec/livemirror/livemirror-selinux label "$root" || true
    done
fi
log "SELinux configured. Check for denials with: ausearch -m avc -ts recent -c nginx"
