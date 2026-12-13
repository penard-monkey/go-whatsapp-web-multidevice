# Patches this fork carries

Every change we make on top of upstream is listed here, with a **sentinel** —
a string that must exist in the tree for the patch to be present.
`scripts/check-patches.sh` greps for each one and fails if any is missing;
saywhat's `services/gowa/build.sh` runs it before it will build a binary.

This exists because nothing in git is automatic about a fork's patches. A
merge or rebase from upstream only conflicts when upstream touched the *same
lines*; a refactor around our code merges cleanly and silently stops running
it, and a reset to upstream drops it without a word. That has already happened
once here — see the "template-summary" note below.

**Adding a patch:** commit it with a `SAYWHAT-PATCH: <id>` comment at every
site it touches, add a row here with a sentinel that would disappear if the
patch did, and cover it with a Go test. **Removing one:** delete the row too,
or the guard fails for everybody.

| id | What | Sentinel | Files | Test |
| --- | --- | --- | --- | --- |
| `template-summary` | Render a business template message (header / body / footer / buttons) as text. Upstream has no template handling at all, so these arrive with empty content and read downstream as a message that says nothing. | `FormatTemplateSummary` | `src/pkg/utils/whatsapp.go` | `TestFormatTemplateSummary`, `TestExtractMessageTextFromProtoRendersTemplate` |
| `read-self-receipt` | `POST /message/{id}/read-self`: a read receipt only your own devices see, whatever the account's read-receipt privacy says. Upstream's `/read` sends `read`, which whatsmeow downgrades to `read-self` only while privacy is `none` (judged on a cached setting); with receipts on it is a blue tick to the sender. saywhat calls only this route. The receipt type is hard-coded, never taken from the request — `played` is not reachable through it. | `MarkAsReadSelf` | `src/usecase/message.go`, `src/domains/message/interfaces.go`, `src/ui/rest/message.go` | `TestMarkAsReadSelfSendsOnlyReadSelfInADirectChat`, `TestMarkAsReadSelfResolvesTheGroupSenderLikeMarkAsRead`, `TestMarkAsReadSelfRefusesAnUnknownGroupMessage`, `TestMarkAsReadSelfRouteDelegatesToMessageService` |
| `webhook-content-length` | Preserve Content-Length and rewind the full request body for retries. Existing framing fix, now registered in the patch guard. | `GetBody` | `src/infrastructure/whatsapp/webhook.go` | `TestSubmitWebhookSendsContentLength`, `TestSubmitWebhookRetryKeepsFullBody` |
| `webhook-client-pool` | Share bounded webhook connection pools by effective TLS policy and drain/close responses before retrying, preventing a stranded idle socket per delivery. Upstream (v9.8+) now builds a fresh transport per delivery and closes it; ours replaces `newWebhookHTTPClient` with a lookup into the shared pool, keyed by upstream's `effectiveWebhookInsecureSkipVerify` (nil device config → global flag; a device config's flag, even false, wins). | `webhookClients` | `src/infrastructure/whatsapp/webhook.go` | `TestSubmitWebhookReusesConnections`, `TestWebhookClientsKeepTLSPoliciesSeparate` |
| `user-check-jid` | `GET /user/check` adds `jid`: the phone JID WhatsApp registered the number under (Mexico 52→521, Argentina 54→549, Brazil's ninth digit), never an @lid, set only when `is_on_whatsapp` is true. Since v9.11 (#982) upstream resolves this itself in `utils.ResolveOnWhatsapp` — rejecting a blank/invalid phone as `INVALID_JID` before any lookup, failing on a lookup error, falling back to `GetUserInfo` when the phone lookup comes back empty — and then discards the JID. The patch is now only: keep that JID, and turn upstream's plain lookup error into a pkgError so REST renders an error envelope instead of a bare 500. saywhat's New chat depends on both. | `checkOnWhatsApp` | `src/usecase/user.go`, `src/domains/user/account.go` | `TestUserCheckReturnsTheCanonicalJIDForARegisteredNumber`, `TestUserCheckReturnsThePhoneJIDWhenWhatsAppAnswersWithALID`, `TestUserCheckNeverReturnsALIDAsTheJID`, `TestUserCheckOmitsTheJIDForAnUnregisteredNumber`, `TestUserCheckFailsWhenTheLookupFails`, `TestUserCheckRejectsABlankPhone`, `TestUserCheckRouteReturnsTheJID`, `TestUserCheckRouteRendersALookupFailureAsAnError` |
| `contacts-phone-jid` | `GET /user/my/contacts` (and the MCP `list_contacts` tool, which shares the service) adds `phone_jid` to each `@lid` entry the local LID store can map: the phone JID the chat list is keyed by, so opening a contact by its @lid does not start a second chat. In-memory store lookup, no network; an unmapped or failed lookup omits the field and never fails the list. `jid` and `name` are unchanged, no entries are merged. | `contactPhoneJID` | `src/usecase/user.go`, `src/domains/user/account.go` | `TestContactPhoneJIDResolvesAMappedLID`, `TestContactPhoneJIDOmitsAnUnmappedLID`, `TestContactPhoneJIDLeavesAPhoneEntryAlone` |
| `auth-throttle` | One process-wide limiter on every `APP_BASIC_AUTH` password check — the OAuth sign-in form (`POST /oauth/authorize`), Basic Auth on `/mcp`, and REST Basic Auth — keyed by client IP (`X-Forwarded-For` trusted only from a loopback peer, i.e. tailscaled on the same host). 5 free failures, then 1 s doubling to 60 s between tries; 20 failures in 15 min lock the address out for the rest of the window; 100 failures in 15 min across everyone cut the free tries to 1. A locked-out attempt gets `429` + `Retry-After` and its password is not checked; a success resets the address; LRU-bounded at 10 000 addresses; WARN log per refused attempt. Also: `/mcp` refuses Basic Auth (and stops advertising it) on requests carrying `Tailscale-Funnel-Request`, so OAuth is the only way in from the internet; tailnet clients via `tailscale serve` keep Basic. Upstream has no throttling; its docs leave it to a reverse proxy, and Funnel has none. | `authThrottle` | `src/pkg/auththrottle/auththrottle.go`, `src/cmd/rest.go`, `src/cmd/mcp_oauth.go`, `src/ui/mcp/oauth/server.go`, `src/ui/mcp/oauth/types.go` | `src/pkg/auththrottle/auththrottle_test.go` (backoff, lockout, reset, global pressure, LRU, concurrency, `ClientIP`), `TestAuthorizeThrottlesRepeatedWrongPasswords`, `TestSignInAndMCPBasicShareOneBudget`, `TestMCPRefusesBasicFromFunnel`, `TestMCPAcceptsBasicFromTheTailnet`, `TestRESTBasicAuthIsThrottled`, `TestRESTAndOAuthMCPShareTheProcessLimiter` |

## Syncing from upstream

`origin` is our fork; upstream is a separate remote you may have to add:

```sh
git remote add upstream https://github.com/aldinokemal/go-whatsapp-web-multidevice.git
scripts/sync-upstream.sh          # fetch, rebase this branch, re-run the guard
```

Rebase rather than merge, so our patches stay a readable series on top of
upstream. When a rebase conflicts inside a `SAYWHAT-PATCH` block, that is the
system working — resolve it by hand, then re-run `go test ./...` in `src/`.

If the guard fails after a sync, the patch is gone: recover it with
`git log --all -S<sentinel>` and re-apply, rather than shipping without it.

## History

- **2026-09-16** — `template-summary` was built into the running binary from an
  uncommitted working tree and never committed. `main` matched upstream, so the
  live server could not be rebuilt from source. Recovered on 2026-09-17 by
  diffing the binary's symbol table against a clean build of the same revision
  (`go tool nm`, which showed exactly `FormatTemplateSummary` and
  `formatHydratedTemplateButton` as the only additions) and rewriting it with
  tests. The guard in this file exists so that cannot repeat quietly.
- **2026-12-11** — synced v9.3.1 → upstream/main (past v9.12.0).
  `user-check-jid` was rebuilt on upstream's `ResolveOnWhatsapp` (#982), which
  now does the lookup, the canonical-JID choice and the failure handling; our
  own `LookupWhatsappJID` was removed and the sentinel moved to
  `checkOnWhatsApp`. `template-summary` is **superseded**: upstream renders
  template messages itself since v9.5.0 (#857, `extractBusinessMessageText`,
  which runs first and always returns text for a template), so our branch in
  `ExtractMessageTextFromProto` is no longer reached. Kept pending a decision to
  retire it; its tests still pass, the second one now through upstream's code.
