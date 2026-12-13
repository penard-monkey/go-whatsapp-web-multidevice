#!/bin/bash
# Build gowa for the Mac mini (darwin/arm64) from this checkout and install it.
#
#   deploy/mac-mini/build.sh                 build + install; the running job is untouched
#   deploy/mac-mini/build.sh --restart       ...then restart the LaunchDaemon, verify, roll back on failure
#   deploy/mac-mini/build.sh --allow-dirty   build uncommitted work too (not reproducible; avoid)
#
# Installs to $GOWA_HOME/bin/gowa (default ~/gowa) and keeps the outgoing
# binary as gowa.previous. Run it ON the mini: the default build uses cgo
# (mattn/go-sqlite3), which needs the native toolchain, not a cross compiler.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
gowa_home=${GOWA_HOME:-$HOME/gowa}
label=com.davidpena.gowa

dirty_ok=""
restart=""
for arg in "$@"; do
  case "$arg" in
    --allow-dirty) dirty_ok=1 ;;
    --restart)     restart=1 ;;
    -h|--help)     sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "unknown flag: $arg" >&2; exit 2 ;;
  esac
done

[ "$(uname -s)/$(uname -m)" = "Darwin/arm64" ] || {
  echo "this builds a cgo darwin/arm64 binary and must run on an Apple-silicon Mac (got $(uname -s)/$(uname -m))" >&2
  exit 1
}
command -v go >/dev/null || { echo "go is not installed: brew install go" >&2; exit 1; }
xcrun --find clang >/dev/null 2>&1 || {
  echo "no C compiler (cgo needs one for sqlite): xcode-select --install" >&2
  exit 1
}

# A binary built from uncommitted edits cannot be rebuilt later: go version -m
# reports only vcs.modified=true. What counts is anything that can reach the
# binary: tracked changes, plus untracked files under src/.
build_dirty() {
  [ -n "$(git -C "$repo" status --porcelain --untracked-files=no)" ] && return 0
  [ -n "$(git -C "$repo" status --porcelain -- src)" ] && return 0
  return 1
}
if build_dirty && [ -z "$dirty_ok" ]; then
  echo "$repo has uncommitted changes that would go into the binary — commit them, or pass --allow-dirty" >&2
  git -C "$repo" status --short --untracked-files=no -- . >&2
  git -C "$repo" status --short -- src >&2
  exit 1
fi

# Every patch in PATCHES.md must still be in the tree before anything ships.
"$repo/scripts/check-patches.sh" || { echo "refusing to build with patches missing" >&2; exit 1; }

head=$(git -C "$repo" rev-parse --short HEAD)
base=$(awk -F'"' '/^\tAppVersion/{print $2; exit}' "$repo/src/config/settings.go")
stamp="${base:-unknown}+fork.$head"
[ -n "$(git -C "$repo" status --porcelain)" ] && stamp="$stamp.dirty"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mod=github.com/aldinokemal/go-whatsapp-web-multidevice
echo "building $stamp (darwin/arm64, cgo) from $repo"
(cd "$repo/src" && CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -trimpath \
  -ldflags "-s -w -X $mod/config.AppVersion=$stamp" -o "$tmp/gowa" .)

dst="$gowa_home/bin"
mkdir -p "$dst" "$gowa_home/logs"
# Keep the outgoing binary for rollback, unless it is byte-identical (then the
# existing gowa.previous is still the real rollback target).
if [ -f "$dst/gowa" ]; then
  if cmp -s "$dst/gowa" "$tmp/gowa"; then
    echo "identical to the installed binary; keeping the existing gowa.previous"
  else
    cp -p "$dst/gowa" "$dst/gowa.previous"
    [ -f "$dst/VERSION" ] && cp -p "$dst/VERSION" "$dst/VERSION.previous"
  fi
fi
install -m 0755 "$tmp/gowa" "$dst/gowa"
xattr -d com.apple.quarantine "$dst/gowa" 2>/dev/null || true
echo "$stamp" > "$dst/VERSION"
echo "installed $dst/gowa ($stamp)"

if [ -z "$restart" ]; then
  cat <<EOF

The running service still has the old binary. Restarting drops the WhatsApp
connection for a few seconds:
  deploy/mac-mini/build.sh --restart    (restart, verify, roll back on failure)
or by hand:
  sudo launchctl kickstart -k system/$label
EOF
  exit 0
fi

# "Up" means the paired session is back, not that something listens on the
# port: /health only says the device store opened, so ask /app/status for
# is_logged_in, with the first APP_BASIC_AUTH account from the env file.
env_file="$gowa_home/.env"
cred=$(awk -F= '$1=="APP_BASIC_AUTH"{sub(/^[^=]*=/,""); gsub(/^"|"$/,""); split($0,a,","); print a[1]; exit}' "$env_file" 2>/dev/null || true)
port=$(awk -F= '$1=="APP_PORT"{print $2; exit}' "$env_file" 2>/dev/null || true)
port=${port:-3000}
[ -n "$cred" ] || { echo "no APP_BASIC_AUTH in $env_file; cannot verify the restart" >&2; exit 1; }
healthy() {
  curl -fsS -m 5 -K - "http://127.0.0.1:$port/app/status" <<<"user = \"$cred\"" 2>/dev/null |
    grep -q '"is_logged_in":true'
}
wait_healthy() {
  for _ in $(seq 1 30); do
    healthy && return 0
    sleep 2
  done
  return 1
}

echo "restarting system/$label (sudo)"
sudo launchctl kickstart -k "system/$label"
if wait_healthy; then
  echo "logged in on 127.0.0.1:$port, running $stamp"
  exit 0
fi

echo "not healthy within 60s — rolling back" >&2
if [ -f "$dst/gowa.previous" ]; then
  install -m 0755 "$dst/gowa.previous" "$dst/gowa"
  [ -f "$dst/VERSION.previous" ] && cp -p "$dst/VERSION.previous" "$dst/VERSION"
  sudo launchctl kickstart -k "system/$label"
  if wait_healthy; then
    echo "rolled back to $(cat "$dst/VERSION" 2>/dev/null || echo gowa.previous); healthy again" >&2
  else
    echo "STILL UNHEALTHY after rollback — probably not the binary (logged out? network?)" >&2
  fi
else
  echo "no gowa.previous to roll back to" >&2
fi
tail -20 "$gowa_home/logs/gowa.err.log" >&2 2>/dev/null || true
exit 1
