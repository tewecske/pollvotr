# Architecture

Package responsibilities are listed in `AGENTS.md`. This file shows how the
pieces fit together and where an app's own features go.

## Startup

`cmd/web/main.go` loads `internal/config`, opens PostgreSQL
(`internal/store`), applies the embedded migrations (`migrations/`), and builds
the application graph (`internal/app`: services and their repositories, wired
by hand). It then sets up the session cookie, the audit security sink, tracing,
and the HTTP handler, starts the maintenance worker with the signal context,
and serves through `internal/server`, which drains requests on `SIGINT` or
`SIGTERM` and closes registered dependencies afterwards.

## Request path

Every request passes the shared middleware chain in
`internal/adapter/http/handler.go`, in this order: request ID, request info,
client IP (trusted proxy only), security headers, recovery, server span,
security events, usage events, request body limit, session authentication,
CSRF (`POST /oauth/sso/backchannel-logout` is exempt: the signed logout token
authenticates it), and the request log. Handlers then authenticate explicitly,
call one service use case, and render a full page or an HTMX fragment.

## Layers

```
cmd/web ──> internal/app ──> internal/service <── internal/adapter/http
                                   │                 internal/adapter/mail
                                   │                 internal/adapter/oidc
                                   v
                             internal/store/postgres
```

- `internal/service` holds the use cases and the ports it needs
  (repositories, mail, the single sign-on relying party). It imports no
  adapter.
- Adapters translate between the outside (HTTP, Resend or SMTP, Hydra) and the
  services. Persistence lives in `internal/store/postgres`.
- Revision-checked writes report stale revisions through
  `ClassifyStaleWrite` / `IsWriteConflict`.

## Adding a feature area

1. A migration (`migrations/0000NN_*.up.sql`) for the area's tables, keyed by
   user ID so guests keep their data when they sign in.
2. A service in `internal/service` with its repository port, and the
   PostgreSQL repository in `internal/store/postgres`, with unit and
   integration tests.
3. Wiring in `internal/app/app.go`.
4. A handler file in `internal/adapter/http` with its `register<Area>Routes`
   function and one call in `handler.go`; templates in `templates/`; messages in
   `internal/locale/catalogs/en/<area>.json` and `hu/<area>.json`.
5. Browser specs in `tests/browser/<area>.spec.ts` on the shared helpers.
6. Documentation: `AGENTS.md` for new package responsibilities,
   `docs/threat-model.md` for new credentials or boundaries,
   `docs/backup-retention.md` for new data.
