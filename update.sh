#!/usr/bin/env bash
# LiveMirror updater. Installed as /usr/local/sbin/livemirror-update.
#
#   sudo livemirror-update                 update to the latest release
#   sudo livemirror-update --check         only tell whether an update exists
#
# Steps: download + verify the new version, database backup, install,
# health check. If the new version does not come up, the previous binary,
# system files and database are put back automatically.
#
# Options:
#   --check              show the installed and the available version, change nothing
#   --version TAG        install this release (also to go back to an older one)
#   --package FILE       install from a downloaded package (offline servers)
#   --source [--branch B]  build the latest commit of a branch (needs Go)
#   --yes                do not ask for confirmation
#   --force              reinstall even if the version is the same
set -euo pipefail
# The whole script is one block, read completely before it runs: the update
# replaces this very file (/usr/local/sbin/livemirror-update).
{
BASE=/opt/livemirror
INSTALL_ENV=/etc/livemirror/install.env
KEEP_RELEASES=3

if [[ -t 1 ]]; then
    C_G=$'\033[1;32m' C_Y=$'\033[1;33m' C_R=$'\033[1;31m' C_B=$'\033[1m' C_0=$'\033[0m'
else
    C_G="" C_Y="" C_R="" C_B="" C_0=""
fi
step() { printf '\n%s==> %s%s\n' "$C_B" "$*" "$C_0"; }
ok()   { printf '  %s✓%s %s\n' "$C_G" "$C_0" "$*"; }
warn() { printf '  %s!%s %s\n' "$C_Y" "$C_0" "$*"; }
die()  { printf '\n%sERROR:%s %s\n' "$C_R" "$C_0" "$*" >&2; exit 1; }

env_get() { [[ -f $INSTALL_ENV ]] && sed -n "s/^$1=//p" "$INSTALL_ENV" | awk 'NR==1' || true; }
REPO="${LIVEMIRROR_REPO:-$(env_get REPO)}"
REPO="${REPO:-hamedm311/Live-Mirrors}"
CHANNEL="$(env_get CHANNEL)"
BRANCH="$(env_get BRANCH)"
BRANCH="${BRANCH:-main}"

CHECK=0 WANT_VERSION="" PACKAGE="" SOURCE=0 ASSUME_YES=0 FORCE=0
[[ $CHANNEL == source ]] && SOURCE=1
while [[ $# -gt 0 ]]; do
    case $1 in
        --check) CHECK=1 ;;
        --version) WANT_VERSION=${2:?}; SOURCE=0; shift ;;
        --package) PACKAGE=${2:?}; shift ;;
        --source) SOURCE=1 ;;
        --branch) BRANCH=${2:?}; SOURCE=1; shift ;;
        --yes|-y) ASSUME_YES=1 ;;
        --force) FORCE=1 ;;
        -h|--help) sed -n '2,19p' "${BASH_SOURCE[0]}" 2>/dev/null || true; exit 0 ;;
        *) die "unknown option $1 (see --help)" ;;
    esac
    shift
done

[[ $EUID -eq 0 ]] || die "run as root: sudo livemirror-update"
[[ -x /usr/local/bin/livemirror ]] || die "LiveMirror is not installed: use install.sh"
case $(uname -m) in x86_64) ARCH=amd64 ;; aarch64) ARCH=arm64 ;; *) die "unsupported architecture $(uname -m)" ;; esac

exec 9>/run/livemirror-update.lock
flock -n 9 || die "another update is running"

CURRENT=$(/usr/local/bin/livemirror version 2>/dev/null || echo unknown)
WORK=$(mktemp -d /tmp/livemirror-update.XXXXXX)
trap 'rm -rf "$WORK"' EXIT

gh_api() { curl -fsSL --max-time 30 -H 'Accept: application/vnd.github+json' "https://api.github.com/repos/$REPO/$1"; }

# ------------------------------------------------------------------ target

TARGET="" SOURCE_SHA=""
if [[ -n $PACKAGE ]]; then
    [[ -f $PACKAGE ]] || die "package $PACKAGE not found"
    TARGET=$(tar -tzf "$PACKAGE" | awk -F/ 'NR==1 {print $1}' | sed -n 's/^livemirror_\(.*\)_linux_\(amd64\|arm64\)$/\1/p')
    [[ -n $TARGET ]] || die "$PACKAGE is not a LiveMirror package"
elif [[ $SOURCE == 1 ]]; then
    SOURCE_SHA=$(gh_api "commits/$BRANCH" | sed -n 's/^  "sha": *"\([0-9a-f]\{40\}\)".*/\1/p' | awk 'NR==1') || true
    [[ -n $SOURCE_SHA ]] || die "could not read the latest commit of $BRANCH on github.com/$REPO"
    TARGET="src-${SOURCE_SHA:0:7}"
else
    TARGET=$WANT_VERSION
    if [[ -z $TARGET ]]; then
        TARGET=$(gh_api releases/latest 2>/dev/null | sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | awk 'NR==1') || true
        [[ -n $TARGET ]] || die "no release published on github.com/$REPO (or GitHub unreachable); use --source or --package"
    fi
fi

printf '%sLiveMirror update%s\n  installed: %s\n  available: %s\n' "$C_B" "$C_0" "$CURRENT" "$TARGET"
if [[ $TARGET == "$CURRENT" && $FORCE == 0 ]]; then
    ok "already up to date"
    exit 0
fi
if [[ $CHECK == 1 ]]; then
    printf '  an update is available: sudo livemirror-update\n'
    exit 10
fi
if [[ $ASSUME_YES == 0 ]]; then
    [[ -r /dev/tty ]] || die "no terminal to confirm: use --yes"
    read -r -p "  Update $CURRENT -> $TARGET now? The service restarts (a few seconds). (Y/n): " a </dev/tty || true
    [[ -z $a || $a =~ ^[Yy] ]] || die "cancelled"
fi

# ------------------------------------------------------------------ download

step "Getting $TARGET"
NEW_DIR="$WORK/new"
if [[ -n $PACKAGE ]]; then
    if [[ -f "$(dirname "$PACKAGE")/SHA256SUMS" ]]; then
        (cd "$(dirname "$PACKAGE")" && grep " $(basename "$PACKAGE")\$" SHA256SUMS | sha256sum -c --status) || die "checksum mismatch for $PACKAGE"
        ok "checksum verified"
    else
        warn "no SHA256SUMS next to $PACKAGE: integrity not verified"
    fi
    [[ $PACKAGE == *_linux_$ARCH.tar.gz ]] || die "$PACKAGE is not for $ARCH"
    tar -C "$WORK" -xzf "$PACKAGE"
    mv "$WORK/livemirror_${TARGET}_linux_$ARCH" "$NEW_DIR"
    NEW_CHANNEL=package
elif [[ $SOURCE == 1 ]]; then
    curl -fsSL --retry 3 "https://codeload.github.com/$REPO/tar.gz/$SOURCE_SHA" | tar -C "$WORK" -xz || die "source download failed"
    src=$(find "$WORK" -mindepth 1 -maxdepth 1 -type d -name '*-*' | awk 'NR==1')
    need=$(sed -n 's/^go \([0-9.]*\)$/\1/p' "$src/go.mod")
    GO=""
    for g in "$(command -v go 2>/dev/null)" /usr/local/go/bin/go "$BASE/go/bin/go"; do
        [[ -x $g ]] || continue
        have=$("$g" env GOVERSION 2>/dev/null | sed 's/^go//')
        if [[ -n $have && $(printf '%s\n%s\n' "$need" "$have" | sort -V | awk 'NR==1') == "$need" ]]; then GO=$g; break; fi
    done
    if [[ -z $GO ]]; then
        echo "  downloading Go $need"
        mkdir -p "$WORK/go"
        curl -fSL --retry 3 --progress-bar "${GO_DOWNLOAD_BASE:-https://go.dev/dl}/go${need}.linux-${ARCH}.tar.gz" | tar -C "$WORK/go" -xz ||
            die "could not download Go $need (set GO_DOWNLOAD_BASE to a mirror, or use --package)"
        rm -rf "$BASE/go" && mv "$WORK/go/go" "$BASE/go"
        GO=$BASE/go/bin/go
    fi
    (cd "$src" && CGO_ENABLED=0 GOFLAGS=-mod=mod "$GO" build -trimpath -ldflags "-s -w -X main.version=$TARGET" -o bin/livemirror ./cmd/livemirror) ||
        die "build failed (set GOPROXY if proxy.golang.org is blocked)"
    printf '%s\n' "$TARGET" >"$src/VERSION"
    mv "$src" "$NEW_DIR"
    NEW_CHANNEL=source
else
    name="livemirror_${TARGET}_linux_${ARCH}.tar.gz"
    curl -fSL --retry 3 --progress-bar -o "$WORK/$name" "https://github.com/$REPO/releases/download/$TARGET/$name" ||
        die "download failed: https://github.com/$REPO/releases/download/$TARGET/$name"
    curl -fsSL --retry 3 -o "$WORK/SHA256SUMS" "https://github.com/$REPO/releases/download/$TARGET/SHA256SUMS" ||
        die "could not download the checksums of $TARGET"
    (cd "$WORK" && grep " $name\$" SHA256SUMS | sha256sum -c --status) || die "checksum mismatch for $name"
    ok "checksum verified"
    tar -C "$WORK" -xzf "$WORK/$name"
    mv "$WORK/livemirror_${TARGET}_linux_$ARCH" "$NEW_DIR"
    NEW_CHANNEL=release
fi
[[ -x $NEW_DIR/bin/livemirror && -f $NEW_DIR/deploy/install.sh ]] || die "the new version is incomplete"
[[ $("$NEW_DIR/bin/livemirror" version) == "$TARGET" ]] || die "the downloaded binary does not report version $TARGET"
"$NEW_DIR/bin/livemirror" config check >/dev/null || die "the current /etc/livemirror/config.json is not valid for $TARGET: $("$NEW_DIR/bin/livemirror" config check 2>&1)"
ok "$TARGET ready"

# ------------------------------------------------------------------ backup

step "Backup"
nginx -t >/dev/null 2>&1 || die "nginx -t fails before the update: fix nginx first (nothing was changed)"
BACKUP=$(/usr/local/bin/livemirror -json backup 2>/dev/null | sed -n 's/.*"path": *"\([^"]*\)".*/\1/p' || true)
[[ -n $BACKUP && -f $BACKUP ]] || die "database backup failed (is the service running? sudo livemirror doctor); nothing was changed"
ok "database: $BACKUP"
install -d -m 0700 "$BASE/rollback"
PREV_BIN="$BASE/rollback/livemirror-$CURRENT"
cp -p /usr/local/bin/livemirror "$PREV_BIN"
PREV_DIR=$(readlink -f "$BASE/current" 2>/dev/null || true)
[[ -n $PREV_DIR && -f $PREV_DIR/deploy/install.sh ]] || PREV_DIR=""
ok "previous version kept: $PREV_BIN${PREV_DIR:+ (+ $PREV_DIR)}"

# ------------------------------------------------------------------ install

healthy() {
    local i
    for i in $(seq 1 20); do
        if systemctl is-active --quiet livemirror && /usr/local/bin/livemirror stats >/dev/null 2>&1; then
            [[ $(/usr/local/bin/livemirror version) == "$1" ]] && return 0
        fi
        sleep 1
    done
    return 1
}

rollback() {
    printf '\n%sThe update failed: going back to %s%s\n' "$C_R" "$CURRENT" "$C_0"
    [[ -n ${REL_DIR:-} && $REL_DIR != "$PREV_DIR" ]] && rm -rf "$REL_DIR"
    if [[ -n $PREV_DIR ]]; then
        LIVEMIRROR_BOOTSTRAP=1 "$PREV_DIR/deploy/install.sh" "$PREV_BIN" || true
    else
        install -m 0755 "$PREV_BIN" /usr/local/bin/livemirror
        systemctl restart livemirror || true
    fi
    # The new version may have migrated the database: restore the copy.
    /usr/local/bin/livemirror restore -yes "$BACKUP" >/dev/null 2>&1 || warn "database restore failed: sudo livemirror restore $BACKUP"
    nginx -t >/dev/null 2>&1 && systemctl reload nginx || warn "check nginx: nginx -t"
    if healthy "$CURRENT"; then
        ok "back on $CURRENT; nothing was lost except changes made during the update"
    else
        warn "the previous version did not come up either: journalctl -u livemirror -n 50"
    fi
    die "update to $TARGET failed (journalctl -u livemirror -n 50)"
}

step "Installing $TARGET"
install -d -m 0755 "$BASE/releases"
REL_DIR="$BASE/releases/$TARGET"
rm -rf "$REL_DIR"
mv "$NEW_DIR" "$REL_DIR"
chown -R root:root "$REL_DIR"
if ! LIVEMIRROR_BOOTSTRAP=1 "$REL_DIR/deploy/install.sh" "$REL_DIR/bin/livemirror"; then
    rollback
fi
if ! healthy "$TARGET"; then
    journalctl -u livemirror -n 20 --no-pager || true
    rollback
fi
ok "livemirror $TARGET is running"

ln -sfn "$REL_DIR" "$BASE/current"
if [[ -f $INSTALL_ENV ]]; then
    sed -i -e "s/^VERSION=.*/VERSION=$TARGET/" -e "s/^CHANNEL=.*/CHANNEL=$NEW_CHANNEL/" -e "s/^SOURCE_SHA=.*/SOURCE_SHA=$SOURCE_SHA/" "$INSTALL_ENV"
    grep -q '^UPDATED_AT=' "$INSTALL_ENV" && sed -i "s/^UPDATED_AT=.*/UPDATED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)/" "$INSTALL_ENV" ||
        echo "UPDATED_AT=$(date -u +%Y-%m-%dT%H:%M:%SZ)" >>"$INSTALL_ENV"
else
    printf 'REPO=%s\nCHANNEL=%s\nBRANCH=%s\nVERSION=%s\nSOURCE_SHA=%s\nUPDATED_AT=%s\n' "$REPO" "$NEW_CHANNEL" "$BRANCH" \
        "$TARGET" "$SOURCE_SHA" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$INSTALL_ENV"
fi

# Keep the last releases (never the running one) and rollback binaries.
{ ls -1dt "$BASE/releases"/*/ 2>/dev/null || true; } | awk -v keep=$KEEP_RELEASES 'NR > keep' | while read -r d; do
    [[ $(readlink -f "$d") == "$(readlink -f "$BASE/current")" ]] || rm -rf "$d"
done
{ ls -1t "$BASE/rollback"/livemirror-* 2>/dev/null || true; } | awk -v keep=$KEEP_RELEASES 'NR > keep' | xargs -r rm -f

step "Check (livemirror doctor)"
d=$(/usr/local/bin/livemirror doctor 2>&1 || true)
printf '%s\n' "$d" | grep -E '^[✗!]' | sed 's/^/  /' || true
printf '  %s\n' "$(printf '%s\n' "$d" | tail -1)"
printf '\n%sUpdated: %s -> %s%s\n' "$C_G" "$CURRENT" "$TARGET" "$C_0"
printf '  Database backup from before the update: %s\n' "$BACKUP"
[[ $CURRENT =~ ^v[0-9] ]] && printf '  To go back: sudo livemirror-update --version %s\n' "$CURRENT"
exit 0
}
