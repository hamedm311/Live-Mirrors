#!/usr/bin/env bash
# LiveMirror installer for a new server:
#   Ubuntu 20.04+, Debian 11+, AlmaLinux / Rocky / RHEL / CentOS Stream / Oracle Linux 8+
#
#   bash <(curl -fsSL https://raw.githubusercontent.com/hamedm311/Live-Mirrors/main/install.sh)
#
# It checks every prerequisite, installs nginx and certbot, asks how the
# admin panel is reached (IP + port, or a domain with a Let's Encrypt
# certificate), installs LiveMirror and prints the admin login.
#
# Options (all optional; without them the installer asks):
#   --ip IP --port PORT        panel on https://IP:PORT/ (self-signed certificate)
#   --domain DOMAIN            panel on https://DOMAIN/ (Let's Encrypt)
#   --email ADDR               Let's Encrypt account email (optional)
#   --version TAG              install this release instead of the latest
#   --package FILE             install from a downloaded package (offline)
#   --source [--branch NAME]   build from source (needs Go; downloads it if missing)
#   --check                    only check the prerequisites, change nothing
#   --yes                      do not ask for confirmation
#   --no-firewall              leave firewalld / ufw alone
#   --reinstall                run even if LiveMirror is already installed
set -euo pipefail

REPO="${LIVEMIRROR_REPO:-hamedm311/Live-Mirrors}"
BASE=/opt/livemirror
CRED_FILE=/root/livemirror-panel-credentials.txt
INSTALL_ENV=/etc/livemirror/install.env

# ------------------------------------------------------------------ output

if [[ -t 1 ]]; then
    C_G=$'\033[1;32m' C_Y=$'\033[1;33m' C_R=$'\033[1;31m' C_B=$'\033[1m' C_D=$'\033[2m' C_0=$'\033[0m'
else
    C_G="" C_Y="" C_R="" C_B="" C_D="" C_0=""
fi
step() { printf '\n%s==> %s%s\n' "$C_B" "$*" "$C_0"; }
ok()   { printf '  %s✓%s %s\n' "$C_G" "$C_0" "$*"; }
info() { printf '  %s·%s %s\n' "$C_D" "$C_0" "$*"; }
warn() { printf '  %s!%s %s\n' "$C_Y" "$C_0" "$*"; WARNINGS+=("$*"); }
bad()  { printf '  %s✗%s %s\n' "$C_R" "$C_0" "$*"; ERRORS+=("$*"); }
retry() { printf '  %s!%s %s\n' "$C_Y" "$C_0" "$*"; }
die()  { printf '\n%sERROR:%s %s\n' "$C_R" "$C_0" "$*" >&2; exit 1; }
WARNINGS=() ERRORS=()

# Prompts read the terminal, so `curl ... | bash` works too.
TTY=""
if [[ -r /dev/tty ]] && { : </dev/tty; } 2>/dev/null; then TTY=/dev/tty; fi
ask() { # ask VAR "question" [default]
    local __var=$1 __q=$2 __def=${3:-} __ans
    [[ -n $TTY ]] || die "no terminal for the question \"$__q\": pass it as an option (see the top of install.sh)"
    if [[ -n $__def ]]; then __q="$__q [$__def]"; fi
    read -r -p "  $__q: " __ans <"$TTY" || true
    printf -v "$__var" '%s' "${__ans:-$__def}"
}
confirm() { # confirm "question" (default yes)
    [[ $ASSUME_YES == 1 ]] && return 0
    local a
    ask a "$1 (Y/n)" ""
    [[ -z $a || $a =~ ^[Yy] ]]
}

# ------------------------------------------------------------------ options

MODE="" PANEL_IP="" PANEL_PORT="" DOMAIN="" EMAIL="" WANT_VERSION="" PACKAGE=""
SOURCE=0 BRANCH=main CHECK_ONLY=0 ASSUME_YES=0 FIREWALL=1 REINSTALL=0
while [[ $# -gt 0 ]]; do
    case $1 in
        --ip) PANEL_IP=${2:?}; MODE=${MODE:-ip}; shift ;;
        --port) PANEL_PORT=${2:?}; MODE=${MODE:-ip}; shift ;;
        --domain) DOMAIN=${2:?}; MODE=domain; shift ;;
        --email) EMAIL=${2:?}; shift ;;
        --version) WANT_VERSION=${2:?}; shift ;;
        --package) PACKAGE=${2:?}; shift ;;
        --source) SOURCE=1 ;;
        --branch) BRANCH=${2:?}; shift ;;
        --check) CHECK_ONLY=1 ;;
        --yes|-y) ASSUME_YES=1 ;;
        --no-firewall) FIREWALL=0 ;;
        --reinstall) REINSTALL=1 ;;
        -h|--help) sed -n '2,25p' "${BASH_SOURCE[0]}" 2>/dev/null || true; exit 0 ;;
        *) die "unknown option $1 (see --help)" ;;
    esac
    shift
done
[[ $MODE != domain || -z $PANEL_IP$PANEL_PORT ]] || die "use either --domain or --ip/--port"

DOMAIN_RE='^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$'
EMAIL_RE='^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$'
IPV4_RE='^((25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])$'

local_ips() { ip -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1; }
is_local_ip() { local_ips | grep -qxF "$1"; }
default_ip() { ip -4 route get 1.1.1.1 2>/dev/null | awk 'NR==1 {for (i=1;i<NF;i++) if ($i=="src") print $(i+1)}' || true; }
listener() { # listener PORT -> "process" of a TCP listener, or nothing
    ss -Hltnp "sport = :$1" 2>/dev/null | sed -n 's/.*users:(("\([^"]*\)".*/\1/p' | awk 'NR==1'
}
gh_api() { curl -fsSL --max-time 30 -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/$REPO/$1"; }
resolve4() { getent ahostsv4 "$1" 2>/dev/null | awk '{print $1}' | sort -u; }

# ------------------------------------------------------------------ checks

OS_MAJOR="" ARCH="" PKGS=() NGINX_FRESH=0 FAMILY=""

# Package names differ between the families.
pkg_for() { # command -> package
    case $1 in
        sha256sum) echo coreutils ;;
        ss|ip) [[ $FAMILY == debian ]] && echo iproute2 || echo iproute ;;
        flock) echo util-linux ;;
        *) echo "$1" ;;
    esac
}
certbot_timer() { # the renewal timer of the installed certbot, if any
    local t
    for t in certbot-renew.timer certbot.timer snap.certbot.renew.timer; do
        systemctl list-unit-files "$t" --no-legend 2>/dev/null | grep -q "^$t" && { echo "$t"; return; }
    done
}

preflight() {
    step "Checking prerequisites"
    [[ $EUID -eq 0 ]] || die "run as root: sudo bash install.sh (or sudo -i first)"
    ok "running as root"

    # shellcheck disable=SC1091
    . /etc/os-release 2>/dev/null || die "/etc/os-release missing: unsupported system"
    OS_MAJOR=${VERSION_ID:-0}
    OS_MAJOR=${OS_MAJOR%%.*}
    [[ $OS_MAJOR =~ ^[0-9]+$ ]] || OS_MAJOR=0
    local supported="Ubuntu 20.04+, Debian 11+, AlmaLinux/Rocky/RHEL/CentOS Stream/Oracle Linux 8+"
    case " ${ID:-} ${ID_LIKE:-} " in
        *" ubuntu "*|*" debian "*) FAMILY=debian ;;
        *" rhel "*|*" centos "*) FAMILY=rhel ;;
    esac
    case "$FAMILY:${ID:-}" in
        debian:ubuntu) ((OS_MAJOR >= 20)) && ok "operating system: $PRETTY_NAME" || bad "$PRETTY_NAME is too old ($supported)" ;;
        debian:debian) ((OS_MAJOR >= 11 || OS_MAJOR == 0)) && ok "operating system: $PRETTY_NAME" || bad "$PRETTY_NAME is too old ($supported)" ;;
        debian:*) warn "operating system: ${PRETTY_NAME:-$ID} (a Debian/Ubuntu derivative: not tested, continuing)" ;;
        rhel:*) ((OS_MAJOR >= 8)) && ok "operating system: ${PRETTY_NAME:-$ID}" || bad "${PRETTY_NAME:-$ID} is too old ($supported)" ;;
        *) bad "operating system ${PRETTY_NAME:-unknown} is not supported ($supported)" ;;
    esac
    case $(uname -m) in
        x86_64) ARCH=amd64 ;;
        aarch64) ARCH=arm64 ;;
        *) bad "CPU architecture $(uname -m) is not supported (x86_64 or aarch64)" ;;
    esac
    [[ -n $ARCH ]] && ok "architecture: $(uname -m)"
    [[ -d /run/systemd/system ]] && ok "systemd" || bad "systemd is not running (containers without systemd are not supported)"
    case $FAMILY in
        rhel) command -v dnf >/dev/null && ok "package manager: dnf" || bad "dnf not found" ;;
        debian) command -v apt-get >/dev/null && ok "package manager: apt" || bad "apt-get not found" ;;
    esac

    local mem_mb disk_mb
    mem_mb=$(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo)
    if ((mem_mb >= 900)); then ok "memory: ${mem_mb} MB"; else warn "memory: only ${mem_mb} MB (1 GB or more recommended)"; fi
    mkdir -p /var/lib
    disk_mb=$(df -Pm /var/lib | awk 'NR==2 {print $4}')
    if ((disk_mb < 500)); then bad "only ${disk_mb} MB free on /var/lib (500 MB needed for the program and database)"
    elif ((disk_mb < 2048)); then warn "only ${disk_mb} MB free on /var/lib"
    else ok "free space on /var/lib: $((disk_mb / 1024)) GB"; fi
    info "mirror files go to their own folders (e.g. /mnt/<mirror>): plan disk space for them"

    if [[ -z $PACKAGE ]]; then
        if curl -fsS -o /dev/null --max-time 15 "https://api.github.com/repos/$REPO"; then
            ok "GitHub reachable (github.com/$REPO)"
            check_source_of_software
        else
            bad "can not reach api.github.com: check DNS/outbound HTTPS, or download the package elsewhere and use --package FILE"
        fi
    fi

    for p in 80 443; do
        local who
        who=$(listener "$p")
        if [[ -z $who || $who == nginx ]]; then ok "port $p: ${who:-free}"
        else bad "port $p is used by \"$who\": LiveMirror needs nginx on 80/443 (stop or remove $who)"; fi
    done

    if command -v nginx >/dev/null; then
        if nginx -t >/dev/null 2>&1; then ok "nginx installed ($(nginx -v 2>&1 | sed 's#.*/##')), configuration valid"
        else bad "the existing nginx configuration is invalid (nginx -t): fix it first, the installer will not touch it"; fi
    else
        info "nginx: will be installed"
        PKGS+=(nginx)
        NGINX_FRESH=1
    fi
    if command -v certbot >/dev/null; then ok "certbot installed ($(command -v certbot))"
    else info "certbot: will be installed ($([[ $FAMILY == rhel ]] && echo EPEL || echo apt))"; PKGS+=(certbot); fi
    local c
    for c in curl tar sha256sum openssl sudo ss ip flock; do
        command -v "$c" >/dev/null || PKGS+=("$(pkg_for "$c")")
    done
    [[ -f /etc/pki/tls/certs/ca-bundle.crt || -f /etc/ssl/certs/ca-certificates.crt ]] || PKGS+=(ca-certificates)

    if command -v selinuxenabled >/dev/null && selinuxenabled; then
        info "SELinux: $(getenforce) (policy module will be installed)"
        command -v semanage >/dev/null || PKGS+=(policycoreutils-python-utils)
        command -v checkmodule >/dev/null || PKGS+=(checkpolicy)
    else
        info "SELinux: not active"
    fi
    if command -v aa-status >/dev/null && aa-status 2>/dev/null | grep -qw nginx; then
        warn "AppArmor confines nginx on this server: allow it to use /run/livemirror/*.sock if doctor reports notification errors"
    fi

    if [[ $(timedatectl show -p NTPSynchronized --value 2>/dev/null) == yes ]]; then ok "clock synchronised (NTP)"
    else warn "clock is not NTP-synchronised (two-factor codes and certificates need the right time): timedatectl set-ntp true"; fi

    if systemctl is-active --quiet firewalld 2>/dev/null; then info "firewalld active: ports will be opened"
    elif command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then info "ufw active: ports will be opened"
    else info "no active firewalld/ufw: if another firewall (or the provider's) is used, open 80/443 and the panel port there"; fi

    if [[ -x /usr/local/bin/livemirror && $REINSTALL == 0 ]]; then
        printf '\n  LiveMirror %s is already installed on this server.\n' "$(/usr/local/bin/livemirror version 2>/dev/null || echo '?')"
        printf '  To update:  sudo livemirror-update\n  To check:   sudo livemirror doctor\n'
        printf '  (to run this installer anyway: --reinstall)\n'
        exit 0
    fi

    if ((${#ERRORS[@]})); then
        printf '\n%sThe server does not meet these requirements:%s\n' "$C_R" "$C_0"
        printf '  - %s\n' "${ERRORS[@]}"
        exit 1
    fi
    ok "all prerequisites met"
}

# Where the program will come from: a release package (GitHub only), or a
# source build, which needs go.dev and proxy.golang.org. Google refuses
# both from some countries (e.g. Iran), so check before changing anything.
RELEASE_TAG=""
check_source_of_software() {
    if [[ $SOURCE == 0 ]]; then
        if [[ -n $WANT_VERSION ]]; then
            RELEASE_TAG=$WANT_VERSION
            curl -fsS -o /dev/null --max-time 15 "https://api.github.com/repos/$REPO/releases/tags/$WANT_VERSION" ||
                { bad "release $WANT_VERSION not found on github.com/$REPO/releases"; return; }
        else
            RELEASE_TAG=$(gh_api releases/latest 2>/dev/null | sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | awk 'NR==1' || true)
        fi
        if [[ -n $RELEASE_TAG ]]; then
            ok "release $RELEASE_TAG available (ready-made package, no Go needed)"
            return
        fi
        info "no release published on github.com/$REPO yet: LiveMirror would be built from source"
    fi
    local go_ok=0 code before=${#ERRORS[@]}
    for g in "$(command -v go 2>/dev/null)" /usr/local/go/bin/go "$BASE/go/bin/go"; do [[ -x $g ]] && go_ok=1; done
    if ((go_ok == 0)); then
        # Probe the archive itself: go.dev may answer while dl.google.com,
        # where the download is redirected, refuses this server.
        local need
        need=$(curl -fsSL --max-time 15 "https://raw.githubusercontent.com/$REPO/$BRANCH/go.mod" 2>/dev/null | sed -n 's/^go \([0-9.]*\)$/\1/p' || true)
        code=$(curl -sIL -o /dev/null -w '%{http_code}' --max-time 20 "${GO_DOWNLOAD_BASE:-https://go.dev/dl}/go${need:-1}.linux-${ARCH:-amd64}.tar.gz" || true)
        if [[ -z $need || $code != 200 ]]; then
            bad "Go can not be downloaded from this server (${GO_DOWNLOAD_BASE:-go.dev} answered ${code:-nothing}; Google blocks some countries)"
        fi
    fi
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 "${GOPROXY_PROBE:-https://proxy.golang.org/golang.org/x/term/@v/list}" || true)
    if [[ $code != 200 && -z ${GOPROXY:-} ]]; then
        bad "the Go module proxy (proxy.golang.org) answered ${code:-nothing}: dependencies can not be downloaded"
    fi
    if ((${#ERRORS[@]} > before)); then
        ERRORS+=("=> install from a release instead: the maintainer publishes one by pushing a tag (git tag v1.0.0 && git push origin v1.0.0), then run this installer again; or copy a package here and use --package FILE")
    else
        ok "source build possible (go.dev and proxy.golang.org reachable)"
    fi
}

# ------------------------------------------------------------------ questions

choose_access() {
    step "Admin panel address"
    if [[ -z $MODE ]]; then
        cat <<EOF
  How should the admin panel be reached?
    1) IP and port   https://IP:PORT/  (self-signed certificate: the browser warns once)
    2) Domain        https://DOMAIN/   (free Let's Encrypt certificate; the domain must point to this server)
EOF
        local c
        while :; do
            ask c "Choose 1 or 2" "1"
            case $c in 1) MODE=ip; break ;; 2) MODE=domain; break ;; esac
        done
    fi

    if [[ $MODE == ip ]]; then
        while :; do
            [[ -n $PANEL_IP ]] || ask PANEL_IP "Server IP address" "$(default_ip)"
            if [[ ! $PANEL_IP =~ $IPV4_RE ]]; then retry "\"$PANEL_IP\" is not an IPv4 address"; PANEL_IP=""; continue; fi
            is_local_ip "$PANEL_IP" || warn "$PANEL_IP is not an address of this server (NAT?): the panel will listen on all addresses"
            break
        done
        while :; do
            [[ -n $PANEL_PORT ]] || ask PANEL_PORT "Panel port" "8686"
            if [[ ! $PANEL_PORT =~ ^[0-9]+$ ]] || ((PANEL_PORT < 1 || PANEL_PORT > 65535)); then
                retry "invalid port \"$PANEL_PORT\""; PANEL_PORT=""; continue
            fi
            if [[ $PANEL_PORT == 80 || $PANEL_PORT == 443 || $PANEL_PORT == 9686 ]]; then
                retry "port $PANEL_PORT is used by nginx/metrics: choose another"; PANEL_PORT=""; continue
            fi
            local who
            who=$(listener "$PANEL_PORT")
            if [[ -n $who && $who != livemirror ]]; then retry "port $PANEL_PORT is already used by \"$who\""; PANEL_PORT=""; continue; fi
            break
        done
        ok "panel: https://$PANEL_IP:$PANEL_PORT/"
    else
        while :; do
            [[ -n $DOMAIN ]] || ask DOMAIN "Panel domain (e.g. panel.example.com)"
            DOMAIN=$(printf '%s' "$DOMAIN" | tr 'A-Z' 'a-z' | sed 's/\.$//')
            if [[ ! $DOMAIN =~ $DOMAIN_RE ]]; then retry "\"$DOMAIN\" is not a valid domain"; DOMAIN=""; continue; fi
            local addrs here=0 a
            addrs=$(resolve4 "$DOMAIN")
            for a in $addrs; do is_local_ip "$a" && here=1; done
            if [[ -z $addrs ]]; then
                warn "$DOMAIN does not resolve yet: create an A record pointing to $(default_ip)"
            elif ((here)); then
                ok "$DOMAIN resolves to this server ($(echo $addrs))"
                break
            else
                warn "$DOMAIN resolves to $(echo $addrs), not to this server ($(local_ips | grep -v '^127\.\|^::1$\|^fe80' | tr '\n' ' '))"
            fi
            if [[ $ASSUME_YES == 1 ]]; then break; fi
            if confirm "Continue anyway? (only if a NAT/firewall forwards ports 80/443 here; otherwise answer n and fix DNS)"; then
                FORCE_DNS=1
                break
            fi
            DOMAIN=""
        done
        if [[ -z $EMAIL && $ASSUME_YES == 0 && -n $TTY ]]; then
            ask EMAIL "Email for Let's Encrypt expiry notices (optional, Enter to skip)" ""
        fi
        if [[ -n $EMAIL && ! $EMAIL =~ $EMAIL_RE ]]; then warn "ignoring invalid email \"$EMAIL\""; EMAIL=""; fi
        ok "panel: https://$DOMAIN/"
    fi
}
FORCE_DNS=0

# ------------------------------------------------------------------ packages

install_packages() {
    step "Packages"
    ((${#PKGS[@]})) && info "installing: ${PKGS[*]}"
    ((${#PKGS[@]})) && wait_for_packages
    if [[ $FAMILY == debian ]]; then
        export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 NEEDRESTART_MODE=l
        if ((${#PKGS[@]})) && ! pkg_run apt-get "${APT_WAIT[@]}" update -qq; then
            warn "apt-get update failed: package lists may be stale"
            pkg_error
        fi
    fi
    if [[ $FAMILY == rhel && " ${PKGS[*]} " == *" certbot "* ]] && ! rpm -q epel-release >/dev/null 2>&1; then
        if ! dnf -y -q install epel-release >/dev/null 2>&1; then
            # RHEL itself has no epel-release package in its repositories.
            pkg_run dnf -y -q install "https://dl.fedoraproject.org/pub/epel/epel-release-latest-${OS_MAJOR}.noarch.rpm" ||
                warn "could not enable EPEL (needed for certbot)"
        fi
    fi
    local p failed=()
    for p in "${PKGS[@]}"; do
        if pkg_install "$p"; then ok "$p"; else failed+=("$p"); pkg_error; fi
    done
    if ((${#failed[@]})); then
        if [[ " ${failed[*]} " == *" nginx "* ]]; then die "could not install nginx ($PKG_HINT nginx)"; fi
        if [[ " ${failed[*]} " == *" certbot "* && $MODE == domain ]]; then die "could not install certbot, needed for the panel domain ($PKG_HINT certbot)"; fi
        warn "not installed: ${failed[*]}"
    fi
    if ((NGINX_FRESH)); then
        tune_nginx
    fi
    if ! systemctl is-active --quiet nginx; then
        systemctl enable --now nginx >/dev/null 2>&1 || die "nginx failed to start: journalctl -u nginx"
        ok "nginx started"
    fi
    local t
    t=$(certbot_timer)
    if [[ -n $t ]]; then
        systemctl enable --now "$t" >/dev/null 2>&1 && ok "automatic certificate renewal ($t)" || warn "could not enable $t"
    elif command -v certbot >/dev/null; then
        warn "no certbot renewal timer found: make sure 'certbot renew' runs regularly (cron)"
    fi
}

PKG_HINT="" PKG_OUT=""
# A new server is often still installing its own updates and holds the lock.
APT_WAIT=(-o DPkg::Lock::Timeout=600 -o Acquire::Retries=3)
wait_for_packages() {
    if command -v cloud-init >/dev/null && [[ $(cloud-init status 2>/dev/null) == *running* ]]; then
        info "waiting for cloud-init to finish the first boot"
        timeout 600 cloud-init status --wait >/dev/null 2>&1 || true
    fi
    [[ $FAMILY == debian ]] || return 0
    local i
    for ((i = 0; i < 120; i++)); do
        # apt-get update itself does not wait for the lock of the package lists.
        # (unattended-upgrade-shutdown always runs on Ubuntu and means nothing.)
        pgrep -x 'apt|apt-get|dpkg' >/dev/null 2>&1 ||
            pgrep -f '/usr/bin/unattended-upgrade( |$)' >/dev/null 2>&1 || return 0
        if ((i == 0)); then info "waiting for another package installation to finish"; fi
        sleep 5
    done
}
pkg_run() { # pkg_run COMMAND...: up to three attempts, output kept in PKG_OUT
    local i
    for i in 1 2 3; do
        PKG_OUT=$("$@" 2>&1) && return 0
        if ((i < 3)); then sleep $((i * 5)); fi
    done
    return 1
}
pkg_error() { # why the package manager failed
    printf '%s\n' "$PKG_OUT" | grep -v '^[[:space:]]*$' | tail -n 5 | sed 's/^/      /' || true
}
pkg_install() {
    if [[ $FAMILY == debian ]]; then
        PKG_HINT="apt-get install"
        pkg_run apt-get "${APT_WAIT[@]}" install -y -qq --no-install-recommends "$1"
    else
        PKG_HINT="dnf install"
        pkg_run dnf -y -q install "$1"
    fi
}

# Only on an nginx installed by us (no other sites): raise the connection limits.
tune_nginx() {
    local conf=/etc/nginx/nginx.conf bak
    [[ -f $conf ]] || return 0
    bak=$(mktemp)
    cp -p "$conf" "$bak"
    sed -i -E 's/^(\s*)worker_connections\s+[0-9]+;/\1worker_connections 8192;/' "$conf"
    grep -q '^worker_rlimit_nofile' "$conf" || sed -i -E '0,/^events/s//worker_rlimit_nofile 65536;\n\nevents/' "$conf"
    if nginx -t >/dev/null 2>&1; then ok "nginx tuned: worker_connections 8192, worker_rlimit_nofile 65536"
    else cp -p "$bak" "$conf"; warn "nginx tuning skipped (nginx -t failed)"; fi
    rm -f "$bak"
}

# ------------------------------------------------------------------ software

WORK="" REL_DIR="" REL_VERSION="" CHANNEL=release SOURCE_SHA=""
cleanup() { [[ -n $WORK ]] && rm -rf "$WORK"; return 0; }
trap cleanup EXIT


# unpack PACKAGE_FILE -> sets REL_DIR/REL_VERSION
unpack() {
    local tgz=$1 top
    top=$(tar -tzf "$tgz" | awk -F/ 'NR==1 {print $1}')
    [[ $top =~ ^livemirror_[A-Za-z0-9._+-]+_linux_(amd64|arm64)$ ]] || die "$tgz is not a LiveMirror package"
    [[ $top == *_linux_$ARCH ]] || die "$tgz is for ${top##*_linux_}, this server is $ARCH"
    tar -C "$WORK" -xzf "$tgz"
    [[ -x $WORK/$top/bin/livemirror && -f $WORK/$top/deploy/install.sh ]] || die "$tgz is incomplete"
    REL_VERSION=$(cat "$WORK/$top/VERSION")
    stage_release "$WORK/$top"
}

stage_release() { # move a prepared tree to $BASE/releases/$REL_VERSION
    install -d -m 0755 "$BASE/releases"
    REL_DIR="$BASE/releases/$REL_VERSION"
    rm -rf "$REL_DIR"
    mv "$1" "$REL_DIR"
    chown -R root:root "$REL_DIR"
}

fetch_release() {
    local tag=${RELEASE_TAG:-$WANT_VERSION} name
    if [[ -z $tag ]]; then
        tag=$(gh_api releases/latest 2>/dev/null | sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | awk 'NR==1') || true
        if [[ -z $tag ]]; then
            warn "no published release on github.com/$REPO yet: building from source instead"
            fetch_source
            return
        fi
    fi
    name="livemirror_${tag}_linux_${ARCH}.tar.gz"
    info "downloading $name"
    curl -fSL --retry 3 --progress-bar -o "$WORK/$name" "https://github.com/$REPO/releases/download/$tag/$name" ||
        die "download failed: https://github.com/$REPO/releases/download/$tag/$name"
    curl -fsSL --retry 3 -o "$WORK/SHA256SUMS" "https://github.com/$REPO/releases/download/$tag/SHA256SUMS" ||
        die "could not download the checksums of $tag"
    (cd "$WORK" && grep " $name\$" SHA256SUMS | sha256sum -c --status) || die "checksum mismatch for $name: download corrupted or tampered with"
    ok "downloaded and verified $tag"
    unpack "$WORK/$name"
}

ensure_go() { # sets GO to a Go toolchain >= the one in go.mod
    local need=$1 have dir
    for GO in "$(command -v go 2>/dev/null)" /usr/local/go/bin/go "$BASE/go/bin/go"; do
        [[ -x $GO ]] || continue
        have=$("$GO" env GOVERSION 2>/dev/null | sed 's/^go//')
        if [[ -n $have && $(printf '%s\n%s\n' "$need" "$have" | sort -V | awk 'NR==1') == "$need" ]]; then
            ok "Go $have ($GO)"
            return
        fi
    done
    info "downloading Go $need (kept in $BASE/go for updates)"
    dir=$(mktemp -d "$WORK/go.XXXX")
    curl -fSL --retry 3 --progress-bar "${GO_DOWNLOAD_BASE:-https://go.dev/dl}/go${need}.linux-${ARCH}.tar.gz" | tar -C "$dir" -xz ||
        die "could not download Go $need (blocked? set GO_DOWNLOAD_BASE to a mirror, or install a release package)"
    rm -rf "$BASE/go"
    mv "$dir/go" "$BASE/go"
    GO=$BASE/go/bin/go
    ok "Go $need"
}

fetch_source() {
    CHANNEL=source
    SOURCE_SHA=$(gh_api "commits/$BRANCH" | sed -n 's/^  "sha": *"\([0-9a-f]\{40\}\)".*/\1/p' | awk 'NR==1') ||
        die "branch $BRANCH not found on github.com/$REPO"
    [[ -n $SOURCE_SHA ]] || die "could not read the latest commit of $BRANCH"
    info "downloading source $BRANCH@${SOURCE_SHA:0:7}"
    curl -fsSL --retry 3 "https://codeload.github.com/$REPO/tar.gz/$SOURCE_SHA" | tar -C "$WORK" -xz || die "source download failed"
    local src
    src=$(find "$WORK" -mindepth 1 -maxdepth 1 -type d -name '*-*' | awk 'NR==1')
    [[ -f $src/go.mod ]] || die "downloaded source has no go.mod"
    install -d -m 0755 "$BASE"
    ensure_go "$(sed -n 's/^go \([0-9.]*\)$/\1/p' "$src/go.mod")"
    REL_VERSION="src-${SOURCE_SHA:0:7}"
    info "building $REL_VERSION"
    (cd "$src" && CGO_ENABLED=0 GOFLAGS=-mod=mod "$GO" build -trimpath -ldflags "-s -w -X main.version=$REL_VERSION" -o bin/livemirror ./cmd/livemirror) ||
        die "build failed (if proxy.golang.org is blocked, set GOPROXY to a reachable Go module proxy)"
    printf '%s\n' "$REL_VERSION" >"$src/VERSION"
    ok "built $REL_VERSION"
    stage_release "$src"
}

get_software() {
    step "Getting LiveMirror"
    WORK=$(mktemp -d /tmp/livemirror-install.XXXXXX)
    if [[ -n $PACKAGE ]]; then
        [[ -f $PACKAGE ]] || die "package $PACKAGE not found"
        if [[ -f "$(dirname "$PACKAGE")/SHA256SUMS" ]]; then
            (cd "$(dirname "$PACKAGE")" && grep " $(basename "$PACKAGE")\$" SHA256SUMS | sha256sum -c --status) ||
                die "checksum mismatch for $PACKAGE"
            ok "checksum verified"
        else
            warn "no SHA256SUMS next to $PACKAGE: integrity not verified"
        fi
        CHANNEL=package
        unpack "$PACKAGE"
    elif [[ $SOURCE == 1 ]]; then
        fetch_source
    else
        fetch_release
    fi
    ok "release $REL_VERSION in $REL_DIR"
}

# ------------------------------------------------------------------ install

write_config() {
    CONFIG_SRC=""
    [[ -f /etc/livemirror/config.json ]] && { info "keeping the existing /etc/livemirror/config.json"; return; }
    local listen
    if [[ $MODE == ip ]]; then
        if is_local_ip "$PANEL_IP"; then listen="$PANEL_IP:$PANEL_PORT"; else listen=":$PANEL_PORT"; fi
    else
        listen="127.0.0.1:8686" # reachable through an SSH tunnel only; the public entry is the domain
    fi
    CONFIG_SRC="$WORK/config.json"
    sed -e "s|\"listen\": \":8686\"|\"listen\": \"$listen\"|" \
        -e "s|\"email\": \"\"|\"email\": \"$EMAIL\"|" "$REL_DIR/deploy/config.example.json" >"$CONFIG_SRC"
    grep -q "\"listen\": \"$listen\"" "$CONFIG_SRC" || die "could not prepare the configuration"
    "$REL_DIR/bin/livemirror" -config "$CONFIG_SRC" config check >/dev/null || die "generated configuration is invalid"
    ok "configuration: panel listens on $listen"
}

run_installer() {
    step "Installing LiveMirror $REL_VERSION"
    LIVEMIRROR_BOOTSTRAP=1 LIVEMIRROR_CONFIG_SRC="$CONFIG_SRC" "$REL_DIR/deploy/install.sh" "$REL_DIR/bin/livemirror" ||
        die "installation failed (see the messages above)"
    ln -sfn "$REL_DIR" "$BASE/current"
    umask 022
    cat >"$INSTALL_ENV" <<EOF
# Written by install.sh; read by livemirror-update.
REPO=$REPO
CHANNEL=$CHANNEL
BRANCH=$BRANCH
VERSION=$REL_VERSION
SOURCE_SHA=$SOURCE_SHA
INSTALLED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
EOF
}

open_firewall() {
    [[ $FIREWALL == 1 ]] || return 0
    local ports="80, 443$([[ $MODE == ip ]] && echo ", $PANEL_PORT")"
    if systemctl is-active --quiet firewalld 2>/dev/null; then
        step "Firewall (firewalld)"
        firewall-cmd -q --permanent --add-service=http --add-service=https
        [[ $MODE == ip ]] && firewall-cmd -q --permanent --add-port="$PANEL_PORT/tcp"
        firewall-cmd -q --reload
        ok "opened $ports"
    elif command -v ufw >/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
        step "Firewall (ufw)"
        ufw allow 80/tcp >/dev/null
        ufw allow 443/tcp >/dev/null
        [[ $MODE == ip ]] && ufw allow "$PANEL_PORT/tcp" >/dev/null
        ok "opened $ports"
    fi
    return 0
}

panel_domain() {
    [[ $MODE == domain ]] || return 0
    step "Panel domain $DOMAIN (Let's Encrypt)"
    local args=(panel domain "$DOMAIN")
    ((FORCE_DNS)) && args+=(-force)
    if livemirror "${args[@]}"; then
        ok "https://$DOMAIN/ is ready"
        DOMAIN_OK=1
    else
        warn "the certificate for $DOMAIN could not be issued yet (DNS? port 80 blocked?)"
        warn "after fixing it run: sudo livemirror panel domain $DOMAIN"
    fi
}
DOMAIN_OK=0

summary() {
    step "Final check (livemirror doctor)"
    local d
    d=$(livemirror doctor 2>&1 || true)
    printf '%s\n' "$d" | grep -E '^[✗!]' | sed 's/^/  /' || true
    printf '  %s\n' "$(printf '%s\n' "$d" | tail -1)"

    local user pw url fp
    user=$(sed -n 's/^user: //p' "$CRED_FILE" 2>/dev/null || true)
    pw=$(sed -n 's/^password: //p' "$CRED_FILE" 2>/dev/null || true)
    if [[ $MODE == domain ]]; then url="https://$DOMAIN/"; else url="https://$PANEL_IP:$PANEL_PORT/"; fi
    fp=$(livemirror -json panel status 2>/dev/null | sed -n 's/.*"cert_sha256": *"\([0-9a-f]*\)".*/\1/p' || true)

    printf '\n%s══════════════════════════════════════════════════════════════%s\n' "$C_G" "$C_0"
    printf '%s  LiveMirror %s is installed%s\n\n' "$C_B" "$REL_VERSION" "$C_0"
    printf '  Panel:     %s\n' "$url"
    if [[ ${LIVEMIRROR_HIDE_LOGIN:-} == 1 ]]; then # the output is shown elsewhere
        printf '  Login:     in %s\n' "$CRED_FILE"
    elif [[ -n $pw ]]; then
        printf '  Username:  %s\n  Password:  %s\n' "${user:-admin}" "$pw"
        printf '  %s(also in %s: change the password in the panel, then delete that file)%s\n' "$C_D" "$CRED_FILE" "$C_0"
    else
        printf '  Username:  existing admin account kept (reset: sudo livemirror panel passwd)\n'
    fi
    if [[ $MODE == ip ]]; then
        printf '  %sSelf-signed certificate: the browser warns once. Its SHA-256 fingerprint:%s\n  %s\n' "$C_D" "$C_0" "$fp"
    elif [[ $DOMAIN_OK == 0 ]]; then
        printf '  %sUntil the certificate is issued, reach the panel through an SSH tunnel:%s\n' "$C_Y" "$C_0"
        printf '    ssh -L 8686:127.0.0.1:8686 root@%s   then open https://localhost:8686/\n' "$(default_ip)"
    fi
    printf '\n  Update:    sudo livemirror-update\n'
    printf '  Check:     sudo livemirror doctor\n'
    printf '  Guide:     %s/PRODUCTION.md\n' "$BASE"
    printf '%s══════════════════════════════════════════════════════════════%s\n' "$C_G" "$C_0"
    if ((${#WARNINGS[@]})); then
        printf '\n  Warnings:\n'
        printf '   - %s\n' "${WARNINGS[@]}"
    fi
    printf '\n  Next: add a mirror in the panel (Mirrors → New), point its domain here, then issue its certificate.\n'
}

# ------------------------------------------------------------------ main

printf '%sLiveMirror installer%s  (github.com/%s)\n' "$C_B" "$C_0" "$REPO"
preflight
if [[ $CHECK_ONLY == 1 ]]; then
    printf '\nPrerequisite check only (--check): nothing was changed.\n'
    exit 0
fi
choose_access
if [[ $ASSUME_YES == 0 ]]; then
    printf '\n'
    confirm "Install LiveMirror now?" || die "cancelled"
fi
install_packages
get_software
write_config
run_installer
open_firewall
panel_domain
summary
