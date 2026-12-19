# Security Threat Model

This document records the trust boundaries, bearer credentials, abuse controls,
data ownership, and operational assumptions for pollvotr. It describes the
system as implemented; update it when boundaries, credentials, or controls
change.

Pollvotr is a single sign-on client of the goweb provider through Ory Hydra.
It stores no passwords and offers no password, recovery, or email confirmation
flows; those threats belong to the provider's threat model (goweb's
`docs/threat-model.md`).

## Scope and assets

In scope: the HTTP application (`internal/adapter/http`), application services
(`internal/service`), persistence adapters (`internal/store`), the OpenID
Connect relying party (`internal/adapter/oidc`), the PostgreSQL database, the
configured mail delivery, and the administrator surface.

Assets to protect:

- Session credentials and the authority they carry.
- Bearer credentials: guest transfer codes and group invite codes.
- Sign-in flow state, issuer subjects, and the ID token hints stored with sessions.
- Administrator audit history.
- Deployment secrets: database URL, session secret, single sign-on client
  secret, mail relay or Resend API key.
- Operational data: usage events, request IDs, trace IDs.

## Trust boundaries

| Boundary | Crosses from → to | Controls |
| --- | --- | --- |
| Browser → HTTP adapter | Untrusted input | Server-side validation, `html/template` escaping, CSRF, cross-origin request rejection, authorization checks in every handler, size-bounded lists, 256 KiB request bodies, server read/write/idle timeouts; Content-Security-Policy allows same-origin scripts and styles only and forbids framing |
| Reverse proxy → HTTP adapter | Network metadata and trace context | `X-Request-ID` generated server-side; incoming W3C `traceparent` continued only from `POLLVOTR_TRUSTED_PROXY`; client IP taken from the right-most untrusted `X-Forwarded-For` hop only when the peer is `POLLVOTR_TRUSTED_PROXY`, otherwise the peer address without its port |
| HTTP adapter → services | Principal and request data | Authentication and authorization checked in each handler and fragment; the principal carries only ID and admin flag |
| Services → PostgreSQL | Query parameters and secrets | Parameterized queries via `database/sql`; the adapter maps errors without echoing bearer values |
| Services → mail delivery | Message content | Plain-text messages; never logged |
| Browser → `/{language}/oauth/sso/callback` | Authorization code and state | Single-use hashed state bound to the starting browser by the `HttpOnly` state cookie; PKCE S256; the code is redeemed server to server with `client_secret_basic`; the ID token is verified (RS256 only, key by `kid` from the issuer's JWKS or its only key when `kid` is absent, exact `iss`, `aud`/`azp`, `exp`/`iat` with one minute of skew, `nonce` equal to the PKCE challenge, no `events`) before any account is touched |
| Hydra → `POST /oauth/sso/backchannel-logout` | Signed logout token | Exempt from the browser CSRF token (server to server) but authenticated by the token: RS256 signature, exact `iss`, `aud`, `iat` within five minutes, `jti`, the back-channel `events` member, `sid`, and no `nonce` (Back-Channel Logout 1.0 §2.6); it only revokes sessions bound to that `sid`; without a configured issuer the route answers 404 |
| Operators → administrator surface | Administrative authority | Shared admin authorization guard, per-action audit records mirrored to a separate security log stream with actor and target IDs; privilege grants and revocations have their own action codes; site administrators' changes to groups they do not administer are audited; a record that cannot be stored is still reported to the security stream as failed |
| Application → logs/traces/usage | Diagnostic output | Stable low-cardinality fields; no sessions, tokens, issuer subjects, query strings, or credentials |

## Bearer credentials

| Credential | Form and storage | Exposure window | Controls |
| --- | --- | --- | --- |
| Session cookie | `pollvotr_session`, opaque 32-byte random hex; stored as its SHA-256 digest in `sessions` | Until expiry or revocation | `HttpOnly`, `SameSite`, `Secure` outside development; server validates expiry and revocation on every request |
| CSRF token | `pollvotr_csrf` cookie plus `_csrf` field / `X-CSRF-Token` header | Per browser session | Double-submit, constant-time compare, `HttpOnly`, `SameSite=Strict`, `Secure` whenever session cookies are, malformed cookies replaced; required on every state-changing request after `http.CrossOriginProtection` rejects cross-origin and sibling-subdomain browser requests |
| Sign-in flow state | 32-byte random state stored as its SHA-256 digest in `oauth_states`, mirrored in the `pollvotr_oauth_state` browser cookie | Single use, ten minutes | Action allowlist (`sign-in`, guest upgrade `link`), atomic consumption with a single winner; the callback must present the matching `HttpOnly` cookie; a guest upgrade completes only for the guest that started it; a per-state PKCE S256 verifier is required to redeem the code |
| Poll return | `pollvotr_return`, the slug of the poll whose "Sign in to vote" button was pressed | Ten minutes, cleared after sign-in | `HttpOnly`, `SameSite=Lax`; the callback accepts only a well-formed poll slug and redirects to `/{language}/p/{slug}`, never to a supplied URL |
| Guest transfer code | Single active code per guest, partial unique index | Until revoked or used | One active code per guest; revocable; redeemed atomically; rate limited; never logged |
| Group invite code | 12-character code, unique per group | Until rotated | Group administrators can rotate; unique constraint; join is rate limited and idempotent |
| Poll link slug | 16 Crockford base32 characters (80 bits) from `crypto/rand`, unique per poll | Until the poll is deleted | Polls are never listed publicly; unknown or malformed slugs answer 404; the usage route name collapses the slug to `{slug}`; it is not a credential for management, which needs the creator's account |
| Issuer subject | `oauth_identities` unique `(provider, subject)`, provider `sso` | Stored with the account | Never rendered or logged; removed with the account |
| ID token hint | ID token in `sessions.sso_id_token` | Until the session row is removed | Never accepted as authentication; read only to build the issuer logout URL; never rendered or logged |
| SSO binding (`sso_sid`) | Hydra session ID on the session row | Session lifetime | Identifier only; lets a verified logout token revoke exactly those sessions |
| SSO client secret | `POLLVOTR_SSO_CLIENT_SECRET` (`config.Secret`) | Process lifetime | Sent only to the issuer's token endpoint; redacted from configuration and diagnostics |
| Deployment secrets | `config.Secret` values from environment | Process lifetime | Redacted from formatting and JSON; production startup rejects unsafe configuration |

Additional sources of authority: server-generated request IDs, single-use flow
state, and revision-checked writes. None are trusted from the client.

## Abuse controls

- **Rate limits**: fixed-window budgets for `guest.create`, `guest.redeem`,
  `group.invite.join`, and `poll.create` (30 polls per hour per account, keyed
  by user ID, so a guest and its later upgraded account share one budget; the
  limit applies to valid submissions). Counters live in PostgreSQL (`rate_limit_buckets`),
  so every instance shares one budget and a restart does not reset it. Keys are
  stored only as SHA-256 hashes plus a redacted hint; origin budgets use the
  client IP without the port, and IPv6 clients share one budget per /64.
- **Poll management**: only the creator edits, closes, reopens, or deletes a
  poll (403 for another account, 404 for an unknown slug, checked in the
  service on every request). Removing an option with votes needs the creator's
  confirmation, which names the vote count; a vanished poll is not-found rather
  than a conflict. Administrators list every poll (`/admin/polls`) and delete
  any of them through the admin guard; each deletion is audited
  (`admin.poll.deleted`, with the poll ID, title, creator account ID, and vote
  count, never the link) and mirrored to the security log stream.
- **Sign-in abuse** (credential stuffing, lockouts) is handled by the provider.
- **Suspicious-account signals**: accounts exceeding action-count or
  distinct-origin thresholds are surfaced as investigation flags, not
  automatic enforcement.
- **Optimistic locking**: revision-checked writes reject stale edits as
  conflicts and vanished records as not-found.
- **Administrator invariants under concurrency**: demoting or deleting an
  administrator is serialized and refused when no other administrator would
  remain; administrators cannot demote or delete themselves.
- **Session revocation**: an administrator can end an account's pollvotr
  sessions immediately. This does not end the Hydra session; the provider owns
  that, and its revocation reaches pollvotr through back-channel logout.
- **Bounded work**: list page sizes, search lengths, and sort keys are validated
  and clamped server-side; query strings never reach logs, traces, or usage rows.
- **Backpressure**: the usage-event queue applies bounded backpressure and never
  fails the user request.

## Data ownership and lifecycle

- Owned rows cascade on account deletion: sessions, identities, guest claim
  codes, memberships, and flow states.
- Historical records survive account deletion with a nulled reference:
  `audit_log`, `usage_events`, and `groups.created_by`.
- The administrator audit log is preserved deliberately; retention cleanup does
  not remove it.
- Old, empty abandoned guests are deleted only when they own no group
  membership, poll, or vote.
- See [backup and retention](backup-retention.md) for periods and schedules.

## Operational assumptions

- TLS terminates before the application; production startup requires `https`
  public, issuer, callback, and account URLs and secure session cookies.
- Hydra and the provider are operated by the goweb deployment and trusted as
  the identity source; pollvotr trusts the provider's email verification.
- Secrets are provided by the platform secret store and never committed.
- Database access is restricted to pollvotr's own role; backups are
  encrypted and access-controlled.
- Only one instance performs startup migrations, serialized by a PostgreSQL
  advisory lock; the schema is forward-only.
- The host clock is trustworthy; session, token, and rate-limit windows depend
  on it.
- Mail goes through a credential-free `smtp://`/`smtps://` relay or the Resend
  API; the API key is sent only to `api.resend.com`, redirects are never
  followed, and errors carry only the status and Resend's short error code.

## Threat analysis

| Threat | Boundary | Mitigation | Residual risk |
| --- | --- | --- | --- |
| Session theft | Browser ↔ adapter | `HttpOnly`/`SameSite`/`Secure` cookie, server-side revocation and expiry | Malware on the client or a compromised proxy |
| CSRF | Browser → adapter | Double-submit token on every state-changing request, constant-time compare, cross-origin rejection | XSS would defeat any token scheme |
| Forged or replayed ID or logout tokens | Issuer → pollvotr | Signature, issuer, audience, and time checks; tokens of one type are rejected as the other (`events` claim); unknown keys refresh the JWKS at most every 30 seconds | A replayed logout token only repeats an idempotent revocation |
| Session outliving revocation at the provider | Provider → Hydra → pollvotr | Back-channel logout revokes every session bound to the `sid`; short `POLLVOTR_SESSION_LIFETIME` (8h) | Hydra gives up after 3 attempts; if pollvotr was down, its session lives until expiry |
| Guest upgrade hijack | Browser → guest upgrade | Starting is a CSRF-protected POST by a signed-in guest; the state is bound to that guest and completes only when the callback's browser is still signed in as it; an identity that already has an account, or an email another account holds, is refused and the guest is left untouched; conversion, identity link, and transfer-code revocation commit together; every other guest session is revoked | Accounts are never merged |
| Account takeover through email collision | Issuer → account mapping | Accounts map by issuer subject; an existing account is linked by email only when both sides have a verified address; otherwise sign-in is refused | Linking trusts the provider's email verification |
| Forced logout (logout CSRF) | Browser → Hydra | Logout is idempotent and only ends sessions | A third-party page can sign a visitor out; accepted as low impact |
| Poll stuffing or flooding | Browser → poll creation and voting | Per-account creation budget; per-address guest creation budget; "signed-in accounts only" polls; administrators delete abusive polls with an audit record | Many guests from fresh browsers can still stuff a public poll |
| Stale-write data loss | Adapter → database | Optimistic locking; conflicts distinguished from not-found | Concurrent editors must reload |
| Data leakage via logs/traces | App → observability | Secret-free structured fields, query-string stripping, redaction tests | Misconfigured downstream pipeline |
| Administrator action repudiation | Admin surface | Per-action audit records with actor, target, time, origin, mirrored to the security stream | Audit store compromise |
| Database compromise | Services → PostgreSQL | Own least-privilege role, encrypted backups, parameterized queries; sessions and flow state stored only as digests | Exposes guest transfer codes and ID token hints of live sessions |
| Denial of service | Browser → adapter | Bounded queues, clamped inputs, graceful shutdown | No in-app WAF; rely on the edge |

## Out of scope

- Credentials, multi-factor authentication, and account recovery (provider).
- Edge controls (WAF, DDoS protection, HSTS) owned by the deployment platform.
- Compromised operator credentials or a compromised database host.
- Email deliverability and relay provider security.
