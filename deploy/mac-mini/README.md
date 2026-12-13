# gowa on the Mac mini

Runs this fork 24/7 on the Mac mini (`davidpenas-mac-mini`, macOS 27, arm64) as a
**new linked WhatsApp device**, and gives Claude its MCP server over the
internet through **Tailscale Funnel**, protected by gowa's built-in OAuth 2.1.

**This server is only for Claude's MCP connector.** saywhat does not use it:
saywhat keeps running its own gowa on the laptop (`net.casadelvalle.saywhat.gowa`),
which stays exactly as it is. The two are separate linked devices of the same
number. Nothing here sends webhooks, and nothing on the laptop points at the mini.

```
                       internet                          tailnet only
 Claude ──https──▶ Funnel :443  ─┐               you (dashboard, curl) ──▶ serve :9443 ─┐
   /mcp  /oauth/*  /.well-known/oauth-* only      │                         whole REST/UI │
                                                  ▼                                      ▼
                               tailscaled (root) ──────────────▶ gowa 127.0.0.1:3000 ◀───┘
                                                                 LaunchDaemon, user davidpena
                                                                 ~/gowa/{.env,bin,storages,statics,logs}
```

| File | What |
| --- | --- |
| `build.sh` | Build darwin/arm64 from `src/`, after `scripts/check-patches.sh`; install to `~/gowa/bin/gowa`, keep `gowa.previous`; `--restart` restarts, checks the session and rolls back |
| `gowa.env.example` | Every setting; becomes `~/gowa/.env` (gowa reads `.env` from its working directory) |
| `com.davidpena.gowa.plist` | System LaunchDaemon running as `davidpena` |
| `funnel.sh` | `on` / `status` / `off` for the Funnel and tailnet mounts |

The fork's `auth-throttle` patch (see `PATCHES.md`, and "Security" below) is
what makes the internet-facing login acceptable: it is in the binary
`build.sh` produces, not in this folder.

## Design decisions

**Bind 127.0.0.1 only.** gowa listens on exactly one address (`APP_HOST:APP_PORT`).
Everything that reaches it from outside goes through tailscaled, which proxies
to loopback:

- **Funnel, port 443 (internet):** only `/mcp`, `/oauth` (register, authorize,
  token) and the two OAuth discovery documents. Everything else — the REST API,
  the UI, `/statics` media, `/health` — is a 404 from tailscaled and never
  reaches gowa.
- **`tailscale serve`, port 9443 (tailnet only):** the whole REST API and UI,
  for you: the dashboard, the pairing QR, `curl` from the laptop. Tailscale terminates TLS
  with the node's real certificate, so it is `https://davidpenas-mac-mini.tail64e62d.ts.net:9443`.
  9443 is deliberately **not** one of Funnel's ports (443, 8443, 10000), so a
  mistyped `tailscale funnel` cannot publish the REST API.

The alternatives were worse: binding the Tailscale IP (100.x) fails at
boot whenever gowa starts before tailscaled has its address, and there is no
second listener to keep 127.0.0.1 working; binding `0.0.0.0` puts the whole
REST API, Basic Auth only, on the LAN.

**System LaunchDaemon, not a LaunchAgent.** The mini restarts by itself after a
power cut and nobody logs in. A LaunchAgent only runs inside a logged-in
session; a LaunchDaemon starts at boot. `UserName=davidpena` drops it to your
user, so it owns `~/gowa` as if you had started it. KeepAlive restarts it on
exit, ThrottleInterval keeps a crash loop to one try per 10 s.

**Config in `~/gowa/.env`, not the plist.** gowa reads `.env` from its working
directory. The plist carries no secret and can be committed; the env file is
`chmod 600` and never leaves the mini.

**Tailscale details that matter** (verified in tailscale v1.104.7 source,
`ipn/ipnlocal/serve.go` and `cmd/tailscale/cli/serve_v2.go`):

- A `--set-path` mount matches its path and anything below it on segment
  boundaries (`/mcp` matches `/mcp`, `/mcp/x`, never `/mcpx`).
- The mount prefix is stripped and the rest is appended to the target URL's
  path. That is why every target in `funnel.sh` repeats its mount path
  (`--set-path /oauth http://127.0.0.1:3000/oauth`): gowa then sees the
  original path.
- The `Host` header is preserved, so gowa sees `davidpenas-mac-mini.tail64e62d.ts.net`.
  tailscaled adds `X-Forwarded-For` (client address), `X-Forwarded-Proto: https`,
  and on Funnel requests `Tailscale-Funnel-Request: ?1`. It strips those headers
  if the client sends them.
- Funnel is switched on **per port**. Every mount on 443 is public, and running
  `tailscale serve` (not `funnel`) on 443 switches Funnel off for the whole
  port. `funnel.sh status` warns if anything other than our four mounts is
  public.

## 1. Prepare the mini (once)

Over SSH, as `davidpena`. `sudo` asks for your password.

```sh
# Come back after a power cut, and never sleep.
sudo pmset -a autorestart 1
sudo pmset -a sleep 0 disksleep 0
pmset -g | grep -E 'autorestart|^ *sleep'

# FileVault: if it is ON, the mini stops at the unlock screen after a power cut
# and nothing — tailscaled, gowa — starts until someone types the password.
fdesetup status
```

If FileVault is on you have to choose: turn it off (`sudo fdesetup disable`)
so the mini comes back by itself, or keep it on and accept that an unplanned
reboot needs you at the screen (or Screen Sharing, which also waits for
unlock). For planned reboots, `sudo fdesetup authrestart` gets through once.

Tailscale must run as the system daemon so it is up without a login:

```sh
sudo brew services list | grep tailscale     # should be "started", user root
# if not: sudo brew services start tailscale
tailscale status | head -3
sudo tailscale set --operator=davidpena      # lets funnel.sh run without sudo
```

Toolchain — Go is not installed yet; the build also needs the C compiler,
because sqlite goes through cgo:

```sh
brew install go
xcode-select -p || xcode-select --install    # Command Line Tools
go version                                   # 1.26 or later (src/go.mod)
```

### ffmpeg (audio, video, stickers)

gowa shells out to `ffmpeg`/`ffprobe` for voice-note waveforms, video
thumbnails and transcoding, and **stickers**. Homebrew's own `ffmpeg` 9 is built
without the `libwebp` encoder, so sticker sending fails with
`Unknown encoder 'libwebp'` (this is also why `TestStickerGIFConversion` and
`TestBuildStickerWebPFFmpegArgsConvertWithInstalledFFmpeg` fail on the laptop).
Use the homebrew-ffmpeg tap, which builds with options:

```sh
brew uninstall --ignore-dependencies ffmpeg 2>/dev/null || true
brew tap homebrew-ffmpeg/ffmpeg
brew install homebrew-ffmpeg/ffmpeg/ffmpeg --with-webp
ffmpeg -hide_banner -encoders | grep libwebp    # must list libwebp
```

If the tap fails to build, everything except stickers works with plain
`brew install ffmpeg`; treat stickers as a known gap until it is sorted out.
The plist puts `/opt/homebrew/bin` on `PATH` so the daemon finds it.

## 2. Get the code and build

The repo is public; no credentials needed. Until this lands on `main`, build
from the `deploy/mac-mini` branch, which has this kit and the `auth-throttle`
patch on top of the upstream sync:

```sh
mkdir -p ~/src
git clone --branch deploy/mac-mini https://github.com/penard-monkey/go-whatsapp-web-multidevice.git ~/src/gowa
cd ~/src/gowa
git log --oneline -1          # the commit you are about to run
deploy/mac-mini/build.sh
```

Once it is merged, switch to `main` (`git switch main && git pull --ff-only`).

`build.sh` refuses a dirty tree (pass `--allow-dirty` only for experiments —
such a binary cannot be rebuilt), runs `scripts/check-patches.sh`, builds with
`-trimpath`, stamps `AppVersion` as `v9.12.0+fork.<commit>`, and installs
`~/gowa/bin/gowa` with `~/gowa/bin/VERSION`.

## 3. Create the env file

```sh
cp deploy/mac-mini/gowa.env.example ~/gowa/.env
chmod 600 ~/gowa/.env
pw=$(openssl rand -base64 33 | tr -d '/+=' | cut -c1-40)
sed -i '' "s|^APP_BASIC_AUTH=.*|APP_BASIC_AUTH=david:$pw|" ~/gowa/.env
echo "$pw"      # put it in your password manager now; you type it on the OAuth page
unset pw
```

Then read `~/gowa/.env` top to bottom. Things to check:

- `APP_TIMEZONE=America/Bogota` only changes the UTC offset shown on
  timestamps in REST and MCP responses (what Claude sees). Storage and webhooks
  stay in UTC, so changing it later rewrites nothing.
- `MCP_OAUTH_ISSUER_URL` / `MCP_OAUTH_RESOURCE_URL` must use the node's real
  MagicDNS name, which is what Funnel serves and what Claude will see. Check it:
  `tailscale status --json | python3 -c 'import sys,json;print(json.load(sys.stdin)["Self"]["DNSName"].rstrip("."))'`
  (it is `davidpenas-mac-mini.tail64e62d.ts.net`; `tailscale funnel` also
  prints it). A wrong host here makes every OAuth discovery URL point nowhere.
- `APP_OS="gowa mac-mini"` — the name the phone shows under Linked devices.

## 4. Install the service

```sh
cd ~/src/gowa/deploy/mac-mini
plutil -lint com.davidpena.gowa.plist
sudo install -m 644 -o root -g wheel com.davidpena.gowa.plist /Library/LaunchDaemons/
sudo launchctl bootstrap system /Library/LaunchDaemons/com.davidpena.gowa.plist
sudo launchctl print system/com.davidpena.gowa | grep -E 'state|pid|last exit'
lsof -nP -iTCP:3000 -sTCP:LISTEN          # 127.0.0.1:3000, nothing else
tail -n 50 ~/gowa/logs/gowa.log ~/gowa/logs/gowa.err.log
```

Paths in the plist are absolute (`/Users/davidpena/gowa`); edit them if the
user or folder differs.

## 5. Pair the mini as a new linked device (over SSH)

Load the credential into the shell without echoing it:

```sh
AUTH=$(awk -F= '$1=="APP_BASIC_AUTH"{sub(/^[^=]*=/,""); print; exit}' ~/gowa/.env)
api() { curl -sS -u "$AUTH" "$@"; }
```

A fresh install has no device slot; create one, then ask for a pairing code
for your number (country code, digits only, no `+`):

```sh
api http://127.0.0.1:3000/devices                    # [] on a fresh install
api -X POST -H 'Content-Type: application/json' -d '{"device_id":"mini"}' http://127.0.0.1:3000/devices
api "http://127.0.0.1:3000/app/login-with-code?phone=57XXXXXXXXXX"
# -> {"results":{"device_id":"mini","pair_code":"ABCD-EFGH"}, ...}
```

On the phone: **WhatsApp → Settings → Linked devices → Link a device → Link
with phone number instead**, and type the code. It expires after a few
minutes; ask for another if it does. Then:

```sh
api http://127.0.0.1:3000/app/status                 # "is_logged_in":true
```

**QR fallback.** Once step 6 is done, open `https://davidpenas-mac-mini.tail64e62d.ts.net:9443/`
from the laptop (tailnet only), sign in with the Basic Auth account, and scan
the QR in the dashboard. Without Tailscale serve, use Screen Sharing to the
mini and open `http://127.0.0.1:3000/` there.

With one device, `X-Device-Id` can be left out everywhere; gowa resolves the
default device.

## 6. Publish through Tailscale

```sh
deploy/mac-mini/funnel.sh on
deploy/mac-mini/funnel.sh status       # must end "Funnel exposes only: ..."
```

The first `tailscale funnel` may stop and print a URL: Funnel needs the
`funnel` node attribute in the tailnet policy (admin console → Access controls),
plus HTTPS certificates enabled for the tailnet. Approve it there, or add to
the policy file:

```json
"nodeAttrs": [
  { "target": ["autogroup:member"], "attr": ["funnel"] }
]
```

(narrow `target` to your own login or a tag on the mini if you prefer), then
run `funnel.sh on` again. Turning it off removes exactly our
mounts and nothing else: `deploy/mac-mini/funnel.sh off`.

## 7. Verify from outside

From a machine **not** on the tailnet (phone on cellular with Tailscale off,
or any cloud shell):

```sh
H=https://davidpenas-mac-mini.tail64e62d.ts.net

# MCP asks for a Bearer token and points at its metadata. Basic is NOT
# offered from the internet (auth-throttle patch).
curl -si -X POST $H/mcp | grep -iE '^HTTP|www-authenticate'
#   HTTP/2 401
#   www-authenticate: Bearer resource_metadata="https://davidpenas-mac-mini.tail64e62d.ts.net/.well-known/oauth-protected-resource/mcp", scope="mcp"

# Basic Auth on /mcp is refused from the internet even with the RIGHT
# password (use a wrong one here; the refusal happens before any check):
curl -s -o /dev/null -w '%{http_code}\n' -u david:not-the-password -X POST $H/mcp   # 401

curl -s $H/.well-known/oauth-protected-resource/mcp     # resource = .../mcp
curl -s $H/.well-known/oauth-authorization-server        # issuer, /oauth/* endpoints, S256

# Nothing else is reachable: all 404, from tailscaled
for p in / /app/status /app/devices /devices /statics/ /health /send/message; do
  printf '%-16s %s\n' "$p" "$(curl -s -o /dev/null -w '%{http_code}' $H$p)"
done

# The REST port is not public: this must fail to connect / time out
curl -m 5 -s -o /dev/null -w '%{http_code}\n' $H:9443/ || echo "not reachable (good)"
```

From the laptop (on the tailnet), the REST API and Basic Auth on `/mcp` work:

```sh
curl -su "david:<password>" https://davidpenas-mac-mini.tail64e62d.ts.net:9443/app/status
```

Typing the password wrong more than 5 times in a row from one address gets
`429 Too Many Requests` with `Retry-After`; wait it out (1 s, then 2 s, 4 s …
up to 60 s; after 20 failures, the rest of a 15-minute window).

## 8. Add the Claude connector

Claude → Settings → Connectors → **Add custom connector**, URL:

```
https://davidpenas-mac-mini.tail64e62d.ts.net/mcp
```

Leave client ID/secret empty: Claude registers itself (RFC 7591). The browser
opens gowa's sign-in page, which shows the registering client's name and its
redirect host — check it says Claude and `claude.ai` before typing the
password. Access tokens last 1 hour and refresh automatically; refresh tokens
rotate. The connector gets every tool, including send.

Tokens and registered clients live in `~/gowa/storages/oauth.db`. Changing the
password does **not** revoke tokens already issued; removing the username from
`APP_BASIC_AUTH` does (at the next start). To cut Claude off: rename the user
(e.g. `david` → `david2`) and restart, or `funnel.sh off`.

## 9. Update, roll back, logs

```sh
cd ~/src/gowa && git pull --ff-only     # never a force-pushed branch: --ff-only refuses it
deploy/mac-mini/build.sh --restart
```

`--restart` kickstarts the daemon (sudo) and waits up to 60 s for
`/app/status` to say `"is_logged_in":true`. If it does not, it reinstalls
`gowa.previous`, restarts again, and tells you which state you are in. Each
restart drops the WhatsApp connection for a few seconds; do not bounce it to
"just try something".

By hand:

```sh
sudo launchctl kickstart -k system/com.davidpena.gowa                 # restart
cp ~/gowa/bin/gowa.previous ~/gowa/bin/gowa && sudo launchctl kickstart -k system/com.davidpena.gowa   # roll back
sudo launchctl bootout system/com.davidpena.gowa                      # stop for good (until bootstrap)
tail -f ~/gowa/logs/gowa.log ~/gowa/logs/gowa.err.log
```

Logs are not rotated by launchd. If they grow, add a newsyslog rule
(`/etc/newsyslog.d/gowa.conf`):

```
/Users/davidpena/gowa/logs/gowa.log      davidpena:staff 600 5 10240 * NJ
/Users/davidpena/gowa/logs/gowa.err.log  davidpena:staff 600 5 10240 * NJ
```

Back up `~/gowa/storages/` (the session, chat store and OAuth DB) while the
service is stopped, or with `sqlite3 <db> ".backup <file>"`.

## Security: the internet-facing login

Funnel has no rate limiting, and upstream gowa has none either, so the fork
carries the **`auth-throttle`** patch (`src/pkg/auththrottle`, row in
`PATCHES.md`). What reaches the internet, and what guards it:

- **`POST /oauth/authorize`** — the sign-in form Claude sends you to. It takes
  the `APP_BASIC_AUTH` password. Registration is open (any client can
  self-register; gowa caps that at 40/hour), so treat it as public.
- **`POST /mcp`** — Bearer tokens only from the internet. The patch refuses
  Basic Auth on requests tailscaled marks `Tailscale-Funnel-Request` (and stops
  advertising it), so OAuth is the only way in. Basic on `/mcp` still works
  from the tailnet (`:9443`), where tailscaled never sets that header.

One limiter covers every password check in the process — the sign-in form,
Basic on `/mcp`, and REST Basic on `:9443` — so a guesser gets one budget, not
one per endpoint:

| | |
| --- | --- |
| Keyed by | Client IP. Behind tailscaled every request comes from 127.0.0.1, so the address is `X-Forwarded-For` — trusted **only** when the TCP peer is loopback (tailscaled overwrites it; nothing else can reach a loopback bind). |
| Free failures | 5 per address |
| Then | 1 s, 2 s, 4 s … 60 s between tries |
| Lockout | 20 failures in 15 minutes: refused for the rest of that window |
| Global | 100 failures in 15 minutes across all addresses: free failures drop to 1 for everyone. A first try still goes through, so someone else's attack cannot lock you out. |
| Refusal | `429` + `Retry-After` (the sign-in form re-renders with "Too many failed sign-in attempts. Try again in N seconds."). The password is **not checked** while locked out, and refused attempts do not extend the lockout. |
| Success | Clears the address's failures |
| Memory | At most 10 000 addresses, least recently seen forgotten first |
| Logs | One WARN per refused attempt in `~/gowa/logs/gowa.err.log`: `auth-throttle: too many failed password attempts …` with `surface`, `ip`, `username`, `retry_after` |

It is a lockout rather than a slowed response on purpose: a sleep pins a
goroutine per attempt and is bypassed by opening more connections. State is in
memory, so a restart forgets it.

The password is still the real control: keep it at 40 random characters. To
watch for attacks:

```sh
grep 'auth-throttle' ~/gowa/logs/gowa.err.log | tail
```
