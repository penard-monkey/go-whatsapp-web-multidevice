#!/bin/bash
# Publish gowa through Tailscale: the OAuth-protected MCP surface on the
# internet (Funnel, :443), and the full REST API/UI on the tailnet only (:9443).
#
#   deploy/mac-mini/funnel.sh on       add the mounts below (idempotent)
#   deploy/mac-mini/funnel.sh status   show serve/funnel config; flag anything extra on :443
#   deploy/mac-mini/funnel.sh off      remove exactly these mounts, nothing else
#
# Run as root, or once:  sudo tailscale set --operator=$USER
#
# Internet (Funnel, https://<host>/, port 443) — ONLY what gowa's MCP OAuth needs
# for a root deployment (APP_BASE_PATH empty; see src/ui/mcp/oauth/server.go
# RegisterPublic and src/ui/mcp/route.go):
#   /mcp                                     POST/DELETE  MCP streamable HTTP (Bearer or Basic)
#   /oauth                                   /oauth/register, /oauth/authorize, /oauth/token
#   /.well-known/oauth-authorization-server  RFC 8414 metadata
#   /.well-known/oauth-protected-resource    RFC 9728 metadata (served at .../mcp)
# Anything else on :443 is a 404 from tailscaled and never reaches gowa.
#
# Tailnet only (serve, https://<host>:9443/) — everything, for saywhat and the
# UI. 9443 is deliberately not a Funnel-eligible port (those are 443, 8443 and
# 10000), so a stray `tailscale funnel` cannot publish the REST API there.
#
# Path handling in tailscaled 1.104 (ipn/ipnlocal/serve.go): a mount matches
# its path and anything below it on segment boundaries; the mount prefix is
# stripped and the remainder is appended to the target URL's path. Each target
# therefore repeats its mount path, so gowa sees the original path. The Host
# header is preserved; X-Forwarded-For carries the client address and Funnel
# requests carry "Tailscale-Funnel-Request: ?1".
set -euo pipefail

ts=${TAILSCALE:-tailscale}
backend=${GOWA_BACKEND:-http://127.0.0.1:3000}
rest_port=${GOWA_TAILNET_PORT:-9443}
public_paths=(
  /mcp
  /oauth
  /.well-known/oauth-authorization-server
  /.well-known/oauth-protected-resource
)

usage() { sed -n '2,8p' "$0"; exit 2; }

on() {
  for p in "${public_paths[@]}"; do
    echo "funnel :443 $p -> $backend$p"
    # Must be `funnel`, not `serve`: serve on :443 would switch Funnel off for
    # the whole port.
    "$ts" funnel --bg --yes --https=443 --set-path "$p" "$backend$p"
  done
  echo "serve  :$rest_port / -> $backend  (tailnet only)"
  "$ts" serve --bg --yes --https="$rest_port" "$backend"
  echo
  status
}

off() {
  for p in "${public_paths[@]}"; do
    "$ts" funnel --yes --https=443 --set-path "$p" off || true
  done
  "$ts" serve --yes --https="$rest_port" off || true
  echo
  status
}

status() {
  "$ts" serve status
  # Anything on :443 that is not ours is public too: Funnel is per port.
  "$ts" serve status --json | /usr/bin/python3 -I -c '
import json, sys
allowed = set(sys.argv[1:])
cfg = json.load(sys.stdin) or {}
funnel = {hp for hp, on in (cfg.get("AllowFunnel") or {}).items() if on}
bad = False
for hp, web in (cfg.get("Web") or {}).items():
    if hp not in funnel:
        continue
    mounts = set(web.get("Handlers") or {})
    shown = sorted(mounts - allowed) if hp.endswith(":443") else sorted(mounts)
    if shown:
        bad = True
        print("WARNING: public (Funnel) %s exposes %s" % (hp, shown))
if not bad:
    print("Funnel exposes only:", ", ".join(sorted(allowed)) if funnel else "(nothing; Funnel is off)")
sys.exit(1 if bad else 0)
' "${public_paths[@]}"
}

case "${1:-}" in
  on) on ;;
  off) off ;;
  status) status ;;
  *) usage ;;
esac
